package main

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func TestToMicros(t *testing.T) {
	cases := []struct {
		v    float64
		unit string
		want int64
	}{
		{1.7e9, "auto", 1700000000000000},  // seconds
		{1.7e12, "auto", 1700000000000000}, // milliseconds
		{1.7e15, "auto", 1700000000000000}, // microseconds
		{1.7e18, "auto", 1700000000000000}, // nanoseconds
		{1700000000.25, "s", 1700000000250000},
		{5, "ms", 5000},
		{7, "us", 7},
		{9000, "ns", 9},
	}
	for _, c := range cases {
		got, err := toMicros(c.v, c.unit)
		if err != nil || got != c.want {
			t.Errorf("toMicros(%v, %s) = %v, %v; want %v", c.v, c.unit, got, err, c.want)
		}
	}
	if _, err := toMicros(-1, "s"); err == nil {
		t.Error("a negative time was accepted")
	}
	if _, err := toMicros(1, "h"); err == nil {
		t.Error("an unknown unit was accepted")
	}
}

func TestParseFeedLine(t *testing.T) {
	now := t0
	type want struct {
		ok  bool
		err bool
		t   int64
		v   *float64
		ma  *float64
	}
	f := func(x float64) *float64 { return &x }
	cases := []struct {
		line, format string
		w            want
	}{
		{"5.01,120.5", "auto", want{ok: true, t: now.UnixMicro(), v: f(5.01), ma: f(120.5)}},
		{"1700000000.5,5.01,120.5", "auto", want{ok: true, t: 1700000000500000, v: f(5.01), ma: f(120.5)}},
		{"5.01,", "csv", want{ok: true, t: now.UnixMicro(), v: f(5.01)}}, // no current
		{",120", "csv", want{ok: true, t: now.UnixMicro(), ma: f(120)}},  // no voltage
		{`{"t":1700000000,"v":3.3,"ma":15}`, "auto", want{ok: true, t: 1700000000000000, v: f(3.3), ma: f(15)}},
		{`{"v":3.3,"a":0.25}`, "json", want{ok: true, t: now.UnixMicro(), v: f(3.3), ma: f(250)}}, // amps
		{"", "auto", want{}},
		{"# comment", "auto", want{}},
		{"t,v,ma", "auto", want{}}, // header
		{"v,ma", "auto", want{}},   // header
		{"abc,1,2", "csv", want{err: true}},
		{"1,2,3,4", "csv", want{err: true}},
		{",", "csv", want{err: true}}, // no value at all
		{"{bad", "json", want{err: true}},
		{"1,2", "xml", want{err: true}},
	}
	for _, c := range cases {
		s, ok, err := parseFeedLine(c.line, c.format, "auto", now, 0)
		if (err != nil) != c.w.err || ok != c.w.ok {
			t.Errorf("%q: ok=%v err=%v, want ok=%v err=%v", c.line, ok, err, c.w.ok, c.w.err)
			continue
		}
		if !ok {
			continue
		}
		if s.T != c.w.t || s.V.Valid != (c.w.v != nil) || s.MA.Valid != (c.w.ma != nil) ||
			(c.w.v != nil && !near(s.V.Float64, *c.w.v, 1e-9)) || (c.w.ma != nil && !near(s.MA.Float64, *c.w.ma, 1e-9)) {
			t.Errorf("%q: got %+v", c.line, s)
		}
	}
}

func TestParseFeedLineOffset(t *testing.T) {
	s, _, err := parseFeedLine("1700000000,5,10", "csv", "auto", t0, -150*time.Millisecond)
	if err != nil || s.T != 1700000000000000-150000 {
		t.Fatalf("offset: %+v %v", s, err)
	}
}

func TestValidFeedName(t *testing.T) {
	for name, bad := range map[string]bool{"rail-3v3": false, "": true, "meter": true, "a\nb": true, strings.Repeat("x", 65): true, "ok name": false} {
		if (validFeedName(name) != nil) != bad {
			t.Errorf("%q: bad=%v", name, bad)
		}
	}
}

func newExtDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(extSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStreamFeedAndQuery(t *testing.T) {
	db := newExtDB(t)
	base := time.Now().Add(-time.Minute).Unix()
	var in strings.Builder
	in.WriteString("t,v,ma\n# a comment\n")
	for i := 0; i < 20; i++ { // 10 readings each second, one with no current
		ts := float64(base) + float64(i)*0.1
		ma := "100"
		if i == 5 {
			ma = ""
		}
		in.WriteString(strings.TrimRight(strings.TrimRight(formatF(ts), "0"), ".") + ",3.3," + ma + "\n")
	}
	in.WriteString("garbage line\n")
	var warns []string
	stored, bad, err := streamFeed(db, "rail", strings.NewReader(in.String()), "auto", "auto", 0, time.Hour, 7, func(m string) { warns = append(warns, m) })
	if err != nil || stored != 20 || bad != 1 || len(warns) != 1 {
		t.Fatalf("stored %d bad %d warns %v err %v", stored, bad, warns, err)
	}
	r, err := queryRangeFeed(db, "rail", time.Unix(base-1, 0), time.Unix(base+10, 0), time.Second)
	if err != nil || r.Samples != 20 || !near(r.AvgMA, 100, 1e-9) || !near(r.AvgV, 3.3, 1e-9) {
		t.Fatalf("query: %+v %v", r, err)
	}
	list, err := queryFeeds(db)
	if err != nil || len(list) != 1 || list[0].Name != "rail" || list[0].Samples != 20 || list[0].Hz < 9 || list[0].Hz > 11 {
		t.Fatalf("feeds: %+v %v", list, err)
	}
	cur, err := extBuckets(db, "rail", "ma", time.Unix(base-1, 0), time.Unix(base+10, 0), 500*time.Millisecond)
	if err != nil || len(cur) == 0 {
		t.Fatalf("buckets: %v %v", cur, err)
	}
	n := 0
	for _, b := range cur {
		n += b.N
	}
	if n != 19 { // the reading with no current doesn't count
		t.Fatalf("current readings %d, want 19", n)
	}
	if names := extFeedNames(db, time.Unix(base-1, 0), time.Unix(base+10, 0), 3); len(names) != 1 || names[0] != "rail" {
		t.Fatalf("names %v", names)
	}
}

func TestQueryFeedWithoutTable(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := queryRangeFeed(db, "x", time.Now().Add(-time.Minute), time.Now(), time.Second); err == nil {
		t.Error("no error without a table")
	}
	if l, err := queryFeeds(db); err != nil || l != nil {
		t.Errorf("feeds: %v %v", l, err)
	}
	if b, err := extBuckets(db, "x", "ma", time.Now().Add(-time.Minute), time.Now(), time.Second); err != nil || b != nil {
		t.Errorf("buckets: %v %v", b, err)
	}
	if _, err := extBuckets(db, "x", "bad", time.Now(), time.Now(), time.Second); err == nil {
		t.Error("a bad column was accepted")
	}
}

func TestMedianGap(t *testing.T) {
	d := []GBucket{{T: 0}, {T: 1}, {T: 2}, {T: 10}, {T: 11}}
	if g := medianGap(d); g != 1 {
		t.Errorf("median gap %v", g)
	}
	if medianGap(nil) != 0 {
		t.Error("empty")
	}
}

func formatF(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }
