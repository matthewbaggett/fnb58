//go:build ignore

// gen-demo writes a synthetic database that looks like a development board on a meter, for
// screenshots and demos. It never touches a meter.
//
//	go run scripts/gen-demo.go -db demo.db            # one hour of history, ending now
//	go run scripts/gen-demo.go -db demo.db -live      # then keep adding samples in real time
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"time"

	_ "modernc.org/sqlite"
)

type step struct {
	minAgo float64 // minutes before the end of the history
	ma     float64
	kind   string
}

// The load schedule, oldest first.
var plan = []step{
	{-70, 3, ""}, {-62, 380, "on"}, {-60.5, 410, ""}, {-41, 920, "step_up"}, {-33, 430, "step_down"},
	{-20, 3, "off"}, {-18, 360, "on"}, {-9, 640, "step_up"},
}

func main() {
	path := flag.String("db", "demo.db", "SQLite file")
	live := flag.Bool("live", false, "keep adding samples after the history")
	flag.Parse()

	db, err := sql.Open("sqlite", "file:"+*path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)")
	if err != nil {
		panic(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS samples (t_us INTEGER NOT NULL, v REAL NOT NULL, ma REAL NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS samples_t ON samples(t_us)`,
		`CREATE TABLE IF NOT EXISTS events (t_us INTEGER NOT NULL, kind TEXT NOT NULL, from_ma REAL, to_ma REAL, note TEXT)`,
		`CREATE INDEX IF NOT EXISTS events_t ON events(t_us)`,
		`CREATE TABLE IF NOT EXISTS aux (t_us INTEGER NOT NULL, dp REAL, dn REAL, temp_c REAL)`,
		`CREATE INDEX IF NOT EXISTS aux_t ON aux(t_us)`,
		`DELETE FROM samples`, `DELETE FROM events`, `DELETE FROM aux`,
	} {
		if _, err := db.Exec(q); err != nil {
			panic(err)
		}
	}

	end := time.Now()
	start := end.Add(-70 * time.Minute)
	g := &gen{rng: rand.New(rand.NewSource(58))}

	tx, _ := db.Begin()
	smp, _ := tx.Prepare("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)")
	aux, _ := tx.Prepare("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)")
	n := 0
	for t := start; t.Before(end); t = t.Add(10 * time.Millisecond) {
		v, ma, dp, dn, temp := g.next(t.Sub(end).Minutes())
		smp.Exec(t.UnixMicro(), v, ma)
		aux.Exec(t.UnixMicro(), dp, dn, temp)
		n++
	}
	prev := 0.0
	for _, s := range plan {
		if s.kind != "" {
			t := end.Add(time.Duration(s.minAgo * float64(time.Minute)))
			tx.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", t.UnixMicro(), s.kind, prev, s.ma, "")
		}
		prev = s.ma
	}
	tx.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)",
		end.Add(-9*time.Minute-30*time.Second).UnixMicro(), "mark", 0, 0, "start benchmark")
	tx.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)",
		end.Add(-4*time.Minute).UnixMicro(), "mark", 0, 0, "unplug USB drive")
	tx.Commit()
	fmt.Println("history written:", n, "samples")

	if !*live {
		return
	}
	fmt.Println("adding samples live, press Ctrl-C to stop")
	for range time.Tick(40 * time.Millisecond) {
		now := time.Now()
		tx, _ := db.Begin()
		for i := 3; i >= 0; i-- {
			t := now.Add(-time.Duration(i) * 10 * time.Millisecond)
			v, ma, dp, dn, temp := g.next(0)
			tx.Exec("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)", t.UnixMicro(), v, ma)
			tx.Exec("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)", t.UnixMicro(), dp, dn, temp)
		}
		tx.Commit()
	}
}

type gen struct {
	rng  *rand.Rand
	cur  float64
	temp float64
	tick int
}

// next returns one sample for the given position in the plan (minutes relative to the end).
func (g *gen) next(minAgo float64) (v, ma, dp, dn, temp float64) {
	level := plan[len(plan)-1].ma
	for _, s := range plan {
		if minAgo >= s.minAgo {
			level = s.ma
		}
	}
	g.tick++
	if level > 8 {
		// A short pulse once a second, and a little noise.
		if g.tick%100 < 6 {
			level += 90
		}
		level += g.rng.NormFloat64() * 6
	} else {
		level += g.rng.Float64() * 0.4
	}
	g.cur += (level - g.cur) * 0.12
	ma = math.Max(g.cur, 0)
	v = 5.082 - 0.00028*ma + g.rng.NormFloat64()*0.0012
	g.temp += (23.5 + 0.014*ma - g.temp) * 0.00004
	temp = g.temp
	// Data lines: no device while the board is off, a full-speed device (D+ high) while it runs,
	// bursts of bus activity every 20 s, and a reset 1 s after each power on.
	switch {
	case g.cur < 8:
		dp, dn = 0.002+g.rng.Float64()*0.002, 0.002+g.rng.Float64()*0.002
	default:
		dp, dn = 3.300+g.rng.NormFloat64()*0.004, 0.010+g.rng.NormFloat64()*0.004
		if g.tick%2000 < 250 {
			dp += g.rng.NormFloat64() * 0.12
			dn += math.Abs(g.rng.NormFloat64()) * 0.25
		}
		for _, on := range []float64{-62, -18} {
			if dt := (minAgo - on) * 60; dt > 1.0 && dt < 1.05 {
				dp, dn = 0, 0
			}
		}
	}
	return
}
