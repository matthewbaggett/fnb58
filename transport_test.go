package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChooseBucket(t *testing.T) {
	cases := []struct {
		win  time.Duration
		hz   float64
		want time.Duration
	}{
		{time.Hour, 100, 5 * time.Second},              // wide window: the width decides, rounded up to a step
		{10 * time.Second, 100, 20 * time.Millisecond}, // USB: at most 800 buckets
		{10 * time.Second, 10, 100 * time.Millisecond}, // Bluetooth: one reading for each bucket
		{time.Second, 100, 10 * time.Millisecond},      // never below 10 ms
		{10 * time.Second, 0, 20 * time.Millisecond},   // rate unknown
	}
	for _, c := range cases {
		if got := chooseBucket(c.win, c.hz); got != c.want {
			t.Errorf("chooseBucket(%v, %v) = %v, want %v", c.win, c.hz, got, c.want)
		}
	}
}

// A rate that moves a little must not move the bucket grid. The line would change on every draw.
func TestChooseBucketIsStable(t *testing.T) {
	want := chooseBucket(time.Minute, 10)
	for _, hz := range []float64{9.6, 9.8, 10, 10.2, 10.4} {
		if got := chooseBucket(time.Minute, hz); got != want {
			t.Errorf("chooseBucket(1m, %v) = %v, want %v", hz, got, want)
		}
	}
}

func TestInferTransport(t *testing.T) {
	for hz, want := range map[float64]string{0: "", 10: "ble", 25: "ble", 100: "usb"} {
		if got := inferTransport(hz); got != want {
			t.Errorf("%v Hz: got %q", hz, got)
		}
	}
}

func TestSourceAndRate(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if tr, dev := querySource(db); tr != "" || dev != "" { // an older database has no table
		t.Fatalf("source on old schema: %q %q", tr, dev)
	}
	if queryRate(db) != 0 {
		t.Fatal("rate of an empty table is not 0")
	}
	if _, err := db.Exec(sourceSchema); err != nil {
		t.Fatal(err)
	}
	recordSource(db, "usb", "old")
	time.Sleep(2 * time.Millisecond)
	recordSource(db, "ble", "FNB58-053261")
	if tr, dev := querySource(db); tr != "ble" || dev != "FNB58-053261" {
		t.Fatalf("newest source: %q %q", tr, dev)
	}
	t0 := time.Now().Add(-time.Minute).UnixMicro()
	for i := 0; i < 100; i++ { // 10 samples each second
		if _, err := db.Exec("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)", t0+int64(i)*100000, 5.0, 80.0); err != nil {
			t.Fatal(err)
		}
	}
	if hz := queryRate(db); hz < 9.5 || hz > 10.5 {
		t.Fatalf("rate %v, want about 10", hz)
	}
}

func TestDaemonCommand(t *testing.T) {
	// USB: the program starts itself.
	c, err := daemonCommand("usb", "darwin", false, "/x/fnb58", "", "/d/p.db", "FNB58", "")
	if err != nil || c.Name != "/x/fnb58" || strings.Join(c.Args, " ") != "daemon -db /d/p.db" || c.Detached {
		t.Fatalf("usb: %+v %v", c, err)
	}
	// Bluetooth in a build that has it: the program starts itself.
	c, err = daemonCommand("ble", "linux", true, "/x/fnb58", "", "/d/p.db", "FNB58-053261", "")
	if err != nil || c.Name != "/x/fnb58" || !strings.Contains(strings.Join(c.Args, " "), "-transport ble -ble-name FNB58-053261") || c.Detached {
		t.Fatalf("ble: %+v %v", c, err)
	}
	// macOS without Bluetooth: through the app bundle, detached, with the address when given.
	c, err = daemonCommand("ble", "darwin", false, "/x/fnb58", "/A/fnb58.app", "/d/p.db", "FNB58", "UUID-1")
	want := "-n -a /A/fnb58.app --args daemon -transport ble -ble-name FNB58 -db /d/p.db -ble-addr UUID-1"
	if err != nil || c.Name != "/usr/bin/open" || strings.Join(c.Args, " ") != want || !c.Detached {
		t.Fatalf("bundle: %+v %v", c, err)
	}
	// Errors.
	if _, err = daemonCommand("ble", "darwin", false, "/x/fnb58", "", "/d/p.db", "FNB58", ""); err == nil {
		t.Error("no bundle: no error")
	}
	if _, err = daemonCommand("ble", "windows", false, "/x/fnb58", "", "/d/p.db", "FNB58", ""); err == nil {
		t.Error("no Bluetooth on windows: no error")
	}
	if _, err = daemonCommand("wifi", "linux", true, "/x/fnb58", "", "/d/p.db", "FNB58", ""); err == nil {
		t.Error("unknown transport: no error")
	}
}

