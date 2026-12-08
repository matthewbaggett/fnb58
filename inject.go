package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Extra feeds. Another program can stream voltage and current readings into the database, to compare
// them with the meter or to check timing. A reading has a time, a feed name, and a voltage, a current,
// or both. Either value can be missing. The meter itself stays in `samples`.
const extSchema = `CREATE TABLE IF NOT EXISTS ext (t_us INTEGER NOT NULL, feed TEXT NOT NULL, v REAL, ma REAL);
CREATE INDEX IF NOT EXISTS ext_feed_t ON ext(feed, t_us);
CREATE INDEX IF NOT EXISTS ext_t ON ext(t_us);`

// reservedFeed is the name of the meter in `query -feed`. An injected feed can't use it.
const reservedFeed = "meter"

type extSample struct {
	T  int64 // microseconds since the Unix epoch
	V  sql.NullFloat64
	MA sql.NullFloat64
}

func validFeedName(s string) error {
	switch {
	case s == "":
		return errors.New("a feed needs a name: -feed NAME")
	case s == reservedFeed:
		return fmt.Errorf("the name %q is for the meter. Use another name", reservedFeed)
	case len(s) > 64:
		return errors.New("a feed name has at most 64 bytes")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("a feed name has no control characters")
		}
	}
	return nil
}

// toMicros turns a time value into microseconds since the Unix epoch. The unit is `auto`, `s`, `ms`, `us`, or `ns`.
// With auto, the size of the number decides: seconds below 1e11, milliseconds below 1e14, microseconds
// below 1e17, and nanoseconds at or past that.
func toMicros(v float64, unit string) (int64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("bad time %v", v)
	}
	if unit == "auto" {
		switch {
		case v < 1e11:
			unit = "s"
		case v < 1e14:
			unit = "ms"
		case v < 1e17:
			unit = "us"
		default:
			unit = "ns"
		}
	}
	switch unit {
	case "s":
		return int64(math.Round(v * 1e6)), nil
	case "ms":
		return int64(math.Round(v * 1e3)), nil
	case "us":
		return int64(math.Round(v)), nil
	case "ns":
		return int64(math.Round(v / 1e3)), nil
	}
	return 0, fmt.Errorf("unknown time unit %q (use auto, s, ms, us, or ns)", unit)
}

func nullable(s string) (sql.NullFloat64, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "null") || strings.EqualFold(s, "nan") {
		return sql.NullFloat64{}, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) {
		return sql.NullFloat64{}, fmt.Errorf("bad number %q", s)
	}
	return sql.NullFloat64{Float64: f, Valid: true}, nil
}

