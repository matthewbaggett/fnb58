package main

import (
	"database/sql"
	"flag"
	"fmt"
	"image/color"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// dim shows that a live value has no signal: a dash, in the muted colour.
func (c *card) dim() {
	c.value.Text, c.sub.Text, c.value.Color = "\u2014", "no signal", colMuted
	c.value.Refresh()
	c.sub.Refresh()
}

// card is one big read-out: a small title, a large monospace value, and a unit or note.
type card struct {
	obj   fyne.CanvasObject
	value *canvas.Text
	sub   *canvas.Text
	base  color.Color // the colour of a live value
}

func newCard(title, unit string, accent bool) *card {
	t := canvas.NewText(title, colMuted)
	t.TextSize = 12
	v := canvas.NewText("—", colText)
	if accent {
		v.Color = colAccent
	}
	v.TextSize = 30
	v.TextStyle = fyne.TextStyle{Monospace: true, Bold: true}
	s := canvas.NewText(unit, colMuted)
	s.TextSize = 12
	s.TextStyle = fyne.TextStyle{Monospace: true}
	bg := canvas.NewRectangle(colSurface)
	bg.CornerRadius = 12
	bg.StrokeColor, bg.StrokeWidth = colBorder, 1
	body := container.NewVBox(t, v, s)
	return &card{obj: container.NewStack(bg, container.NewPadded(container.NewPadded(body))), value: v, sub: s, base: v.Color}
}

func (c *card) set(value, sub string) {
	c.value.Text, c.sub.Text = value, sub
	c.value.Color = c.base
	c.value.Refresh()
	c.sub.Refresh()
}

type guiApp struct {
	db     *sql.DB
	path   string
	window time.Duration
	paused bool
	endAt  time.Time // frozen end of the range while paused
	hv     *hover

	// How Start recording works.
	transport string // ble or usb
	bleName   string
	bleAddr   string

	refreshMu  sync.Mutex // one refresh at a time
	lastFull   time.Time  // when the last full refresh ended
	lastSample time.Time  // the newest reading that it showed
	lastCost   time.Duration
	force      atomic.Bool // a window or pause change asks for a refresh

	mu        sync.Mutex
	child     *exec.Cmd
	childOK   string
	startedAt time.Time

	cV, cMA, cW, cAh, cWh, cDP, cDN, cT, cMin, cAvg, cMax *card
	current, voltage, dlines, bus                         *chart
	feeds                                                 *feedRow
	status, src                                           *canvas.Text
	transportSel                                          *widget.Select
	dot                                                   *canvas.Circle
	startBtn, pauseBtn                                    *widget.Button
	winBtns                                               map[time.Duration]*widget.Button
	last                                                  struct {
		data     []GBucket
		bucket   float64
		from, to float64
		events   []Event
	}
}

// overlayColors are the colours of the injected feeds. The meter keeps the accent colour.
var overlayColors = []color.Color{
	color.NRGBA{0x8a, 0xb4, 0xf8, 0xff},
	color.NRGBA{0xf2, 0xc9, 0x4c, 0xff},
	color.NRGBA{0xc7, 0x92, 0xea, 0xff},
}

var presets = []struct {
	label string
	d     time.Duration
}{{"10 s", 10 * time.Second}, {"1 min", time.Minute}, {"5 min", 5 * time.Minute}, {"1 h", time.Hour}}

func gui(args []string) {
	fs := flag.NewFlagSet("gui", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	window := fs.Float64("window", 60, "graph window, seconds")
	transport := fs.String("transport", "ble", "what Start recording starts: ble or usb")
	bleName := fs.String("ble-name", "FNB58", "ble: part of the Bluetooth name of the meter")
	bleAddr := fs.String("ble-addr", "", "ble: exact device address (a UUID on macOS)")
	fs.Parse(args)
	if *transport != "ble" && *transport != "usb" {
		must(fmt.Errorf("unknown -transport %q (use ble or usb)", *transport))
	}
	db, err := openReadOnly(*dbp)
	must(err)

	g := &guiApp{db: db, path: *dbp, transport: *transport, bleName: *bleName, bleAddr: *bleAddr, window: time.Duration(*window * float64(time.Second)), winBtns: map[time.Duration]*widget.Button{}}
	a := app.New()
	a.Settings().SetTheme(darkTheme{})
	w := a.NewWindow("FNB58 power meter")
	w.Resize(fyne.NewSize(1180, 1100))
	w.SetContent(g.build())
	w.SetOnClosed(g.stopChild)

	go func() {
		for range time.Tick(50 * time.Millisecond) {
			g.maybeRefresh()
		}
	}()
	w.ShowAndRun()
}

func (g *guiApp) build() fyne.CanvasObject {
	g.hv = &hover{update: func() {
		g.current.hoverRefresh()
		g.voltage.hoverRefresh()
		g.dlines.hoverRefresh()
		g.bus.hoverRefresh()
	}}
	g.feeds = newFeedRow()
	g.cV = newCard("VOLTAGE", "V", true)
	g.cMA = newCard("CURRENT", "mA", true)
	g.cW = newCard("POWER", "W", true)
	g.cAh = newCard("CHARGE (visible range)", "mAh", false)
	g.cWh = newCard("ENERGY (visible range)", "Wh", false)
	g.cDP = newCard("D+", "V", false)
	g.cDN = newCard("D−", "V", false)
	g.cT = newCard("TEMPERATURE", "°C", false)
	g.cMin = newCard("MIN", "mA", false)
	g.cAvg = newCard("AVERAGE", "mA", false)
	g.cMax = newCard("MAX", "mA", false)
	g.current = newChart(seriesCurrent, g.hv, 300, true)
	g.voltage = newChart(seriesVoltage, g.hv, 150, false)
	g.dlines = newChart(seriesDP, g.hv, 130, false)
	g.dlines.s2 = &seriesDN
	g.bus = newChart(seriesBus, g.hv, 100, true)

	title := canvas.NewText("FNB58", colText)
	title.TextSize, title.TextStyle = 20, fyne.TextStyle{Bold: true}
	g.dot = canvas.NewCircle(colMuted)
	g.status = canvas.NewText("waiting for data", colMuted)
	g.status.TextSize = 12
	g.src = canvas.NewText("", colMuted)
	g.src.TextSize = 12
	g.src.TextStyle = fyne.TextStyle{Monospace: true}
	g.transportSel = widget.NewSelect([]string{"Bluetooth", "USB"}, func(s string) {
		g.transport = map[string]string{"Bluetooth": "ble", "USB": "usb"}[s]
	})
	g.transportSel.SetSelected(transportLabel(g.transport))
	g.transportSel.Hide()

	for _, p := range presets {
		p := p
		b := widget.NewButton(p.label, func() { g.setWindow(p.d) })
		g.winBtns[p.d] = b
	}
	g.pauseBtn = widget.NewButton("Pause", g.togglePause)
	g.startBtn = widget.NewButton("Start recording", g.startDaemon)
	g.startBtn.Importance = widget.HighImportance
	g.startBtn.Hide()

	bar := container.NewHBox(title, layout.NewSpacer(), container.NewCenter(container.NewGridWrap(fyne.NewSize(10, 10), g.dot)), g.status, g.src, g.transportSel, g.startBtn, layout.NewSpacer())
	for _, p := range presets {
		bar.Add(g.winBtns[p.d])
	}
	bar.Add(g.pauseBtn)
	g.markWindow()

	top := container.NewGridWithColumns(5, g.cV.obj, g.cMA.obj, g.cW.obj, g.cAh.obj, g.cWh.obj)
	mid := container.NewGridWithColumns(6, g.cDP.obj, g.cDN.obj, g.cT.obj, g.cMin.obj, g.cAvg.obj, g.cMax.obj)
	usb := container.NewVSplit(g.dlines, g.bus)
	usb.Offset = 0.62
	lower := container.NewVSplit(g.voltage, usb)
	lower.Offset = 0.36
	charts := container.NewVSplit(g.current, lower)
	charts.Offset = 0.42
	return container.NewPadded(container.NewBorder(
		container.NewVBox(bar, top, mid, g.feeds.box), nil, nil, nil, charts))
}

func (g *guiApp) markWindow() {
	for d, b := range g.winBtns {
		if d == g.window {
			b.Importance = widget.HighImportance
		} else {
			b.Importance = widget.MediumImportance
		}
		b.Refresh()
	}
}

func (g *guiApp) setWindow(d time.Duration) {
	g.window = d
	g.markWindow()
	g.force.Store(true)
}

func (g *guiApp) togglePause() {
	g.paused = !g.paused
	if g.paused {
		g.endAt = time.Now()
		g.pauseBtn.SetText("Resume")
		g.pauseBtn.Importance = widget.HighImportance
	} else {
		g.pauseBtn.SetText("Pause")
		g.pauseBtn.Importance = widget.MediumImportance
		g.force.Store(true)
	}
	g.pauseBtn.Refresh()
}

// refreshInterval is the shortest time between two refreshes. The plot moves one pixel in about win/1100,
// so a longer window needs fewer refreshes. A refresh also never takes more than a quarter of the time.
func refreshInterval(win, lastCost time.Duration) time.Duration {
	iv := win / 1100
	iv = min(max(iv, 100*time.Millisecond), 3*time.Second)
	if c := 4 * lastCost; c > iv {
		iv = c
	}
	return iv
}

// maybeRefresh runs every 50 ms. Looking for a new reading costs almost nothing, so it refreshes the window
// when there is new data and the interval has passed. With no new data it still refreshes once each second,
// so the time axis moves and a missing meter shows.
func (g *guiApp) maybeRefresh() {
	if !g.refreshMu.TryLock() {
		return
	}
	defer g.refreshMu.Unlock()
	since := time.Since(g.lastFull)
	if since < refreshInterval(g.window, g.lastCost) && !g.force.Load() {
		return
	}
	l := queryLatest(g.db)
	if !g.force.Load() && l.T.Equal(g.lastSample) && since < time.Second {
		return
	}
	g.force.Store(false)
	start := time.Now()
	g.refresh()
	g.lastSample = l.T
	g.lastCost = time.Since(start)
	g.lastFull = time.Now()
}

// refresh reads the database and updates every widget. While paused the live read-outs still move,
// but the graphs stay on the frozen range.
func (g *guiApp) refresh() {
	l := queryLatest(g.db)
	running := l.Present && time.Since(l.T) < 3*time.Second

	end := time.Now()
	paused := g.paused
	if paused {
		end = g.endAt
	}
	win := g.window
	from := end.Add(-win)
	hz := queryRate(g.db)
	bucket := chooseBucket(win, hz)
	hbAge, _, hbState, hbOK := queryHeartbeat(g.db)
	hbAlive := hbOK && hbAge < heartbeatMaxAge
	srcTr, srcDev := querySource(g.db)
	if srcTr == "" {
		srcTr = inferTransport(hz) // an older recorder wrote no source row
	}
	var data, dp, dn, act []GBucket
	var resets []Event
	var evs []Event
	var ovCur, ovV []overlay
	var err error
	// The charts cut the data on a fixed grid, and the time axis follows the same grid. A point then sits at
	// the same place on every draw, until it moves by whole buckets.
	bu := bucket.Microseconds()
	qend := time.UnixMicro(end.UnixMicro() / bu * bu)
	qfrom := time.UnixMicro(from.UnixMicro()/bu*bu + bu)
	meta := queryFeedMeta(g.db)
	shown := shownFeeds(meta)
	values := map[string]feedValue{}
	for _, m := range shown {
		values[m.Feed] = queryFeedValue(g.db, m.Feed)
	}
	if !paused || g.last.data == nil || g.last.to != float64(qend.UnixMicro())/1e6 || g.last.bucket != bucket.Seconds() {
		// The newest bucket is only part full and changes on every draw, so the queries stop at the last full one.
		data, err = queryGUI(g.db, qfrom, qend, bucket)
		if err != nil {
			return
		}
		evs = queryEventsSafe(g.db, from, end)
		dp, dn, _ = queryAux(g.db, qfrom, qend, bucket)
		act, resets, _ = queryBus(g.db, qfrom, qend, bucket)
		var lines []string // the feeds that draw as lines. A number or a gauge has its own place
		for _, name := range extFeedNames(g.db, from, end, 64) {
			if m, ok := meta[name]; !ok || m.Kind == kindLine || m.Kind == "" {
				lines = append(lines, name)
			}
		}
		if len(lines) > len(overlayColors) {
			lines = lines[:len(overlayColors)]
		}
		for i, name := range lines {
			if d, _ := extBuckets(g.db, name, "ma", qfrom, qend, bucket); len(d) > 0 {
				ovCur = append(ovCur, overlay{name, overlayColors[i], d})
			}
			if d, _ := extBuckets(g.db, name, "v", qfrom, qend, bucket); len(d) > 0 {
				ovV = append(ovV, overlay{name, overlayColors[i], d})
			}
		}
	}

	fyne.DoAndWait(func() {
		g.feeds.rebuild(shown)
		g.feeds.show(values, time.Now())
		g.showStatus(l, running, hbAlive, hbState)
		g.showSource(srcTr, srcDev, hz, running)
		switch {
		case running:
			g.cV.set(fmt.Sprintf("%.3f", l.V), "V")
			g.cMA.set(fmt.Sprintf("%.0f", l.MA), "mA")
			g.cW.set(fmt.Sprintf("%.3f", l.V*l.MA/1000), "W")
			if l.HasAux {
				g.cDP.set(fmt.Sprintf("%.3f", l.DP), "V")
				g.cDN.set(fmt.Sprintf("%.3f", l.DN), "V")
				g.cT.set(fmt.Sprintf("%.1f", l.TempC), "\u00b0C")
			} else {
				g.cDP.set("\u2014", "not recorded")
				g.cDN.set("\u2014", "not recorded")
				g.cT.set("\u2014", "not recorded")
			}
		default: // the meter is silent: don't show the last value as if it were live
			for _, c := range []*card{g.cV, g.cMA, g.cW, g.cDP, g.cDN, g.cT} {
				c.dim()
			}
		}
		if data == nil && evs == nil && paused && g.last.data != nil {
			return
		}
		g.last.data, g.last.bucket = data, bucket.Seconds()
		g.last.from, g.last.to, g.last.events = float64(qfrom.UnixMicro())/1e6, float64(qend.UnixMicro())/1e6, evs
		g.stats(data, bucket.Seconds(), win)
		g.current.overlays, g.voltage.overlays = ovCur, ovV
		g.current.set(data, bucket.Seconds(), g.last.from, g.last.to, evs)
		g.voltage.set(data, bucket.Seconds(), g.last.from, g.last.to, nil)
		g.dlines.setPair(dp, dn, bucket.Seconds(), g.last.from, g.last.to, nil)
		g.bus.set(act, bucket.Seconds(), g.last.from, g.last.to, resets)
	})
}

func queryEventsSafe(db *sql.DB, from, to time.Time) []Event {
	e, _ := queryEvents(db, from, to, "")
	return e
}

func (g *guiApp) showStatus(l latest, running, recorderAlive bool, recorderState string) {
	g.mu.Lock()
	msg := g.childOK
	started := g.child != nil || time.Since(g.startedAt) < 20*time.Second
	g.mu.Unlock()
	switch {
	case running:
		g.dot.FillColor = colAccent
		g.status.Text = "recording · " + l.T.Format("15:04:05")
		g.startBtn.Hide()
		g.transportSel.Hide()
	case !l.Present:
		g.dot.FillColor = colWarn
		g.status.Text = "no data yet"
	default:
		g.dot.FillColor = colWarn
		g.status.Text = fmt.Sprintf("no data for %.0f s", time.Since(l.T).Seconds())
	}
	if !running {
		switch {
		case recorderAlive: // a recorder runs and waits for the meter: don't offer a second one
			g.status.Text += " \u00b7 recorder: " + recorderState
			g.startBtn.Hide()
			g.transportSel.Hide()
		case started:
			g.status.Text += " \u00b7 starting recorder" + msg
		default:
			g.startBtn.Show()
			g.transportSel.Show()
		}
	}
	g.dot.Refresh()
	g.status.Refresh()
}

func (g *guiApp) stats(data []GBucket, bucketSec float64, win time.Duration) {
	if len(data) == 0 {
		for _, c := range []*card{g.cAh, g.cWh, g.cMin, g.cAvg, g.cMax} {
			c.set("—", c.sub.Text)
		}
		return
	}
	var mAh, Wh, sumMA float64
	var n int
	minMA, maxMA := math.Inf(1), math.Inf(-1)
	for _, b := range data {
		mAh += b.AvgMA * bucketSec / 3600
		Wh += b.AvgMW * bucketSec / 3600 / 1000
		sumMA += b.AvgMA * float64(b.N)
		n += b.N
		minMA, maxMA = math.Min(minMA, b.MinMA), math.Max(maxMA, b.MaxMA)
	}
	g.cAh.set(fmt.Sprintf("%.2f", mAh), "mAh")
	g.cWh.set(fmt.Sprintf("%.4f", Wh), "Wh")
	g.cMin.set(fmt.Sprintf("%.0f", minMA), "mA")
	g.cAvg.set(fmt.Sprintf("%.0f", sumMA/float64(n)), "mA")
	g.cMax.set(fmt.Sprintf("%.0f", maxMA), "mA")
}

// startDaemon starts a recorder for the chosen transport. A recorder that this process starts directly is
// a child, and the window stops it when it closes. On macOS a build without Bluetooth starts the recorder
// through the app bundle, and that recorder keeps running after the window closes.
func (g *guiApp) startDaemon() {
	exe, err := os.Executable()
	if err != nil {
		g.setChildMsg(": " + err.Error())
		return
	}
	home, _ := os.UserHomeDir()
	app := findApp(os.Getenv("FNB58_APP"), exe, home, func(p string) bool { _, err := os.Stat(p); return err == nil })
	dc, err := daemonCommand(g.transport, runtime.GOOS, haveBLE, exe, app, g.path, g.bleName, g.bleAddr)
	if err != nil {
		g.setChildMsg(": " + err.Error())
		return
	}
	cmd := exec.Command(dc.Name, dc.Args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		g.setChildMsg(": " + err.Error())
		return
	}
	g.mu.Lock()
	g.startedAt = time.Now()
	g.childOK = ""
	if !dc.Detached {
		g.child = cmd
	}
	g.mu.Unlock()
	g.startBtn.Hide()
	g.transportSel.Hide()
	go func() {
		cmd.Wait()
		g.mu.Lock()
		if g.child == cmd {
			g.child = nil
		}
		g.mu.Unlock()
	}()
}

// showSource shows the transport, the device, and the rate in the header.
func (g *guiApp) showSource(transport, device string, hz float64, running bool) {
	s := transportLabel(transport)
	if device != "" {
		s += " \u00b7 " + device
	}
	if hz > 0 && running {
		s += fmt.Sprintf(" \u00b7 %.0f Hz", hz)
	}
	g.src.Text = s
	if running {
		g.src.Color = colText
	} else {
		g.src.Color = colMuted
	}
	g.src.Refresh()
}

func (g *guiApp) setChildMsg(m string) {
	g.mu.Lock()
	g.childOK = m
	g.mu.Unlock()
}

func (g *guiApp) stopChild() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.child != nil && g.child.Process != nil {
		g.child.Process.Kill()
	}
}
