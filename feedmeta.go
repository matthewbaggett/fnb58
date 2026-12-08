package main

import (
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// How an injected feed shows in the window. A feed is a line on the charts by default. A feed can instead be
// a number on a card, or a gauge with named stages. The program that injects the feed says which, with
// `inject -kind`. The window reads it from this table.
const feedMetaSchema = `CREATE TABLE IF NOT EXISTS feedmeta (feed TEXT PRIMARY KEY, kind TEXT NOT NULL, unit TEXT NOT NULL DEFAULT '', stages TEXT NOT NULL DEFAULT '');`

const (
	kindLine   = "line"   // a line on the current and voltage charts
	kindNumber = "number" // the newest value, as a number on a card
	kindGauge  = "gauge"  // the newest value, as a stage of a gauge
)

// stage is one step of a gauge.
type stage struct {
	Value float64
	Label string
}

// FeedMeta says how to show one feed.
type FeedMeta struct {
	Feed   string
	Kind   string
	Unit   string
	Stages []stage
}

// parseStages reads "0=off,1=boot,2=run". A name with no value takes its place in the list, from 0.
// The stages come back in the order of their values.
func parseStages(s string) ([]stage, error) {
	var out []stage
	for i, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		st := stage{Value: float64(i), Label: part}
		if k, v, ok := strings.Cut(part, "="); ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(k), 64)
			if err != nil {
				return nil, fmt.Errorf("bad stage %q: the part before = must be a number", part)
			}
			st = stage{Value: n, Label: strings.TrimSpace(v)}
		}
		out = append(out, st)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Value < out[b].Value })
	return out, nil
}

// formatStages is the opposite of parseStages.
func formatStages(st []stage) string {
	parts := make([]string, len(st))
	for i, s := range st {
		parts[i] = strconv.FormatFloat(s.Value, 'f', -1, 64) + "=" + s.Label
	}
	return strings.Join(parts, ",")
}

// currentStage gives the index of the last stage whose value is at or below v, or minus 1 when v is below them all.
func currentStage(st []stage, v float64) int {
	cur := -1
	for i, s := range st {
		if v >= s.Value-1e-9 {
			cur = i
		}
	}
	return cur
}

func validKind(k string) error {
	switch k {
	case kindLine, kindNumber, kindGauge:
		return nil
	}
	return fmt.Errorf("unknown -kind %q (use line, number or gauge)", k)
}

// saveFeedMeta stores how a feed shows. A later call replaces the earlier one.
func saveFeedMeta(db *sql.DB, m FeedMeta) error {
	if _, err := db.Exec(feedMetaSchema); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO feedmeta(feed,kind,unit,stages) VALUES(?,?,?,?)
ON CONFLICT(feed) DO UPDATE SET kind=excluded.kind, unit=excluded.unit, stages=excluded.stages`,
		m.Feed, m.Kind, m.Unit, formatStages(m.Stages))
	return err
}

// queryFeedMeta reads how every feed shows. A feed with no row is a line.
func queryFeedMeta(db *sql.DB) map[string]FeedMeta {
	out := map[string]FeedMeta{}
	rows, err := db.Query(`SELECT feed, kind, unit, stages FROM feedmeta`)
	if err != nil {
		return out // an older database has no table
	}
	defer rows.Close()
	for rows.Next() {
		var m FeedMeta
		var st string
		if rows.Scan(&m.Feed, &m.Kind, &m.Unit, &st) == nil {
			m.Stages, _ = parseStages(st)
			out[m.Feed] = m
		}
	}
	return out
}

// feedValue is the newest value of a feed: the current column, or the voltage when there is no current.
type feedValue struct {
	V    float64
	T    time.Time
	Have bool
}

func queryFeedValue(db *sql.DB, feed string) feedValue {
	var t int64
	var ma, v sql.NullFloat64
	err := db.QueryRow(`SELECT t_us, ma, v FROM ext WHERE feed=? AND (ma IS NOT NULL OR v IS NOT NULL) ORDER BY t_us DESC LIMIT 1`, feed).Scan(&t, &ma, &v)
	if err != nil {
		return feedValue{}
	}
	val := ma.Float64
	if !ma.Valid {
		val = v.Float64
	}
	return feedValue{V: val, T: time.UnixMicro(t), Have: true}
}

// formatFeedNumber shows a value with at most three decimals and no trailing zeros.
func formatFeedNumber(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
