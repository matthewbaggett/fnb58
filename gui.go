package main

import (
	"database/sql"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// card is one big read-out: a small title, a large monospace value, and a unit or note.
type card struct {
	obj   fyne.CanvasObject
	value *canvas.Text
	sub   *canvas.Text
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
	return &card{obj: container.NewStack(bg, container.NewPadded(container.NewPadded(body))), value: v, sub: s}
}

func (c *card) set(value, sub string) {
	c.value.Text, c.sub.Text = value, sub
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

	mu      sync.Mutex
	child   *exec.Cmd
	childOK string

	cV, cMA, cW, cAh, cWh, cDP, cDN, cT, cMin, cAvg, cMax *card
	current, voltage, dlines, bus                         *chart
	status                                                *canvas.Text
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

var presets = []struct {
	label string
	d     time.Duration
}{{"10 s", 10 * time.Second}, {"1 min", time.Minute}, {"5 min", 5 * time.Minute}, {"1 h", time.Hour}}

func gui(args []string) {
	fs := flag.NewFlagSet("gui", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	window := fs.Float64("window", 60, "graph window, seconds")
	fs.Parse(args)
	db, err := openReadOnly(*dbp)
	must(err)

	g := &guiApp{db: db, path: *dbp, window: time.Duration(*window * float64(time.Second)), winBtns: map[time.Duration]*widget.Button{}}
	a := app.New()
	a.Settings().SetTheme(darkTheme{})
	w := a.NewWindow("FNB58 power meter")
	w.Resize(fyne.NewSize(1180, 1100))
	w.SetContent(g.build())
	w.SetOnClosed(g.stopChild)

	go func() {
		n := 0
		for range time.Tick(250 * time.Millisecond) {
			n++
			// Longer windows change slowly and cost more to query, so refresh them less often.
			every := 1
			switch {
			case g.window >= time.Hour:
				every = 12
			case g.window >= 5*time.Minute:
				every = 4
			}
			if n%every == 0 {
				g.refresh()
			}
		}
	}()
	w.ShowAndRun()
}

func (g *guiApp) build() fyne.CanvasObject {
	g.hv = &hover{update: func() {
		g.current.Refresh()
		g.voltage.Refresh()
		g.dlines.Refresh()
		g.bus.Refresh()
	}}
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

	for _, p := range presets {
		p := p
		b := widget.NewButton(p.label, func() { g.setWindow(p.d) })
		g.winBtns[p.d] = b
	}
	g.pauseBtn = widget.NewButton("Pause", g.togglePause)
	g.startBtn = widget.NewButton("Start recording", g.startDaemon)
	g.startBtn.Importance = widget.HighImportance
	g.startBtn.Hide()

	bar := container.NewHBox(title, layout.NewSpacer(), container.NewCenter(container.NewGridWrap(fyne.NewSize(10, 10), g.dot)), g.status, g.startBtn, layout.NewSpacer())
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
		container.NewVBox(bar, top, mid), nil, nil, nil, charts))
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
	go g.refresh()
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
		go g.refresh()
	}
	g.pauseBtn.Refresh()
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
	bucket := win / 800
	if bucket < 10*time.Millisecond {
		bucket = 10 * time.Millisecond
	}
	var data, dp, dn, act []GBucket
	var resets []Event
	var evs []Event
	var err error
	if !paused || g.last.data == nil || g.last.to != float64(end.UnixMicro())/1e6 || g.last.bucket != bucket.Seconds() {
		data, err = queryGUI(g.db, from, end, bucket)
		if err != nil {
			return
		}
		evs = queryEventsSafe(g.db, from, end)
		dp, dn, _ = queryAux(g.db, from, end, bucket)
		act, resets, _ = queryBus(g.db, from, end, bucket)
	}

	fyne.Do(func() {
		g.showStatus(l, running)
		if l.Present {
			g.cV.set(fmt.Sprintf("%.3f", l.V), "V")
			g.cMA.set(fmt.Sprintf("%.0f", l.MA), "mA")
			g.cW.set(fmt.Sprintf("%.3f", l.V*l.MA/1000), "W")
		}
		if l.HasAux {
			g.cDP.set(fmt.Sprintf("%.3f", l.DP), "V")
			g.cDN.set(fmt.Sprintf("%.3f", l.DN), "V")
			g.cT.set(fmt.Sprintf("%.1f", l.TempC), "°C")
		} else {
			g.cDP.set("—", "not recorded")
			g.cDN.set("—", "not recorded")
			g.cT.set("—", "not recorded")
		}
		if data == nil && evs == nil && paused && g.last.data != nil {
			return
		}
		g.last.data, g.last.bucket = data, bucket.Seconds()
		g.last.from, g.last.to, g.last.events = float64(from.UnixMicro())/1e6, float64(end.UnixMicro())/1e6, evs
		g.stats(data, bucket.Seconds(), win)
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

func (g *guiApp) showStatus(l latest, running bool) {
	g.mu.Lock()
	msg := g.childOK
	started := g.child != nil
	g.mu.Unlock()
	switch {
	case running:
		g.dot.FillColor = colAccent
		g.status.Text = "recording · " + l.T.Format("15:04:05")
		g.startBtn.Hide()
	case !l.Present:
		g.dot.FillColor = colWarn
		g.status.Text = "no data yet"
	default:
		g.dot.FillColor = colWarn
		g.status.Text = fmt.Sprintf("no data for %.0f s", time.Since(l.T).Seconds())
	}
	if !running {
		if started {
			g.status.Text += " · starting recorder" + msg
		} else {
			g.startBtn.Show()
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

// startDaemon launches `fnb58 daemon` as a child process. The GUI stops it again when it closes.
func (g *guiApp) startDaemon() {
	exe, err := os.Executable()
	if err != nil {
		g.setChildMsg(": " + err.Error())
		return
	}
	cmd := exec.Command(exe, "daemon", "-db", g.path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		g.setChildMsg(": " + err.Error())
		return
	}
	g.mu.Lock()
	g.child = cmd
	g.childOK = ""
	g.mu.Unlock()
	g.startBtn.Hide()
	go func() {
		cmd.Wait()
		g.mu.Lock()
		g.child, g.childOK = nil, ""
		g.mu.Unlock()
	}()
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
