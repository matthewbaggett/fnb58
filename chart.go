package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/image/vector"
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
	rend     *chartRenderer
	bucket   float64 // seconds
	from, to float64 // unix seconds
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
	c.rend = r
	r.Refresh()
	return r
}

// hoverRefresh redraws the objects only: the grid, the markers, and the crosshair. The plot image stays the same,
// so a mouse move doesn't paint it again.
func (c *chart) hoverRefresh() {
	if c.rend != nil {
		c.rend.build()
		canvas.Refresh(c)
	}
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
	c      *chart
	objs   []fyne.CanvasObject
	size   fyne.Size
	raster *canvas.Raster // the bands, the lines and the shaded gaps, drawn into one image
	buf    *image.RGBA    // reused between paints
	plot   plotData       // what the raster paints. build replaces it
}

// plotLayer is one series for the raster to paint.
type plotLayer struct {
	s      series
	data   []GBucket
	maxGap float64
	dots   bool // mark each reading with a dot, for a feed that has few readings
}

// plotData is the geometry and the series of one paint, in points. The raster reads it when it paints.
type plotData struct {
	px0, px1, py0, py1 float64
	lo, hi, from, span float64
	bucket, bw         float64
	gaps               [][2]float64
	layers             []plotLayer
}

func (p *plotData) x(t float64) float64 { return p.px0 + (t-p.from)/p.span*(p.px1-p.px0) }
func (p *plotData) y(v float64) float64 { return p.py1 - (v-p.lo)/(p.hi-p.lo)*(p.py1-p.py0) }

var shadeColor = color.NRGBA{0xe8, 0x9a, 0x4a, 0x26}

// paint draws the plot into the reused image. w and h are in pixels, so sc is the pixels in one point.
func (r *chartRenderer) paint(w, h int) image.Image {
	if w <= 0 || h <= 0 || r.size.Width <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if r.buf == nil || r.buf.Bounds().Dx() != w || r.buf.Bounds().Dy() != h {
		r.buf = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		clear(r.buf.Pix)
	}
	img := r.buf
	p := &r.plot
	sc := float64(w) / float64(r.size.Width)
	area := image.Rect(int(p.px0*sc), int(p.py0*sc), int(p.px1*sc), int(p.py1*sc)).Intersect(img.Bounds())
	fill := func(rc image.Rectangle, col color.Color) {
		if rc = rc.Intersect(area); !rc.Empty() {
			draw.Draw(img, rc, &image.Uniform{col}, image.Point{}, draw.Over)
		}
	}
	for _, g := range p.gaps {
		fill(image.Rect(int(p.x(g[0])*sc), area.Min.Y, int(p.x(g[1])*sc), area.Max.Y), shadeColor)
	}
	for _, l := range p.layers {
		band := color.NRGBA{}
		if cc, ok := l.s.color.(color.NRGBA); ok {
			band = cc
			band.A = 0x30
		}
		// The min and max band: one rectangle for each bucket.
		for _, b := range l.data {
			x0 := p.x(b.T)
			if x0+p.bw < p.px0 || x0 > p.px1 {
				continue
			}
			yh, yl := p.y(l.s.hi(b)), p.y(l.s.lo(b))
			xa, ya := int(x0*sc), int(yh*sc)
			fill(image.Rect(xa, ya, max(int((x0+p.bw)*sc), xa+1), max(int(yl*sc), ya+1)), band)
		}
		// The average line, in runs. A gap larger than maxGap ends a run.
		var run [][2]float64
		var prevT float64
		flush := func() {
			strokeRun(img, area, run, 1.8*sc, l.s.color)
			run = run[:0]
		}
		for _, b := range l.data {
			x := p.x(b.T) + p.bw/2
			if x < p.px0 || x > p.px1 {
				continue
			}
			if len(run) > 0 && b.T-prevT > l.maxGap {
				flush()
			}
			run = append(run, [2]float64{x * sc, p.y(l.s.avg(b)) * sc})
			prevT = b.T
			if l.dots { // a run of one reading draws no line, so each reading gets a dot
				r := 3.2 * sc
				cx, cy := x*sc, p.y(l.s.avg(b))*sc
				for dy := -r; dy <= r; dy++ {
					half := math.Sqrt(r*r - dy*dy)
					fill(image.Rect(int(cx-half), int(cy+dy), int(cx+half)+1, int(cy+dy)+1), l.s.color)
				}
			}
		}
		flush()
	}
	return img
}

