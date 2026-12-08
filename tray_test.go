package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestHasGUI(t *testing.T) {
	cases := []struct {
		goos string
		env  map[string]string
		want bool
	}{
		{"darwin", nil, true},
		{"windows", nil, true},
		{"linux", nil, false},                               // a server, or a login over ssh
		{"linux", map[string]string{"DISPLAY": ":0"}, true}, // X11
		{"linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true},
		{"freebsd", map[string]string{"DISPLAY": ":1"}, true},
	}
	for _, c := range cases {
		if got := hasGUI(c.goos, env(c.env)); got != c.want {
			t.Errorf("hasGUI(%s, %v) = %v, want %v", c.goos, c.env, got, c.want)
		}
	}
}

func TestWantTray(t *testing.T) {
	none := env(nil)
	for _, c := range []struct {
		mode, goos string
		want       bool
		err        bool
	}{
		{"auto", "darwin", true, false},
		{"auto", "linux", false, false},
		{"on", "linux", true, false}, // the user asks for it
		{"off", "darwin", false, false},
		{"maybe", "darwin", false, true},
	} {
		got, err := wantTray(c.mode, c.goos, none)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("wantTray(%q, %q) = %v, %v", c.mode, c.goos, got, err)
		}
	}
}

func TestTrayLevel(t *testing.T) {
	for state, want := range map[string]string{
		"recording":               levelOK,
		"searching":               levelWait,
		"starting":                levelWait,
		"connected, no data":      levelWait,
		"error: no data for 10 s": levelErr,
		"error":                   levelErr,
	} {
		if got := trayLevel(state); got != want {
			t.Errorf("trayLevel(%q) = %q, want %q", state, got, want)
		}
	}
}

func TestTrayStatus(t *testing.T) {
	cases := []struct {
		state, transport, device string
		hz                       float64
		want                     string
	}{
		{"recording", "ble", "FNB58-053261", 10, "Recording · Bluetooth · FNB58-053261 · 10 Hz"},
		{"recording", "usb", "", 100, "Recording · USB · 100 Hz"},
		{"searching", "ble", "FNB58-053261", 0, "Waiting for the meter · Bluetooth · FNB58-053261"},
		{"searching", "ble", "", 9, "Waiting for the meter · Bluetooth"}, // no rate while the meter is silent
		{"error: no Bluetooth device matched in 15s", "ble", "", 0, "Retrying: no Bluetooth device matched in 15s · Bluetooth"},
		{"starting", "", "", 0, "Waiting for the meter"},
	}
	for _, c := range cases {
		if got := trayStatus(c.state, c.transport, c.device, c.hz); got != c.want {
			t.Errorf("trayStatus(%q) = %q, want %q", c.state, got, c.want)
		}
	}
}

func TestTrayIcon(t *testing.T) {
	var centres []uint32
	for _, level := range []string{levelOK, levelWait, levelErr} {
		b := trayIcon(level)
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: not a PNG: %v", level, err)
		}
		if r := img.Bounds(); r.Dx() != 64 || r.Dy() != 64 {
			t.Fatalf("%s: size %v", level, r)
		}
		// A corner is transparent, so the badge is round.
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Errorf("%s: the corner is not transparent", level)
		}
		// Near the rim, away from the pulse, the badge has the colour of its level.
		r, g, bl, a := img.At(32, 6).RGBA()
		if a == 0 {
			t.Errorf("%s: no badge at the top", level)
		}
		centres = append(centres, r>>8<<16|g>>8<<8|bl>>8)
	}
	if centres[0] == centres[1] || centres[1] == centres[2] || centres[0] == centres[2] {
		t.Errorf("the three levels need three colours: %x", centres)
	}
}

func TestWindowToggle(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-gui.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &windowToggle{exe: script, dbPath: "x.db"}
	running := func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.cmd != nil }
	w.toggle()
	if !running() {
		t.Fatal("the first click did not start the window")
	}
	w.toggle()
	if running() {
		t.Fatal("the second click did not stop the window")
	}
}
