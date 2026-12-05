package main

import "math"

// detectedEvent is a power event found by the detector.
type detectedEvent struct {
	TUS    int64
	Kind   string
	FromMA float64
	ToMA   float64
}

// detector latches power events from the current stream. It averages 200 ms buckets, keeps the last
// stable level, and emits an event when the 600 ms average leaves that level by more than
// max(30 mA, 25 %) for three buckets in a row. Kinds: on, off (below 8 mA), step_up, step_down.
type detector struct {
	bucketEnd int64
	sum       float64
	n         int
	win       []float64
	stable    float64
	have      bool
	pending   int
}

// feed adds one current reading (mA at time tus, microseconds). It returns an event when one latches.
func (d *detector) feed(tus int64, ma float64) (detectedEvent, bool) {
	if d.bucketEnd == 0 {
		d.bucketEnd = tus + 200000
	}
	d.sum += ma
	d.n++
	if tus < d.bucketEnd {
		return detectedEvent{}, false
	}
	avg := d.sum / float64(d.n)
	d.sum, d.n, d.bucketEnd = 0, 0, tus+200000
	d.win = append(d.win, avg)
	if len(d.win) > 3 {
		d.win = d.win[1:]
	}
	if len(d.win) < 3 {
		return detectedEvent{}, false
	}
	w := (d.win[0] + d.win[1] + d.win[2]) / 3
	if !d.have {
		d.stable, d.have = w, true
		return detectedEvent{}, false
	}
	thr := math.Max(30, 0.25*d.stable)
	if math.Abs(w-d.stable) <= thr && (w < 8) == (d.stable < 8) {
		d.pending = 0
		return detectedEvent{}, false
	}
	d.pending++
	if d.pending < 3 {
		return detectedEvent{}, false
	}
	kind := "step_up"
	switch {
	case w < 8 && d.stable >= 8:
		kind = "off"
	case w >= 8 && d.stable < 8:
		kind = "on"
	case w < d.stable:
		kind = "step_down"
	}
	ev := detectedEvent{TUS: tus - 600000, Kind: kind, FromMA: d.stable, ToMA: w}
	d.stable, d.pending = w, 0
	return ev, true
}
