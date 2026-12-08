package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/systray"
)

// A daemon on a desktop shows an icon in the system tray. The icon colour tells the state of the recorder, and
// the menu shows the details and opens the window.

// hasGUI reports whether the process probably runs on a desktop. macOS and Windows always have one when a
// user session runs a program. Other systems have one when a display exists.
func hasGUI(goos string, getenv func(string) string) bool {
	switch goos {
	case "darwin", "windows":
		return true
	}
	return getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
}

// wantTray turns the -tray flag into a decision. mode is auto, on, or off.
func wantTray(mode, goos string, getenv func(string) string) (bool, error) {
	switch mode {
	case "auto":
		return hasGUI(goos, getenv), nil
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("unknown -tray %q (use auto, on, or off)", mode)
}

// Levels of the tray icon.
const (
	levelOK   = "ok"   // the recorder gets data
	levelWait = "wait" // the recorder searches for the meter, or waits for data
	levelErr  = "err"  // the recorder met an error and retries
)

// trayLevel maps the state of the daemon to an icon level.
func trayLevel(state string) string {
	switch {
	case state == "recording":
		return levelOK
	case strings.HasPrefix(state, "error"):
		return levelErr
	}
	return levelWait
}

// trayStatus is the first line of the menu.
func trayStatus(state, transport, device string, hz float64) string {
	var b strings.Builder
	switch trayLevel(state) {
	case levelOK:
		b.WriteString("Recording")
	case levelErr:
		b.WriteString("Retrying: " + strings.TrimPrefix(strings.TrimPrefix(state, "error"), ": "))
	default:
		b.WriteString("Waiting for the meter")
	}
	if l := transportLabel(transport); l != "" {
		b.WriteString(" · " + l)
	}
	if device != "" {
		b.WriteString(" · " + device)
	}
	if hz > 0 && trayLevel(state) == levelOK {
		fmt.Fprintf(&b, " · %.0f Hz", hz)
	}
	return b.String()
}

// trayColor is the colour of the icon for a level.
func trayColor(level string) color.NRGBA {
	switch level {
	case levelOK:
		return colAccent
	case levelErr:
		return color.NRGBA{0xe0, 0x5a, 0x4f, 0xff}
	}
	return colWarn
}

// trayIcon draws the icon as a PNG: a round badge in the colour of the level, with a pulse line across it.
func trayIcon(level string) []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fill := trayColor(level)
	// The badge. Smooth edge: the alpha falls off over one pixel at the rim.
	c, r := float64(size)/2-0.5, float64(size)/2-2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := math.Hypot(float64(x)-c, float64(y)-c)
			a := math.Min(math.Max(r-d+0.5, 0), 1)
			if a > 0 {
				col := fill
				col.A = uint8(a * 255)
				img.SetNRGBA(x, y, col)
			}
		}
	}
	// The pulse: a thick polyline in the dark colour of the window background.
	dark := image.NewUniform(colBG)
	pts := [][2]float64{{11, 35}, {23, 35}, {29, 15}, {37, 49}, {43, 35}, {53, 35}}
	for i := 1; i < len(pts); i++ {
		x0, y0, x1, y1 := pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1]
		n := int(math.Hypot(x1-x0, y1-y0)) * 2
		for k := 0; k <= n; k++ {
			t := float64(k) / float64(n)
			disc(img, dark, x0+(x1-x0)*t, y0+(y1-y0)*t, 2.6)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil
	}
	return out.Bytes()
}

// disc paints a filled circle.
func disc(img *image.NRGBA, src image.Image, cx, cy, r float64) {
	for y := int(cy - r - 1); y <= int(cy+r+1); y++ {
		for x := int(cx - r - 1); x <= int(cx+r+1); x++ {
			if math.Hypot(float64(x)-cx, float64(y)-cy) <= r {
				draw.Draw(img, image.Rect(x, y, x+1, y+1), src, image.Point{}, draw.Src)
			}
		}
	}
}

// runWithTray shows the tray icon and runs loop in the background. It returns when the user picks Quit. The
// windowing library must run on the main thread, so the caller has to call it from main.
func runWithTray(db *sql.DB, dbPath, transport string, loop func()) {
	a := app.NewWithID("ooo.grey.fnb58")
	desk, ok := a.(desktop.App)
	if !ok {
		loop() // no tray on this driver: run as a plain daemon
		return
	}
	go loop()

	status := fyne.NewMenuItem("Starting", nil)
	status.Disabled = true
	exe, _ := os.Executable()
	win := &windowToggle{exe: exe, dbPath: dbPath}
	open := fyne.NewMenuItem("Open window", func() { win.open() })
	quit := fyne.NewMenuItem("Quit", func() { a.Quit() })
	menu := fyne.NewMenu("fnb58", status, fyne.NewMenuItemSeparator(), open, quit)

	icons := map[string]fyne.Resource{}
	for _, l := range []string{levelOK, levelWait, levelErr} {
		icons[l] = fyne.NewStaticResource("fnb58-"+l+".png", trayIcon(l))
	}
	desk.SetSystemTrayMenu(menu)
	desk.SetSystemTrayIcon(icons[levelWait])
	systray.SetOnTapped(win.toggle) // a click on the icon shows or hides the window. A right click still shows the menu

	go func() {
		last := ""
		for {
			state := getDaemonState()
			tr, dev := querySource(db)
			if tr == "" {
				tr = transport
			}
			text := trayStatus(state, tr, dev, queryRate(db))
			if text != last {
				last = text
				level := trayLevel(state)
				fyne.Do(func() {
					status.Label = text
					desk.SetSystemTrayMenu(menu)
					desk.SetSystemTrayIcon(icons[level])
				})
			}
			time.Sleep(2 * time.Second)
		}
	}()
	a.Run()
}

// windowToggle starts the window as a child process and stops it again, so a click on the icon can show or
// hide the window.
type windowToggle struct {
	exe, dbPath string
	mu          sync.Mutex
	cmd         *exec.Cmd
}

// open starts the window when none runs.
func (w *windowToggle) open() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.start()
}

// toggle stops the window when it runs, and starts it when it doesn't.
func (w *windowToggle) toggle() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cmd != nil {
		_ = w.cmd.Process.Kill()
		w.cmd = nil
		return
	}
	w.start()
}

// start runs the window. The caller holds the lock.
func (w *windowToggle) start() {
	if w.cmd != nil {
		return
	}
	cmd := exec.Command(w.exe, "gui", "-db", w.dbPath)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, time.Now().Format("15:04:05"), "tray: could not open the window:", err)
		return
	}
	w.cmd = cmd
	go func() {
		_ = cmd.Wait()
		w.mu.Lock()
		if w.cmd == cmd { // the user closed the window, so the next click opens one
			w.cmd = nil
		}
		w.mu.Unlock()
	}()
}
