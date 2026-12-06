package main

import (
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

// frame builds a 64-byte data report from four samples.
func frame(ss [4]Sample) []byte {
	b := make([]byte, 64)
	b[0], b[1] = 0xaa, 0x04
	for i, s := range ss {
		o := sampleOffset + sampleLen*i
		binary.LittleEndian.PutUint32(b[o:], uint32(math.Round(s.V*1e5)))
		binary.LittleEndian.PutUint32(b[o+4:], uint32(math.Round(s.MA/1000*1e5)))
		binary.LittleEndian.PutUint16(b[o+8:], uint16(math.Round(s.DP*1e3)))
		binary.LittleEndian.PutUint16(b[o+10:], uint16(math.Round(s.DN*1e3)))
		b[o+12] = 1
		binary.LittleEndian.PutUint16(b[o+13:], uint16(math.Round(s.TempC*10)))
	}
	return b
}

func TestDecodePacket(t *testing.T) {
	in := [4]Sample{
		{V: 5.0123, MA: 432.1, DP: 0.6, DN: 0.598, TempC: 27.4},
		{V: 4.9, MA: 0, DP: 0, DN: 0, TempC: 0},
		{V: 20.0, MA: 3000, DP: 3.3, DN: 3.3, TempC: 41.0},
		{V: 0, MA: 7000, DP: 0, DN: 0, TempC: 99.9},
	}
	out, ok := decodePacket(frame(in))
	if !ok {
		t.Fatal("data packet rejected")
	}
	for i := range in {
		if !near(out[i].V, in[i].V, 1e-5) || !near(out[i].MA, in[i].MA, 0.011) ||
			!near(out[i].DP, in[i].DP, 1e-3) || !near(out[i].DN, in[i].DN, 1e-3) || !near(out[i].TempC, in[i].TempC, 0.1) {
			t.Errorf("sample %d: got %+v, want %+v", i, out[i], in[i])
		}
	}
}

func TestDecodePacketRejects(t *testing.T) {
	good := frame([4]Sample{})
	cases := map[string][]byte{
		"short":      good[:63],
		"bad magic":  append([]byte{0x55}, good[1:]...),
		"other type": append([]byte{0xaa, 0x03}, good[2:]...),
	}
	for name, b := range cases {
		if _, ok := decodePacket(b); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPkt(t *testing.T) {
	p := pkt(0x83, 0x9e)
	if len(p) != 65 || p[0] != 0 || p[1] != 0xaa || p[2] != 0x83 || p[64] != 0x9e {
		t.Fatalf("bad packet % x", p)
	}
}

// The checksums of the init and keep-alive frames are known from the logger sources.
func TestCRC8(t *testing.T) {
	for cmd, want := range map[byte]byte{0x81: 0x8e, 0x82: 0x96, 0x83: 0x9e} {
		inner := make([]byte, 62)
		inner[0] = cmd
		if got := crc8(inner); got != want {
			t.Errorf("crc8 of command %#x = %#x, want %#x", cmd, got, want)
		}
	}
}

// run feeds a constant current for seconds (100 samples per second) and returns the events.
func run(d *detector, t0 int64, seconds float64, ma float64) []detectedEvent {
	var evs []detectedEvent
	n := int(seconds * 100)
	for i := 0; i < n; i++ {
		if ev, ok := d.feed(t0+int64(i)*10000, ma); ok {
			evs = append(evs, ev)
		}
	}
	return evs
}

func TestDetectorSteadyNoEvents(t *testing.T) {
	d := &detector{}
	if evs := run(d, 1e9, 10, 300); len(evs) != 0 {
		t.Fatalf("steady load gave events: %+v", evs)
	}
}

func TestDetectorSmallDriftIgnored(t *testing.T) {
	d := &detector{}
	run(d, 1e9, 5, 300)
	if evs := run(d, 1e9+5e6, 5, 340); len(evs) != 0 { // inside max(30, 25 %) = 75 mA
		t.Fatalf("small drift gave events: %+v", evs)
	}
}

func TestDetectorKinds(t *testing.T) {
	cases := []struct {
		name     string
		from, to float64
		kind     string
	}{
		{"step up", 300, 700, "step_up"},
		{"step down", 700, 300, "step_down"},
		{"off", 300, 2, "off"},
		{"on", 2, 300, "on"},
	}
	for _, c := range cases {
		d := &detector{}
		run(d, 1e9, 5, c.from)
		evs := run(d, 1e9+5e6, 5, c.to)
		if len(evs) != 1 {
			t.Errorf("%s: %d events, want 1: %+v", c.name, len(evs), evs)
			continue
		}
		e := evs[0]
		if e.Kind != c.kind || !near(e.FromMA, c.from, 1) || !near(e.ToMA, c.to, 1) {
			t.Errorf("%s: got %+v", c.name, e)
		}
		if e.TUS < 1e9+5e6-1e6 || e.TUS > 1e9+5e6+2e6 { // stamped 600 ms before it latched
			t.Errorf("%s: event time %d is far from the step", c.name, e.TUS)
		}
	}
}

func TestDetectorLatchesOncePerStep(t *testing.T) {
	d := &detector{}
	run(d, 1e9, 5, 300)
	evs := run(d, 1e9+5e6, 20, 800)
	if len(evs) != 1 {
		t.Fatalf("got %d events for one step: %+v", len(evs), evs)
	}
}

func TestParseTime(t *testing.T) {
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.Local)
	got, err := parseTime("19:46:30", now)
	if err != nil || !got.Equal(time.Date(2026, 12, 5, 19, 46, 30, 0, time.Local)) {
		t.Fatalf("HH:MM:SS: %v %v", got, err)
	}
	if got, err = parseTime("1765000000", now); err != nil || got.Unix() != 1765000000 {
		t.Fatalf("unix: %v %v", got, err)
	}
	if _, err = parseTime("nonsense", now); err == nil {
		t.Fatal("accepted nonsense")
	}
}

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := time.Now().Add(-10 * time.Second).UnixMicro()
	for i := 0; i < 1000; i++ {
		if _, err := db.Exec("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)", base+int64(i)*10000, 5.0, 100+float64(i%2)*100); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", base+5e6, "mark", 0, 0, "hello")

	now := time.Now()
	r, err := queryRange(db, now.Add(-time.Minute), now, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.Samples != 1000 || !near(r.AvgMA, 150, 0.01) || r.MinMA != 100 || r.MaxMA != 200 || !near(r.AvgV, 5, 1e-9) {
		t.Fatalf("bad summary: %+v", r)
	}
	es, err := queryEvents(db, now.Add(-time.Minute), now.Add(time.Second), "mark")
	if err != nil || len(es) != 1 || es[0].Note != "hello" {
		t.Fatalf("bad events: %+v %v", es, err)
	}
	gb, err := queryGUI(db, now.Add(-time.Minute), now, time.Second)
	if err != nil || len(gb) == 0 || !near(gb[0].AvgMW, 5*gb[0].AvgMA, 1e-6) {
		t.Fatalf("bad gui buckets: %+v %v", gb, err)
	}

	// No aux table yet: no data and no error.
	if p, n, err := queryAux(db, now.Add(-time.Minute), now, time.Second); err != nil || p != nil || n != nil {
		t.Fatalf("aux on old schema: %v %v %v", p, n, err)
	}
	if _, err := db.Exec(auxSchema); err != nil {
		t.Fatal(err)
	}
	db.Exec("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)", (base/1e6+8)*1e6+100000, 3.3, 0.6, 30.0)
	db.Exec("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)", (base/1e6+8)*1e6+140000, 3.1, 0.6, 30.0)
	dp, dn, err := queryAux(db, now.Add(-time.Minute), now, time.Second)
	if err != nil || len(dp) != 1 || !near(dp[0].AvgV, 3.2, 1e-9) || dp[0].MaxV != 3.3 || !near(dn[0].AvgV, 0.6, 1e-9) {
		t.Fatalf("aux buckets: %+v %+v %v", dp, dn, err)
	}

	// An older database has no aux table. The read-only open must still work, with no aux data.
	ro, err := openReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	l := queryLatest(ro)
	if !l.Present || !l.HasAux {
		t.Fatalf("latest with aux: %+v", l)
	}
	if _, err := ro.Exec("INSERT INTO samples(t_us,v,ma) VALUES(1,1,1)"); err == nil {
		t.Fatal("read-only handle accepted a write")
	}
}

func TestQueryBus(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(auxSchema); err != nil {
		t.Fatal(err)
	}
	t0 := (time.Now().Add(-time.Minute).UnixMicro() / 1e6) * 1e6
	put := func(i int, dp, dn float64) {
		db.Exec("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)", t0+int64(i)*10000, dp, dn, 25.0)
	}
	// 100 steady samples, a reset of 3 samples, a steady stretch, then a noisy one.
	for i := 0; i < 100; i++ {
		put(i, 3.3, 0.0)
	}
	for i := 100; i < 103; i++ {
		put(i, 0.0, 0.0)
	}
	for i := 103; i < 200; i++ {
		put(i, 3.3, 0.0)
	}
	for i := 200; i < 300; i++ {
		put(i, 3.3+0.1*float64(i%2), 0.1*float64(i%2))
	}
	act, resets, err := queryBus(db, time.UnixMicro(t0), time.UnixMicro(t0+4e6), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(resets) != 1 || !near(resets[0].T, float64(t0+100*10000)/1e6, 1e-6) || resets[0].Kind != "usb_reset" {
		t.Fatalf("resets: %+v", resets)
	}
	if len(act) < 2 {
		t.Fatalf("buckets: %+v", act)
	}
	steady, noisy := act[0].AvgV, act[len(act)-1].AvgV
	if noisy <= steady*3 || noisy < 100 { // about 200 mV of change on the noisy second
		t.Fatalf("steady %.1f mV, noisy %.1f mV", steady, noisy)
	}
	// Lines that sit low from the start are not a reset: the bus was never up.
	db.Exec("DELETE FROM aux")
	for i := 0; i < 50; i++ {
		put(i, 0.0, 0.0)
	}
	if _, resets, _ = queryBus(db, time.UnixMicro(t0), time.UnixMicro(t0+1e6), time.Second); len(resets) != 0 {
		t.Fatalf("resets on a dead bus: %+v", resets)
	}
	// An old database with no aux table gives nothing and no error.
	old, _ := openDB(filepath.Join(t.TempDir(), "old.db"))
	defer old.Close()
	if a, r, err := queryBus(old, time.Now().Add(-time.Minute), time.Now(), time.Second); a != nil || r != nil || err != nil {
		t.Fatalf("old schema: %v %v %v", a, r, err)
	}
}

// A slow source, such as Bluetooth at 10 readings each second, leaves buckets with one reading. The first
// reading of the range has no neighbour, and its bucket used to make the whole query fail.
func TestQueryBusSlowSource(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(auxSchema); err != nil {
		t.Fatal(err)
	}
	t0 := (time.Now().Add(-time.Minute).UnixMicro() / 1e6) * 1e6
	for i := 0; i < 100; i++ {
		if _, err := db.Exec("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)", t0+int64(i)*100000, 0.01, 0.07, 28.0); err != nil {
			t.Fatal(err)
		}
	}
	act, _, err := queryBus(db, time.UnixMicro(t0), time.UnixMicro(t0+10e6), 75*time.Millisecond)
	if err != nil || len(act) == 0 {
		t.Fatalf("buckets %d, err %v", len(act), err)
	}
	for _, b := range act {
		if b.AvgV != 0 {
			t.Fatalf("a steady line has activity %v", b.AvgV)
		}
	}
}