// parseFeedLine reads one line of a feed. It returns ok false for a line to skip: blank, a comment that
// starts with #, or a CSV header.
//
//	csv:   v,ma        or   t,v,ma           (an empty field is a missing value)
//	json:  {"t":1.7e9,"v":5.01,"ma":120.5}   (t is optional. "a" in amps works instead of "ma")
//
// A line with no time gets the arrival time. The offset shifts every time, to correct a clock that
// runs early or late.
func parseFeedLine(line, format, unit string, now time.Time, offset time.Duration) (s extSample, ok bool, err error) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return s, false, nil
	}
	if format == "auto" {
		format = "csv"
		if strings.HasPrefix(line, "{") {
			format = "json"
		}
	}
	s.T = now.UnixMicro()
	switch format {
	case "json":
		var m struct {
			T  *float64 `json:"t"`
			V  *float64 `json:"v"`
			MA *float64 `json:"ma"`
			A  *float64 `json:"a"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return s, false, fmt.Errorf("bad JSON: %v", err)
		}
		if m.T != nil {
			if s.T, err = toMicros(*m.T, unit); err != nil {
				return s, false, err
			}
		}
		if m.V != nil {
			s.V = sql.NullFloat64{Float64: *m.V, Valid: true}
		}
		switch {
		case m.MA != nil:
			s.MA = sql.NullFloat64{Float64: *m.MA, Valid: true}
		case m.A != nil:
			s.MA = sql.NullFloat64{Float64: *m.A * 1000, Valid: true}
		}
	case "csv":
		f := strings.Split(line, ",")
		switch len(f) {
		case 2:
		case 3:
			t, perr := strconv.ParseFloat(strings.TrimSpace(f[0]), 64)
			if perr != nil {
				if isHeader(f) {
					return s, false, nil
				}
				return s, false, fmt.Errorf("bad time %q", f[0])
			}
			if s.T, err = toMicros(t, unit); err != nil {
				return s, false, err
			}
			f = f[1:]
		default:
			return s, false, fmt.Errorf("want v,ma or t,v,ma, got %d fields", len(f))
		}
		if s.V, err = nullable(f[0]); err != nil {
			if isHeader(f) {
				return s, false, nil
			}
			return s, false, err
		}
		if s.MA, err = nullable(f[1]); err != nil {
			return s, false, err
		}
	default:
		return s, false, fmt.Errorf("unknown format %q (use auto, csv, or json)", format)
	}
	if !s.V.Valid && !s.MA.Valid {
		return s, false, errors.New("a reading needs a voltage or a current")
	}
	s.T += offset.Microseconds()
	return s, true, nil
}

// isHeader reports whether every field is a known column name, such as t, v, or ma.
func isHeader(f []string) bool {
	known := map[string]bool{"t": true, "time": true, "ts": true, "timestamp": true, "v": true, "volt": true, "volts": true,
		"voltage": true, "ma": true, "a": true, "amp": true, "amps": true, "current": true, "i": true}
	for _, x := range f {
		if !known[strings.ToLower(strings.TrimSpace(x))] {
			return false
		}
	}
	return true
}

// insertExt writes readings of one feed in one transaction.
func insertExt(db *sql.DB, feed string, batch []extSample) error {
	if len(batch) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	st, err := tx.Prepare("INSERT INTO ext(t_us,feed,v,ma) VALUES(?,?,?,?)")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer st.Close()
	for _, s := range batch {
		if _, err := st.Exec(s.T, feed, s.V, s.MA); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// streamFeed reads lines from r until the end, and writes readings in batches of at most maxBatch
// readings or every flushEvery. It returns the number of readings stored and of lines it skipped.
func streamFeed(db *sql.DB, feed string, r io.Reader, format, unit string, offset time.Duration, flushEvery time.Duration, maxBatch int, warn func(string)) (stored, bad int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var batch []extSample
	last := time.Now()
	flush := func() error {
		if err := insertExt(db, feed, batch); err != nil {
			return err
		}
		stored += len(batch)
		batch = batch[:0]
		last = time.Now()
		return nil
	}
	for n := 1; sc.Scan(); n++ {
		s, ok, perr := parseFeedLine(sc.Text(), format, unit, time.Now(), offset)
		if perr != nil {
			bad++
			if bad <= 5 {
				warn(fmt.Sprintf("line %d skipped: %v", n, perr))
			}
			continue
		}
		if ok {
			batch = append(batch, s)
		}
		if len(batch) >= maxBatch || (len(batch) > 0 && time.Since(last) >= flushEvery) {
			if err := flush(); err != nil {
				return stored, bad, err
			}
		}
	}
	if err := sc.Err(); err != nil {
		_ = flush()
		return stored, bad, err
	}
	return stored, bad, flush()
}

// fnb58 inject -feed NAME [-v 5.01] [-ma 120] [file]   one reading, or a stream from a file or stdin
func inject(args []string) {
	fs := flag.NewFlagSet("inject", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	feed := fs.String("feed", "", "name of the feed (required)")
	format := fs.String("format", "auto", "line format: auto, csv (v,ma or t,v,ma) or json")
	unit := fs.String("t-unit", "auto", "unit of a time value: auto, s, ms, us or ns")
	offset := fs.Duration("offset", 0, "add this to every time, for a clock that runs early or late (for example -150ms)")
	v := fs.Float64("v", math.NaN(), "one reading: voltage in volts")
	ma := fs.Float64("ma", math.NaN(), "one reading: current in milliamps")
	at := fs.String("at", "", "one reading: time (default now): HH:MM[:SS], RFC3339 or unix seconds")
	flushEvery := fs.Duration("flush", 500*time.Millisecond, "write a batch at least this often")
	quiet := fs.Bool("q", false, "no summary")
	kind := fs.String("kind", "", "how the window shows the feed: line (default), number (a card) or gauge (named stages)")
	showUnit := fs.String("unit", "", "unit of a number feed, for example s")
	stages := fs.String("stages", "", "stages of a gauge: 0=off,1=boot,2=run. A name with no number takes its place in the list")
	value := fs.Float64("value", math.NaN(), "one reading of a number or gauge feed (the same as -ma)")
	_ = fs.Parse(args) // the flag set exits on an error
	must(validFeedName(*feed))
	db, err := openDB(*dbp)
	must(err)
	_, err = db.Exec(extSchema)
	must(err)
	if !math.IsNaN(*value) {
		if !math.IsNaN(*ma) {
			must(errors.New("use -value or -ma, not both"))
		}
		*ma = *value
	}
	describing := *kind != "" || *stages != "" || *showUnit != ""
	if describing {
		k := *kind
		if k == "" && *stages != "" {
			k = kindGauge
		}
		if k == "" {
			k = kindNumber
		}
		must(validKind(k))
		st, err := parseStages(*stages)
		must(err)
		if k == kindGauge && len(st) == 0 {
			must(errors.New("a gauge needs -stages, for example -stages 0=off,1=boot,2=run"))
		}
		must(saveFeedMeta(db, FeedMeta{Feed: *feed, Kind: k, Unit: *showUnit, Stages: st}))
		if math.IsNaN(*v) && math.IsNaN(*ma) && fs.NArg() == 0 {
			return // only describing the feed. To describe it and stream, name a file or give -
		}
	}

	if !math.IsNaN(*v) || !math.IsNaN(*ma) {
		s := extSample{T: time.Now().UnixMicro()}
		if *at != "" {
			t, err := parseTime(*at, time.Now())
			must(err)
			s.T = t.UnixMicro()
		}
		s.T += offset.Microseconds()
		if !math.IsNaN(*v) {
			s.V = sql.NullFloat64{Float64: *v, Valid: true}
		}
		if !math.IsNaN(*ma) {
			s.MA = sql.NullFloat64{Float64: *ma, Valid: true}
		}
		must(insertExt(db, *feed, []extSample{s}))
		return
	}

	var in io.Reader = os.Stdin
	if p := fs.Arg(0); p != "" && p != "-" {
		f, err := os.Open(p)
		must(err)
		defer f.Close()
		in = f
	}
	stored, bad, err := streamFeed(db, *feed, in, *format, *unit, *offset, *flushEvery, 500, func(m string) { fmt.Fprintln(os.Stderr, "fnb58:", m) })
	if !*quiet {
		fmt.Fprintf(os.Stderr, "injected %d readings into feed %q (%d lines skipped)\n", stored, *feed, bad)
	}
	must(err)
}

// FeedInfo describes one injected feed.
type FeedInfo struct {
	Name    string  `json:"feed"`
	Samples int     `json:"samples"`
	First   string  `json:"first"`
	Last    string  `json:"last"`
	Hz      float64 `json:"rate_hz"`
}

func queryFeeds(db *sql.DB) ([]FeedInfo, error) {
	rows, err := db.Query(`SELECT feed, COUNT(*), MIN(t_us), MAX(t_us) FROM ext GROUP BY feed ORDER BY feed`)
	if err != nil {
		return nil, nil // no ext table yet
	}
	defer rows.Close()
	var out []FeedInfo
	for rows.Next() {
		var f FeedInfo
		var lo, hi int64
		if err := rows.Scan(&f.Name, &f.Samples, &lo, &hi); err != nil {
			return nil, err
		}
		f.First, f.Last = time.UnixMicro(lo).Format("2006-01-02 15:04:05"), time.UnixMicro(hi).Format("2006-01-02 15:04:05")
		if hi > lo {
			f.Hz = float64(f.Samples-1) / (float64(hi-lo) / 1e6)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// fnb58 feeds [-json]
func feeds(args []string) {
	fs := flag.NewFlagSet("feeds", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args) // the flag set exits on an error
	db, err := openDB(*dbp)
	must(err)
	list, err := queryFeeds(db)
	must(err)
	if *asJSON {
		must(json.NewEncoder(os.Stdout).Encode(list))
		return
	}
	meta := queryFeedMeta(db)
	for _, f := range list {
		kind := kindLine
		if m, ok := meta[f.Name]; ok {
			kind = m.Kind
		}
		fmt.Printf("%-24s %-6s %8d readings  %s to %s  %.1f Hz\n", f.Name, kind, f.Samples, f.First, f.Last, f.Hz)
	}
}

// queryRangeFeed is queryRange for an injected feed. A missing voltage or current counts as no reading.
func queryRangeFeed(db *sql.DB, feed string, from, to time.Time, bucket time.Duration) (*Result, error) {
	bu := bucket.Microseconds()
	rows, err := db.Query(`SELECT (t_us/?)*? AS b, AVG(ma), MIN(ma), MAX(ma), AVG(v), COUNT(*), COUNT(ma), COUNT(v)
FROM ext WHERE feed=? AND t_us>=? AND t_us<? GROUP BY b ORDER BY b`, bu, bu, feed, from.UnixMicro(), to.UnixMicro())
	if err != nil {
		return nil, fmt.Errorf("no extra feeds in this database yet (%v)", err)
	}
	defer rows.Close()
	r := &Result{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), BucketSec: bucket.Seconds(), MinMA: math.Inf(1), MaxMA: math.Inf(-1)}
	var sumMA, sumV float64
	var nMA, nV int
	for rows.Next() {
		var b int64
		var avgMA, minMA, maxMA, avgV sql.NullFloat64
		var n, cMA, cV int
		if err := rows.Scan(&b, &avgMA, &minMA, &maxMA, &avgV, &n, &cMA, &cV); err != nil {
			return nil, err
		}
		x := Bucket{T: float64(b) / 1e6, AvgMA: avgMA.Float64, MinMA: minMA.Float64, MaxMA: maxMA.Float64, AvgV: avgV.Float64, N: n}
		r.Buckets = append(r.Buckets, x)
		r.Samples += n
		if cMA > 0 {
			sumMA += avgMA.Float64 * float64(cMA)
			nMA += cMA
			r.MinMA, r.MaxMA = math.Min(r.MinMA, minMA.Float64), math.Max(r.MaxMA, maxMA.Float64)
		}
		if cV > 0 {
			sumV += avgV.Float64 * float64(cV)
			nV += cV
		}
	}
	if nMA > 0 {
		r.AvgMA = sumMA / float64(nMA)
	} else {
		r.MinMA, r.MaxMA = 0, 0
	}
	if nV > 0 {
		r.AvgV = sumV / float64(nV)
	}
	return r, rows.Err()
}

// extBuckets returns one quantity of a feed as buckets for the graphs. col is "v" or "ma". The value is in
// AvgV, MinV and MaxV for "v", and in AvgMA, MinMA and MaxMA for "ma".
func extBuckets(db *sql.DB, feed, col string, from, to time.Time, bucket time.Duration) ([]GBucket, error) {
	if col != "v" && col != "ma" {
		return nil, fmt.Errorf("bad column %q", col)
	}
	bu := bucket.Microseconds()
	rows, err := db.Query(fmt.Sprintf(`SELECT (t_us/?)*? AS b, AVG(%[1]s), MIN(%[1]s), MAX(%[1]s), COUNT(*)
FROM ext WHERE feed=? AND %[1]s IS NOT NULL AND t_us>=? AND t_us<? GROUP BY b ORDER BY b`, col), bu, bu, feed, from.UnixMicro(), to.UnixMicro())
	if err != nil {
		return nil, nil // no ext table yet
	}
	defer rows.Close()
	var out []GBucket
	for rows.Next() {
		var b int64
		var avg, lo, hi float64
		var x GBucket
		if err := rows.Scan(&b, &avg, &lo, &hi, &x.N); err != nil {
			return nil, err
		}
		x.T = float64(b) / 1e6
		if col == "v" {
			x.AvgV, x.MinV, x.MaxV = avg, lo, hi
		} else {
			x.AvgMA, x.MinMA, x.MaxMA = avg, lo, hi
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// extFeedNames lists the feeds that have readings in a range, at most limit of them.
func extFeedNames(db *sql.DB, from, to time.Time, limit int) []string {
	rows, err := db.Query(`SELECT DISTINCT feed FROM ext WHERE t_us>=? AND t_us<?`, from.UnixMicro(), to.UnixMicro())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
