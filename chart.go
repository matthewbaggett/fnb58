package main

import (
	"fmt"
	"image/color"
	"math"
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

// hover is shared by the charts, so one crosshair spans both.
type hover struct {
	on     bool
	t      float64 // unix seconds
	update func()
}

// series picks one quantity out of a bucket.
type series struct {
	name, unit string
	avg        func(GBucket) float64
	lo, hi     func(GBucket) float64
	zeroBased  bool
	floor      float64 // smallest top of a zero-based axis
	decimals   int
	color      color.Color
}

var (
	seriesCurrent = series{"Current", "mA",
		func(b GBucket) float64 { return b.AvgMA }, func(b GBucket) float64 { return b.MinMA }, func(b GBucket) float64 { return b.MaxMA },
		true, 10, 0, colAccent}
	seriesVoltage = series{"Voltage", "V",
		func(b GBucket) float64 { return b.AvgV }, func(b GBucket) float64 { return b.MinV }, func(b GBucket) float64 { return b.MaxV },
		false, 0, 3, color.NRGBA{0xc9, 0xd1, 0xe0, 0xff}}
	seriesBus = series{"Bus activity", "mV",
		func(b GBucket) float64 { return b.AvgV }, func(b GBucket) float64 { return b.MinV }, func(b GBucket) float64 { return b.MaxV },
		true, 20, 0, colAccent}
	seriesDP = series{"D+", "V",
		func(b GBucket) float64 { return b.AvgV }, func(b GBucket) float64 { return b.MinV }, func(b GBucket) float64 { return b.MaxV },
		true, 1, 2, color.NRGBA{0xc9, 0xd1, 0xe0, 0xff}}
	seriesDN = series{"D\u2212", "V",
		func(b GBucket) float64 { return b.AvgV }, func(b GBucket) float64 { return b.MinV }, func(b GBucket) float64 { return b.MaxV },
		true, 1, 2, colWarn}
)

// overlay is one injected feed on a chart.
type overlay struct {
	name string
	col  color.Color
	data []GBucket
}

// medianGap is the usual time between two buckets, in seconds.
func medianGap(d []GBucket) float64 {
	if len(d) < 2 {
		return 0
	}
	g := make([]float64, 0, len(d)-1)
	for i := 1; i < len(d); i++ {
		g = append(g, d[i].T-d[i-1].T)
	}
	sort.Float64s(g)
	return g[len(g)/2]
}

// chart draws one series over time, with a min/max band, a grid, local-time labels, event markers
// and a hover read-out.
type chart struct {
	widget.BaseWidget
	s        series
	s2       *series // optional second line, drawn over the first
	data     []GBucket
	data2    []GBucket
	overlays []overlay // extra feeds, drawn as lines over the meter
	bucket   float64   // seconds
	from, to float64   // unix seconds
	events   []Event
	hv       *hover
	height   float32
	showEv   bool
}

func newChart(s series, hv *hover, height float32, showEvents bool) *chart {
	c := &chart{s: s, hv: hv, height: height, showEv: showEvents}
	c.ExtendBaseWidget(c)
	return c
}

func (c *chart) set(data []GBucket, bucket, from, to float64, ev []Event) {
	c.setPair(data, nil, bucket, from, to, ev)
}

func (c *chart) setPair(data, data2 []GBucket, bucket, from, to float64, ev []Event) {
	c.data, c.data2, c.bucket, c.from, c.to, c.events = data, data2, bucket, from, to, ev
	c.Refresh()
}

func (c *chart) CreateRenderer() fyne.WidgetRenderer {
	r := &chartRenderer{c: c}
	r.Refresh()
	return r
}

// desktop.Hoverable
func (c *chart) MouseIn(*desktop.MouseEvent) {}
func (c *chart) MouseMoved(e *desktop.MouseEvent) {
	w := float64(c.Size().Width)
	plotW := w - chartL - chartR
	if plotW <= 0 || c.to <= c.from {
		return
	}
	x := float64(e.Position.X) - chartL
	if x < 0 || x > plotW {
		c.hv.on = false
	} else {
		c.hv.on, c.hv.t = true, c.from+x/plotW*(c.to-c.from)
	}
	c.hv.update()
}
func (c *chart) MouseOut() { c.hv.on = false; c.hv.update() }

const (
	chartL, chartR, chartT, chartB = 62, 14, 10, 24
)

type chartRenderer struct {
	c    *chart
	objs []fyne.CanvasObject
	size fyne.Size
}

func (r *chartRenderer) MinSize() fyne.Size           { return fyne.NewSize(240, r.c.height) }
func (r *chartRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *chartRenderer) Destroy()                     {}
func (r *chartRenderer) Layout(s fyne.Size)           { r.size = s; r.build() }
func (r *chartRenderer) Refresh()                     { r.build(); canvasRefresh(r.c) }

func canvasRefresh(c *chart) { canvas.Refresh(c) }

// niceStep returns a round tick step for a range split into about n parts.
func niceStep(rng float64, n int) float64 {
	if rng <= 0 {
		return 1
	}
	raw := rng / float64(n)
	p := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*p {
			return m * p
		}
	}
	return 10 * p
}

