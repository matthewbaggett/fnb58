package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

func niceMax(v float64) float64 {
	if v < 10 {
		return 10
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if v <= m*p {
			return m * p
		}
	}
	return 10 * p
}

func writeSVG(path string, r *Result, from, to time.Time, evs ...Event) error {
	const W, H, L, R, T, B = 1000, 400, 60, 20, 30, 40
	if len(r.Buckets) == 0 {
		return fmt.Errorf("no samples in range")
	}
	span := to.Sub(from).Seconds()
	ymax := niceMax(r.MaxMA)
	x := func(t float64) float64 { return L + (t-float64(from.UnixMicro())/1e6)/span*(W-L-R) }
	y := func(v float64) float64 { return T + float64(H-T-B)*(1-v/ymax) }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" font-family="sans-serif" font-size="12"><rect width="%d" height="%d" fill="#fff"/>`, W, H, W, H)
	fmt.Fprintf(&b, `<text x="%d" y="18" font-size="14">Board current %s to %s: avg %.0f mA, min %.0f, max %.0f, %.2f V</text>`, L, from.Format("15:04:05"), to.Format("15:04:05"), r.AvgMA, r.MinMA, r.MaxMA, r.AvgV)
	for i := 0; i <= 4; i++ {
		yy := y(ymax * float64(i) / 4)
		fmt.Fprintf(&b, `<line x1="%d" x2="%d" y1="%.1f" y2="%.1f" stroke="#ddd"/><text x="%d" y="%.1f" text-anchor="end">%.0f</text>`, L, W-R, yy, yy, L-6, yy+4, ymax*float64(i)/4)
	}
	for i := 0; i <= 5; i++ {
		tt := from.Add(time.Duration(span * float64(i) / 5 * float64(time.Second)))
		fmt.Fprintf(&b, `<text x="%.1f" y="%d" text-anchor="middle">%s</text>`, float64(L)+float64(W-L-R)*float64(i)/5, H-B+18, tt.Format("15:04:05"))
	}
	fmt.Fprintf(&b, `<text x="14" y="%d" transform="rotate(-90 14 %d)" text-anchor="middle">mA</text>`, H/2, H/2)
	var up, down []string
	bw := math.Max(r.BucketSec/span*(W-L-R), 1)
	for _, k := range r.Buckets {
		xx := x(k.T)
		up = append(up, fmt.Sprintf("%.1f,%.1f %.1f,%.1f", xx, y(k.MaxMA), xx+bw, y(k.MaxMA)))
		down = append([]string{fmt.Sprintf("%.1f,%.1f %.1f,%.1f", xx, y(k.MinMA), xx+bw, y(k.MinMA))}, down...)
	}
	fmt.Fprintf(&b, `<polygon points="%s" fill="#2a6fdb" fill-opacity="0.35" stroke="#2a6fdb"/>`, strings.Join(append(up, down...), " "))
	for i, e := range evs {
		xx := x(e.T)
		label := fmt.Sprintf("%s %.0f→%.0f", e.Kind, e.FromMA, e.ToMA)
		if e.Kind == "mark" {
			label = "mark: " + e.Note
		}
		fmt.Fprintf(&b, `<line x1="%.1f" x2="%.1f" y1="%d" y2="%d" stroke="#d33" stroke-dasharray="4 3"/><text x="%.1f" y="%d" fill="#d33" font-size="11">%s</text>`, xx, xx, T, H-B, xx+3, T+12+(i%4)*12, label)
	}
	b.WriteString("</svg>")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func query(args []string) {
	fs := flag.NewFlagSet("query", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	last := fs.Duration("last", 0, "range ending now, e.g. 5m")
	fromS := fs.String("from", "", "range start: HH:MM[:SS], RFC3339 or unix seconds")
	toS := fs.String("to", "", "range end (default now)")
	bucket := fs.Duration("bucket", time.Second, "bucket size")
	jsonOut := fs.String("json", "", "write buckets as JSON ('-' = stdout)")
	csvOut := fs.String("csv", "", "write buckets as CSV ('-' = stdout)")
	svgOut := fs.String("svg", "", "write a chart as SVG")
	feed := fs.String("feed", "", "query an injected feed instead of the meter (see fnb58 feeds)")
	fs.Parse(args)
	db, err := openDB(*dbp)
	must(err)
	now := time.Now()
	to := now
	var from time.Time
	if *toS != "" {
		to, err = parseTime(*toS, now)
		must(err)
	}
	switch {
	case *fromS != "":
		from, err = parseTime(*fromS, now)
		must(err)
	case *last > 0:
		from = to.Add(-*last)
	default:
		from = to.Add(-5 * time.Minute)
	}
	var r *Result
	if *feed != "" && *feed != reservedFeed {
		r, err = queryRangeFeed(db, *feed, from, to, *bucket)
	} else {
		r, err = queryRange(db, from, to, *bucket)
	}
	must(err)
	fmt.Fprintf(os.Stderr, "%s to %s: %d samples, avg %.0f mA, min %.0f, max %.0f, %.2f V\n", from.Format("15:04:05"), to.Format("15:04:05"), r.Samples, r.AvgMA, r.MinMA, r.MaxMA, r.AvgV)
	out := func(p string) *os.File {
		if p == "-" {
			return os.Stdout
		}
		f, err := os.Create(p)
		must(err)
		return f
	}
	if *jsonOut != "" {
		f := out(*jsonOut)
		json.NewEncoder(f).Encode(r)
		if f != os.Stdout {
			f.Close()
		}
	}
	if *csvOut != "" {
		f := out(*csvOut)
		w := csv.NewWriter(f)
		w.Write([]string{"t_unix", "avg_ma", "min_ma", "max_ma", "avg_v", "n"})
		for _, k := range r.Buckets {
			w.Write([]string{fmt.Sprintf("%.3f", k.T), fmt.Sprintf("%.1f", k.AvgMA), fmt.Sprintf("%.1f", k.MinMA), fmt.Sprintf("%.1f", k.MaxMA), fmt.Sprintf("%.3f", k.AvgV), strconv.Itoa(k.N)})
		}
		w.Flush()
		if f != os.Stdout {
			f.Close()
		}
	}
	if *svgOut != "" {
		evs, _ := queryEvents(db, from, to, "")
		must(writeSVG(*svgOut, r, from, to, evs...))
	}
}

func printEvents(es []Event) {
	for _, e := range es {
		fmt.Printf("%s  %-9s %6.0f -> %6.0f mA  %s\n", e.Time, e.Kind, e.FromMA, e.ToMA, e.Note)
	}
}

// fnb58 events -last 10m [-kind on] [-json]
func events(args []string) {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	last := fs.Duration("last", 10*time.Minute, "range ending now")
	kind := fs.String("kind", "", "only this kind (on, off, step_up, step_down, mark)")
	asJSON := fs.Bool("json", false, "JSON output")
	fs.Parse(args)
	db, err := openDB(*dbp)
	must(err)
	now := time.Now()
	es, err := queryEvents(db, now.Add(-*last), now.Add(time.Second), *kind)
	must(err)
	if *asJSON {
		json.NewEncoder(os.Stdout).Encode(es)
	} else {
		printEvents(es)
	}
}

// fnb58 mark "text": insert a marker event now (to correlate actions with power events).
func mark(args []string) {
	fs := flag.NewFlagSet("mark", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	fs.Parse(args)
	db, err := openDB(*dbp)
	must(err)
	_, err = db.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", time.Now().UnixMicro(), "mark", 0, 0, strings.Join(fs.Args(), " "))
	must(err)
}

// fnb58 wait -kind step_up -min-to 300 -timeout 120s [-since 19:46:00]
// Blocks until a matching event is stored after -since (default: now); prints it and exits 0,
// or exits 1 on timeout. This is the latch: no need to poll or to ask the user what happened.
func wait(args []string) {
	fs := flag.NewFlagSet("wait", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	kind := fs.String("kind", "", "event kind (empty = any except mark)")
	minTo := fs.Float64("min-to", -1, "only events whose new level is at least this mA")
	maxTo := fs.Float64("max-to", -1, "only events whose new level is at most this mA")
	timeout := fs.Duration("timeout", 2*time.Minute, "give up after")
	since := fs.String("since", "", "only events after this time (default now)")
	fs.Parse(args)
	db, err := openDB(*dbp)
	must(err)
	from := time.Now()
	if *since != "" {
		from, err = parseTime(*since, from)
		must(err)
	}
	dl := time.Now().Add(*timeout)
	for time.Now().Before(dl) {
		es, err := queryEvents(db, from, time.Now().Add(time.Second), *kind)
		must(err)
		for _, e := range es {
			if *kind == "" && e.Kind == "mark" {
				continue
			}
			if *minTo >= 0 && e.ToMA < *minTo {
				continue
			}
			if *maxTo >= 0 && e.ToMA > *maxTo {
				continue
			}
			printEvents([]Event{e})
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "timeout")
	os.Exit(1)
}
