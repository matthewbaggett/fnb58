package main

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	_ "modernc.org/sqlite"
)

func defaultDB() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Documents", "gemini-backup", "fnb58", "power.db")
}

// auxSchema holds D+, D- and temperature, one row per data packet. It is a separate table, so the
// samples and events tables stay as older versions wrote them. Only the daemon creates it.
const auxSchema = `CREATE TABLE IF NOT EXISTS aux (t_us INTEGER NOT NULL, dp REAL, dn REAL, temp_c REAL);
CREATE INDEX IF NOT EXISTS aux_t ON aux(t_us);`

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)&_pragma=wal_autocheckpoint(20000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS samples (t_us INTEGER NOT NULL, v REAL NOT NULL, ma REAL NOT NULL);
CREATE INDEX IF NOT EXISTS samples_t ON samples(t_us);
CREATE TABLE IF NOT EXISTS events (t_us INTEGER NOT NULL, kind TEXT NOT NULL, from_ma REAL, to_ma REAL, note TEXT);
CREATE INDEX IF NOT EXISTS events_t ON events(t_us);`)
	return db, err
}

// openReadOnly opens an existing database without writing to it. It falls back to openDB when the
// file does not exist yet.
func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return openDB(path)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	if _, err := db.Exec("SELECT 1 FROM samples LIMIT 1"); err != nil {
		db.Close()
		return openDB(path)
	}
	return db, nil
}

type Bucket struct {
	T     float64 `json:"t"` // unix seconds (bucket start)
	AvgMA float64 `json:"avg_ma"`
	MinMA float64 `json:"min_ma"`
	MaxMA float64 `json:"max_ma"`
	AvgV  float64 `json:"avg_v"`
	N     int     `json:"n"`
}

type Result struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	BucketSec float64  `json:"bucket_s"`
	AvgMA     float64  `json:"avg_ma"`
	MinMA     float64  `json:"min_ma"`
	MaxMA     float64  `json:"max_ma"`
	AvgV      float64  `json:"avg_v"`
	Samples   int      `json:"samples"`
	Buckets   []Bucket `json:"buckets"`
}

func parseTime(s string, now time.Time) (time.Time, error) {
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 1e9 {
		return time.Unix(int64(f), 0), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, l := range []string{"15:04:05", "15:04"} {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q (use HH:MM[:SS], RFC3339 or unix seconds)", s)
}

func queryRange(db *sql.DB, from, to time.Time, bucket time.Duration) (*Result, error) {
	bu := bucket.Microseconds()
	rows, err := db.Query(`SELECT (t_us/?)*? AS b, AVG(ma), MIN(ma), MAX(ma), AVG(v), COUNT(*) FROM samples WHERE t_us>=? AND t_us<? GROUP BY b ORDER BY b`,
		bu, bu, from.UnixMicro(), to.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	r := &Result{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), BucketSec: bucket.Seconds(), MinMA: math.Inf(1), MaxMA: math.Inf(-1)}
	var sumMA, sumV float64
	for rows.Next() {
		var b int64
		var x Bucket
		if err := rows.Scan(&b, &x.AvgMA, &x.MinMA, &x.MaxMA, &x.AvgV, &x.N); err != nil {
			return nil, err
		}
		x.T = float64(b) / 1e6
		r.Buckets = append(r.Buckets, x)
		r.Samples += x.N
		sumMA += x.AvgMA * float64(x.N)
		sumV += x.AvgV * float64(x.N)
		r.MinMA = math.Min(r.MinMA, x.MinMA)
		r.MaxMA = math.Max(r.MaxMA, x.MaxMA)
	}
	if r.Samples > 0 {
		r.AvgMA, r.AvgV = sumMA/float64(r.Samples), sumV/float64(r.Samples)
	} else {
		r.MinMA, r.MaxMA = 0, 0
	}
	return r, rows.Err()
}

type Event struct {
	T      float64 `json:"t"`
	Time   string  `json:"time"`
	Kind   string  `json:"kind"`
	FromMA float64 `json:"from_ma"`
	ToMA   float64 `json:"to_ma"`
	Note   string  `json:"note,omitempty"`
}

func queryEvents(db *sql.DB, from, to time.Time, kind string) ([]Event, error) {
	q := "SELECT t_us,kind,COALESCE(from_ma,0),COALESCE(to_ma,0),COALESCE(note,'') FROM events WHERE t_us>=? AND t_us<?"
	args := []any{from.UnixMicro(), to.UnixMicro()}
	if kind != "" {
		q += " AND kind=?"
		args = append(args, kind)
	}
	rows, err := db.Query(q+" ORDER BY t_us", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var t int64
		var e Event
		if err := rows.Scan(&t, &e.Kind, &e.FromMA, &e.ToMA, &e.Note); err != nil {
			return nil, err
		}
		e.T = float64(t) / 1e6
		e.Time = time.UnixMicro(t).Format("15:04:05.0")
		out = append(out, e)
	}
	return out, rows.Err()
}

// GBucket is one time bucket for the GUI, with voltage and power as well as current.
type GBucket struct {
	T                   float64 // unix seconds, bucket start
	AvgMA, MinMA, MaxMA float64
	AvgV, MinV, MaxV    float64
	AvgMW               float64 // mean of v*ma, milliwatts
	N                   int
}

func queryGUI(db *sql.DB, from, to time.Time, bucket time.Duration) ([]GBucket, error) {
	bu := bucket.Microseconds()
	rows, err := db.Query(`SELECT (t_us/?)*? AS b, AVG(ma), MIN(ma), MAX(ma), AVG(v), MIN(v), MAX(v), AVG(v*ma), COUNT(*)
FROM samples WHERE t_us>=? AND t_us<? GROUP BY b ORDER BY b`, bu, bu, from.UnixMicro(), to.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GBucket
	for rows.Next() {
		var b int64
		var x GBucket
		if err := rows.Scan(&b, &x.AvgMA, &x.MinMA, &x.MaxMA, &x.AvgV, &x.MinV, &x.MaxV, &x.AvgMW, &x.N); err != nil {
			return nil, err
		}
		x.T = float64(b) / 1e6
		out = append(out, x)
	}
	return out, rows.Err()
}

// latest is the newest reading in the database.
type latest struct {
	T       time.Time
	V, MA   float64
	HasAux  bool
	DP, DN  float64
	TempC   float64
	Present bool
}

func queryLatest(db *sql.DB) latest {
	var l latest
	var t int64
	if err := db.QueryRow(`SELECT t_us, v, ma FROM samples ORDER BY t_us DESC LIMIT 1`).Scan(&t, &l.V, &l.MA); err != nil {
		return l
	}
	l.Present = true
	l.T = time.UnixMicro(t)
	var at int64
	if err := db.QueryRow(`SELECT t_us, dp, dn, temp_c FROM aux ORDER BY t_us DESC LIMIT 1`).Scan(&at, &l.DP, &l.DN, &l.TempC); err == nil && t-at < 5e6 {
		l.HasAux = true
	}
	return l
}