var timeSteps = []float64{1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200}

func (r *chartRenderer) build() {
	c := r.c
	r.objs = r.objs[:0]
	w, h := float64(r.size.Width), float64(r.size.Height)
	if w < chartL+chartR+10 || h < chartT+chartB+10 {
		return
	}
	px0, px1 := float64(chartL), w-chartR
	py0, py1 := float64(chartT), h-chartB
	add := func(o fyne.CanvasObject) { r.objs = append(r.objs, o) }
	line := func(x1, y1, x2, y2 float64, col color.Color, width float32) {
		l := canvas.NewLine(col)
		l.StrokeWidth = width
		l.Position1 = fyne.NewPos(float32(x1), float32(y1))
		l.Position2 = fyne.NewPos(float32(x2), float32(y2))
		add(l)
	}
	text := func(s string, x, y float64, col color.Color, size float32, al fyne.TextAlign) {
		t := canvas.NewText(s, col)
		t.TextSize = size
		t.TextStyle = fyne.TextStyle{Monospace: true}
		sz := t.MinSize()
		switch al {
		case fyne.TextAlignTrailing:
			x -= float64(sz.Width)
		case fyne.TextAlignCenter:
			x -= float64(sz.Width) / 2
		}
		t.Move(fyne.NewPos(float32(x), float32(y-float64(sz.Height)/2)))
		add(t)
	}

	// Panel background.
	bg := canvas.NewRectangle(colSurface)
	bg.CornerRadius = 12
	bg.Resize(r.size)
	add(bg)

	// Value range.
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, b := range c.data {
		lo, hi = math.Min(lo, c.s.lo(b)), math.Max(hi, c.s.hi(b))
	}
	for _, ov := range c.overlays {
		for _, b := range ov.data {
			lo, hi = math.Min(lo, c.s.avg(b)), math.Max(hi, c.s.avg(b))
		}
	}
	if c.s2 != nil {
		for _, b := range c.data2 {
			lo, hi = math.Min(lo, c.s2.lo(b)), math.Max(hi, c.s2.hi(b))
		}
	}
	if math.IsInf(lo, 1) {
		lo, hi = 0, 1
	}
	if c.s.zeroBased {
		lo = 0
		hi = math.Max(hi*1.08, c.s.floor)
	} else {
		pad := math.Max((hi-lo)*0.15, 0.02)
		lo, hi = lo-pad, hi+pad
	}
	step := niceStep(hi-lo, 4)
	lo, hi = math.Floor(lo/step)*step, math.Ceil(hi/step)*step
	if hi <= lo {
		hi = lo + step
	}
	yOf := func(v float64) float64 { return py1 - (v-lo)/(hi-lo)*(py1-py0) }
	span := c.to - c.from
	if span <= 0 {
		span = 1
	}
	xOf := func(t float64) float64 { return px0 + (t-c.from)/span*(px1-px0) }

	// Horizontal grid and y labels.
	for v := lo; v <= hi+step/2; v += step {
		y := yOf(v)
		line(px0, y, px1, y, colGrid, 1)
		text(fmt.Sprintf("%.*f", c.s.decimals, v), px0-8, y, colMuted, 11, fyne.TextAlignTrailing)
	}
	text(c.s.unit, 10, py1+13, colMuted, 11, fyne.TextAlignLeading)

	// Vertical grid and time labels in local time.
	ts := timeSteps[len(timeSteps)-1]
	for _, s := range timeSteps {
		if span/s <= 7 {
			ts = s
			break
		}
	}
	_, off := time.Unix(int64(c.from), 0).Zone()
	first := math.Ceil((c.from+float64(off))/ts)*ts - float64(off)
	layout := "15:04:05"
	if ts >= 60 {
		layout = "15:04"
	}
	for t := first; t <= c.to; t += ts {
		x := xOf(t)
		line(x, py0, x, py1, colGrid, 1)
		text(time.Unix(int64(t), 0).Format(layout), x, py1+13, colMuted, 11, fyne.TextAlignCenter)
	}

	// Min/max band and the average line. A gap larger than three buckets breaks the line.
	bw := math.Max(c.bucket/span*(px1-px0), 1)
	drawSeries := func(s series, data []GBucket, maxGap float64) {
		band := color.NRGBA{}
		if cc, ok := s.color.(color.NRGBA); ok {
			band = cc
			band.A = 0x30
		}
		for _, b := range data {
			x := xOf(b.T)
			if x+bw < px0 || x > px1 {
				continue
			}
			yh, yl := yOf(s.hi(b)), yOf(s.lo(b))
			rect := canvas.NewRectangle(band)
			rect.Move(fyne.NewPos(float32(math.Max(x, px0)), float32(yh)))
			rect.Resize(fyne.NewSize(float32(math.Min(bw, px1-math.Max(x, px0))), float32(math.Max(yl-yh, 1))))
			add(rect)
		}
		var prevX, prevY, prevT float64
		havePrev := false
		for _, b := range data {
			x := xOf(b.T) + bw/2
			if x < px0 || x > px1 {
				continue
			}
			y := yOf(s.avg(b))
			// Break the line at a real gap. A slow source, such as Bluetooth at 10 readings each second,
			// has buckets with no reading between two others, so the limit has a floor of 0.5 s.
			if havePrev && b.T-prevT <= maxGap {
				line(prevX, prevY, x, y, s.color, 1.8)
			}
			prevX, prevY, prevT, havePrev = x, y, b.T, true
		}
	}
	meterGap := math.Max(c.bucket*3, 0.5)
	// Shade the spans with no data, behind the lines, so a missing meter is not mistaken for zero.
	for _, gp := range findGaps(c.data, c.bucket, meterGap, math.Max(meterGap, 5), c.to) {
		x0, x1 := math.Max(xOf(gp[0]), px0), math.Min(xOf(gp[1]), px1)
		if x1-x0 < 2 {
			continue
		}
		shade := canvas.NewRectangle(color.NRGBA{0xe8, 0x9a, 0x4a, 0x26})
		shade.Move(fyne.NewPos(float32(x0), float32(py0)))
		shade.Resize(fyne.NewSize(float32(x1-x0), float32(py1-py0)))
		add(shade)
		if c.showEv && x1-x0 > 80 {
			text("no data", (x0+x1)/2, py1-12, colWarn, 11, fyne.TextAlignCenter)
		}
	}
	drawSeries(c.s, c.data, meterGap)
	if c.s2 != nil {
		drawSeries(*c.s2, c.data2, meterGap)
	}
	for _, ov := range c.overlays {
		flat := series{avg: c.s.avg, lo: c.s.avg, hi: c.s.avg, color: ov.col}
		drawSeries(flat, ov.data, math.Max(meterGap, 3*medianGap(ov.data)))
	}
	if len(c.overlays) > 0 {
		text("\u25cf meter", px0+10, py0+10, c.s.color, 11, fyne.TextAlignLeading)
		for i, ov := range c.overlays {
			text("\u25cf "+ov.name, px0+90+float64(i)*120, py0+10, ov.col, 11, fyne.TextAlignLeading)
		}
	}
	if len(c.data) == 0 {
		msg := "no samples in this range"
		if c.s2 != nil {
			msg = "no D+ and D\u2212 data in this range"
		}
		text(msg, (px0+px1)/2, (py0+py1)/2, colMuted, 13, fyne.TextAlignCenter)
	}
	if c.s2 != nil {
		text("\u25cf "+c.s.name, px1-120, py0+10, c.s.color, 11, fyne.TextAlignLeading)
		text("\u25cf "+c.s2.name, px1-60, py0+10, c.s2.color, 11, fyne.TextAlignLeading)
	}

	// Event markers. Each label goes in the first lane whose last label has ended, so labels of events
	// that are close in time don't overlap. When no lane is free, the label doesn't show, and only the
	// line does.
	if c.showEv {
		const lanes = 4
		var laneEnd [lanes]float64
		for _, e := range c.events {
			x := xOf(e.T)
			if x < px0 || x > px1 {
				continue
			}
			col := color.Color(colMuted)
			label := fmt.Sprintf("%s %.0f\u2192%.0f", e.Kind, e.FromMA, e.ToMA)
			switch {
			case e.Kind == "mark":
				col, label = colAccent, "mark: "+e.Note
			case strings.HasPrefix(e.Kind, "usb_"):
				col, label = colWarn, "USB "+strings.TrimPrefix(e.Kind, "usb_")
			}
			line(x, py0, x, py1, col, 1)
			w := float64(len([]rune(label)))*6.8 + 8
			tx := math.Min(x+4, px1-w)
			for l := 0; l < lanes; l++ {
				if tx >= laneEnd[l] {
					text(label, tx, py0+8+float64(l)*13, col, 11, fyne.TextAlignLeading)
					laneEnd[l] = tx + w
					break
				}
			}
		}
	}

	// Hover crosshair and read-out.
	if c.hv.on && c.hv.t >= c.from && c.hv.t <= c.to {
		x := xOf(c.hv.t)
		line(x, py0, x, py1, colText, 1)
		if i := nearest(c.data, c.hv.t); i >= 0 {
			b := c.data[i]
			y := yOf(c.s.avg(b))
			dot := canvas.NewCircle(c.s.color)
			dot.Move(fyne.NewPos(float32(x-4), float32(y-4)))
			dot.Resize(fyne.NewSize(8, 8))
			add(dot)
			s := fmt.Sprintf("%s  %.*f %s  (%.*f..%.*f)", time.Unix(int64(c.hv.t), 0).Format("15:04:05.0"),
				c.s.decimals, c.s.avg(b), c.s.unit, c.s.decimals, c.s.lo(b), c.s.decimals, c.s.hi(b))
			if c.s2 != nil {
				if j := nearest(c.data2, c.hv.t); j >= 0 {
					s = fmt.Sprintf("%s  %s %.*f V  %s %.*f V", time.Unix(int64(c.hv.t), 0).Format("15:04:05.0"),
						c.s.name, c.s.decimals, c.s.avg(b), c.s2.name, c.s2.decimals, c.s2.avg(c.data2[j]))
				}
			}
			for _, ov := range c.overlays {
				if j := nearest(ov.data, c.hv.t); j >= 0 && math.Abs(ov.data[j].T-c.hv.t) < math.Max(c.bucket*3, 3*medianGap(ov.data)) {
					s += fmt.Sprintf("  %s %.*f", ov.name, c.s.decimals, c.s.avg(ov.data[j]))
				}
			}
			tw := float64(len(s))*6.8 + 16
			tx := x + 12
			if tx+tw > px1 {
				tx = x - 12 - tw
			}
			tip := canvas.NewRectangle(colRaised)
			tip.StrokeColor, tip.StrokeWidth, tip.CornerRadius = colBorder, 1, 6
			tip.Move(fyne.NewPos(float32(tx), float32(py0+4)))
			tip.Resize(fyne.NewSize(float32(tw), 22))
			add(tip)
			text(s, tx+8, py0+15, colText, 11, fyne.TextAlignLeading)
		}
	}
}

// nearest finds the bucket whose time is closest to t.
func nearest(d []GBucket, t float64) int {
	if len(d) == 0 {
		return -1
	}
	i := sort.Search(len(d), func(i int) bool { return d[i].T >= t })
	switch {
	case i == 0:
		return 0
	case i == len(d):
		return len(d) - 1
	case t-d[i-1].T < d[i].T-t:
		return i - 1
	}
	return i
}