// strokeRun draws a polyline of the given width in pixels, with anti-aliased edges. Each segment is a
// rectangle that's a half width longer at both ends, so the joins have no notch. All rectangles have the
// same winding, so where they overlap the coverage stays at full.
func strokeRun(img *image.RGBA, clip image.Rectangle, pts [][2]float64, width float64, col color.Color) {
	if len(pts) < 2 {
		return
	}
	half := width / 2
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		minX, maxX = math.Min(minX, p[0]), math.Max(maxX, p[0])
		minY, maxY = math.Min(minY, p[1]), math.Max(maxY, p[1])
	}
	box := image.Rect(int(minX-width-1), int(minY-width-1), int(maxX+width+2), int(maxY+width+2)).Intersect(clip)
	if box.Empty() {
		return
	}
	var ras vector.Rasterizer
	ras.Reset(box.Dx(), box.Dy())
	ox, oy := float32(box.Min.X), float32(box.Min.Y)
	for i := 1; i < len(pts); i++ {
		x0, y0, x1, y1 := pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1]
		dx, dy := x1-x0, y1-y0
		l := math.Hypot(dx, dy)
		if l < 1e-6 {
			continue
		}
		ux, uy := dx/l*half, dy/l*half
		nx, ny := -uy, ux
		x0, y0, x1, y1 = x0-ux, y0-uy, x1+ux, y1+uy
		ras.MoveTo(float32(x0+nx)-ox, float32(y0+ny)-oy)
		ras.LineTo(float32(x1+nx)-ox, float32(y1+ny)-oy)
		ras.LineTo(float32(x1-nx)-ox, float32(y1-ny)-oy)
		ras.LineTo(float32(x0-nx)-ox, float32(y0-ny)-oy)
		ras.ClosePath()
	}
	ras.Draw(img, box, &image.Uniform{col}, image.Point{})
}

func (r *chartRenderer) MinSize() fyne.Size           { return fyne.NewSize(240, r.c.height) }
func (r *chartRenderer) Objects() []fyne.CanvasObject { return r.objs }
func (r *chartRenderer) Destroy()                     {}
func (r *chartRenderer) Layout(s fyne.Size)           { r.size = s; r.build() }
func (r *chartRenderer) Refresh() {
	r.build()
	if r.raster != nil {
		r.raster.Refresh() // paint the new data. Layout doesn't ask for a repaint, or the two would loop
	}
	canvasRefresh(r.c)
}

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

	// The bands, the lines and the shaded gaps go into one image that the raster paints. A gap larger than
	// three buckets breaks a line. A slow source, such as Bluetooth at 10 readings each second, has buckets with
	// no reading between two others, so the limit has a floor of 0.5 s.
	bw := math.Max(c.bucket/span*(px1-px0), 1)
	meterGap := math.Max(c.bucket*3, 0.5)
	pd := plotData{px0: px0, px1: px1, py0: py0, py1: py1, lo: lo, hi: hi, from: c.from, span: span, bucket: c.bucket, bw: bw}
	// Shade each span with no data, so a missing meter isn't mistaken for zero.
	for _, gp := range findGaps(c.data, c.bucket, meterGap, math.Max(meterGap, 5), c.to) {
		x0, x1 := math.Max(xOf(gp[0]), px0), math.Min(xOf(gp[1]), px1)
		if x1-x0 < 2 {
			continue
		}
		pd.gaps = append(pd.gaps, gp)
		if c.showEv && x1-x0 > 80 {
			text("no data", (x0+x1)/2, py1-12, colWarn, 11, fyne.TextAlignCenter)
		}
	}
	pd.layers = append(pd.layers, plotLayer{c.s, c.data, meterGap, false})
	if c.s2 != nil {
		pd.layers = append(pd.layers, plotLayer{*c.s2, c.data2, meterGap, false})
	}
	for _, ov := range c.overlays {
		flat := series{avg: c.s.avg, lo: c.s.avg, hi: c.s.avg, color: ov.col}
		pd.layers = append(pd.layers, plotLayer{flat, ov.data, math.Max(meterGap, 3*medianGap(ov.data)), true})
	}
	r.plot = pd
	if r.raster == nil {
		r.raster = canvas.NewRaster(r.paint)
	}
	r.raster.Resize(r.size)
	r.raster.Move(fyne.NewPos(0, 0))
	// The raster goes right after the panel background. The grid and the labels then draw on top of it.
	r.objs = append(r.objs[:1], append([]fyne.CanvasObject{r.raster}, r.objs[1:]...)...)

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
