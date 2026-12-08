package main

import (
	"database/sql"
	"testing"
)

func TestParseStages(t *testing.T) {
	st, err := parseStages("2=run, 0=off,1=boot")
	if err != nil {
		t.Fatal(err)
	}
	if got := formatStages(st); got != "0=off,1=boot,2=run" {
		t.Errorf("stages not sorted by value: %s", got)
	}
	st, _ = parseStages("off,boot,run") // a name with no number takes its place
	if len(st) != 3 || st[2].Value != 2 || st[2].Label != "run" {
		t.Errorf("bad positional stages: %+v", st)
	}
	if _, err := parseStages("x=off"); err == nil {
		t.Error("a stage with a value that is no number must fail")
	}
}

func TestCurrentStage(t *testing.T) {
	st, _ := parseStages("0=off,5=boot,10=run")
	for v, want := range map[float64]int{-1: -1, 0: 0, 4.9: 0, 5: 1, 9: 1, 10: 2, 99: 2} {
		if got := currentStage(st, v); got != want {
			t.Errorf("currentStage(%v) = %d, want %d", v, got, want)
		}
	}
}

func TestFeedMetaRoundTrip(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if got := queryFeedMeta(db); len(got) != 0 {
		t.Fatalf("an empty database has no feed meta: %v", got)
	}
	st, _ := parseStages("0=off,1=on")
	if err := saveFeedMeta(db, FeedMeta{Feed: "a", Kind: kindGauge, Stages: st}); err != nil {
		t.Fatal(err)
	}
	if err := saveFeedMeta(db, FeedMeta{Feed: "b", Kind: kindNumber, Unit: "s"}); err != nil {
		t.Fatal(err)
	}
	got := queryFeedMeta(db)
	if got["a"].Kind != kindGauge || len(got["a"].Stages) != 2 || got["b"].Unit != "s" {
		t.Errorf("bad round trip: %+v", got)
	}
	if list := shownFeeds(got); len(list) != 2 || list[0].Feed != "a" {
		t.Errorf("bad shown feeds: %+v", list)
	}
}

func TestFormatFeedNumber(t *testing.T) {
	for v, want := range map[float64]string{30: "30", 1.5: "1.5", 0.12345: "0.123", -2: "-2"} {
		if got := formatFeedNumber(v); got != want {
			t.Errorf("formatFeedNumber(%v) = %q, want %q", v, got, want)
		}
	}
}