func TestFindApp(t *testing.T) {
	has := func(set ...string) func(string) bool {
		return func(p string) bool {
			for _, s := range set {
				if s == p {
					return true
				}
			}
			return false
		}
	}
	home := "/Users/me"
	support := "/Users/me/Library/Application Support/fnb58/fnb58.app"
	if got := findApp("", "/opt/x/fnb58", home, has(support)); got != support {
		t.Errorf("support folder: %q", got)
	}
	if got := findApp("", "/opt/x/fnb58", home, has(support, "/opt/x/fnb58.app")); got != "/opt/x/fnb58.app" {
		t.Errorf("next to the program must win: %q", got)
	}
	if got := findApp("/custom.app", "/opt/x/fnb58", home, has(support, "/custom.app")); got != "/custom.app" {
		t.Errorf("the setting must win: %q", got)
	}
	if got := findApp("/missing.app", "/opt/x/fnb58", home, has()); got != "" {
		t.Errorf("nothing exists: %q", got)
	}
}

func TestFindGaps(t *testing.T) {
	d := []GBucket{{T: 0}, {T: 0.1}, {T: 0.2}, {T: 5.0}, {T: 5.1}}
	got := findGaps(d, 0.1, 0.5, 5, 5.3)
	if len(got) != 1 || !near(got[0][0], 0.3, 1e-9) || got[0][1] != 5.0 {
		t.Fatalf("inner gap: %v", got)
	}
	// The recorder writes in batches, so a late last bucket isn't a gap until trailGap.
	if got = findGaps(d, 0.1, 0.5, 5, 8); len(got) != 1 {
		t.Fatalf("trailing gap too early: %v", got)
	}
	if got = findGaps(d, 0.1, 0.5, 5, 11); len(got) != 2 || !near(got[1][0], 5.2, 1e-9) || got[1][1] != 11 {
		t.Fatalf("trailing gap: %v", got)
	}
	if findGaps(nil, 0.1, 0.5, 5, 10) != nil {
		t.Fatal("gap in no data")
	}
}

func TestHeartbeat(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, _, _, ok := queryHeartbeat(db); ok { // an older database has no table
		t.Fatal("heartbeat on old schema")
	}
	if _, err := db.Exec(heartbeatSchema); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := queryHeartbeat(db); ok {
		t.Fatal("heartbeat before the first beat")
	}
	beat(db, "ble", "searching")
	beat(db, "ble", "recording") // one row, updated in place
	age, tr, st, ok := queryHeartbeat(db)
	if !ok || tr != "ble" || st != "recording" || age > 2*time.Second || age < 0 {
		t.Fatalf("heartbeat: %v %q %q %v", age, tr, st, ok)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM heartbeat").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d heartbeat rows", n)
	}
}

func TestRefreshInterval(t *testing.T) {
	ms := time.Millisecond
	cases := []struct {
		win, cost, want time.Duration
	}{
		{10 * time.Second, 0, 100 * ms},       // a short window gets the floor
		{time.Minute, 0, 100 * ms},            // 1 min moves one pixel in 55 ms: still the floor
		{5 * time.Minute, 0, 272 * ms},        // 5 min: one pixel in 272 ms
		{time.Hour, 0, 3 * time.Second},       // a long window needs few refreshes
		{10 * time.Second, 80 * ms, 320 * ms}, // a slow refresh backs off: 4 times its cost
		{time.Hour, 2 * time.Second, 8 * time.Second},
	}
	for _, c := range cases {
		if got := refreshInterval(c.win, c.cost); got < c.want-2*ms || got > c.want+2*ms {
			t.Errorf("refreshInterval(%v, %v) = %v, want %v", c.win, c.cost, got, c.want)
		}
	}
}
