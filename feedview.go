package main

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
)

// feedStaleAfter is the age at which a number or a gauge shows that its feed went quiet.
const feedStaleAfter = 30 * time.Second

// gauge shows the stages of a feed as a row of segments. The segments up to the current stage are lit, and the
// label of the current stage is large over them.
type gauge struct {
	obj    fyne.CanvasObject
	title  *canvas.Text
	now    *canvas.Text
	segs   []*canvas.Rectangle
	labels []*canvas.Text
	stages []stage
	body   *fyne.Container
}

func newGauge(name string, st []stage) *gauge {
	g := &gauge{stages: st}
	g.title = canvas.NewText(strings.ToUpper(name), colMuted)
	g.title.TextSize = 12
	g.now = canvas.NewText("—", colText)
	g.now.TextSize = 22
	g.now.TextStyle = fyne.TextStyle{Monospace: true, Bold: true}
	for _, s := range st {
		r := canvas.NewRectangle(colBorder)
		r.CornerRadius = 3
		g.segs = append(g.segs, r)
		l := canvas.NewText(s.Label, colMuted)
		l.TextSize = 11
		g.labels = append(g.labels, l)
	}
	bg := canvas.NewRectangle(colSurface)
	bg.CornerRadius = 12
	bg.StrokeColor, bg.StrokeWidth = colBorder, 1
	g.body = container.New(&gaugeLayout{g: g})
	g.body.Add(g.title)
	g.body.Add(g.now)
	for _, r := range g.segs {
		g.body.Add(r)
	}
	for _, l := range g.labels {
		g.body.Add(l)
	}
	g.obj = container.NewStack(bg, container.NewPadded(container.NewPadded(g.body)))
	return g
}

// set lights the stages for the value v. A feed with no value, or a quiet one, shows dim.
func (g *gauge) set(v float64, have bool, age time.Duration) {
	cur := -1
	if have {
		cur = currentStage(g.stages, v)
	}
	quiet := !have || age > feedStaleAfter
	lit := colAccent
	if quiet {
		lit = colMuted
	}
	for i, r := range g.segs {
		r.FillColor = colBorder
		if i <= cur {
			r.FillColor = lit
		}
		r.Refresh()
		g.labels[i].Color = colMuted
		if i == cur {
			g.labels[i].Color = colText
		}
		g.labels[i].Refresh()
	}
	switch {
	case !have:
		g.now.Text, g.now.Color = "—", colMuted
	case cur < 0:
		g.now.Text, g.now.Color = formatFeedNumber(v), colMuted
	default:
		g.now.Text, g.now.Color = g.stages[cur].Label, lit
	}
	if quiet && have {
		g.title.Text = strings.ToUpper(strings.SplitN(g.title.Text, "  ·", 2)[0]) + "  · " + ageText(age)
	} else {
		g.title.Text = strings.ToUpper(strings.SplitN(g.title.Text, "  ·", 2)[0])
	}
	g.title.Refresh()
	g.now.Refresh()
}

// gaugeLayout puts the title and the stage name on top, then the segments in a row, then their labels.
type gaugeLayout struct{ g *gauge }

func (l *gaugeLayout) MinSize(_ []fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(float32(max(len(l.g.stages), 1))*58, 84)
}

func (l *gaugeLayout) Layout(_ []fyne.CanvasObject, size fyne.Size) {
	g := l.g
	n := float32(max(len(g.segs), 1))
	g.title.Move(fyne.NewPos(0, 0))
	g.title.Resize(fyne.NewSize(size.Width, g.title.MinSize().Height))
	g.now.Move(fyne.NewPos(0, 20))
	g.now.Resize(fyne.NewSize(size.Width, g.now.MinSize().Height))
	const gap, barH = 4, 10
	w := (size.Width - gap*(n-1)) / n
	y := float32(58)
	for i, r := range g.segs {
		x := float32(i) * (w + gap)
		r.Move(fyne.NewPos(x, y))
		r.Resize(fyne.NewSize(w, barH))
		g.labels[i].Move(fyne.NewPos(x, y+barH+3))
		g.labels[i].Resize(fyne.NewSize(w, g.labels[i].MinSize().Height))
	}
}

// ageText says how long ago something happened, in a few characters.
func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h ago", int(d.Hours()))
}

// weightedRow lays its children in one row. Each child gets a share of the width that matches its weight.
type weightedRow struct{ weights []float32 }

func (w *weightedRow) MinSize(objs []fyne.CanvasObject) fyne.Size {
	var width, height float32
	for _, o := range objs {
		m := o.MinSize()
		width += m.Width + 8
		height = max(height, m.Height)
	}
	return fyne.NewSize(width, height)
}

func (w *weightedRow) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	var total float32
	for i := range objs {
		total += w.weights[i]
	}
	avail := size.Width - 8*float32(len(objs)-1)
	var x float32
	for i, o := range objs {
		cw := avail * w.weights[i] / total
		o.Move(fyne.NewPos(x, 0))
		o.Resize(fyne.NewSize(cw, size.Height))
		x += cw + 8
	}
}

// feedItem is one number or gauge of the feed row.
type feedItem struct {
	meta  FeedMeta
	card  *card
	gauge *gauge
}

// feedRow holds the numbers and the gauges of the injected feeds, in a row under the cards of the meter.
type feedRow struct {
	box   *fyne.Container
	key   string // the feeds it shows now, to tell when the row needs a new build
	items []*feedItem
}

func newFeedRow() *feedRow { return &feedRow{box: container.NewStack()} }

// shown picks the feeds of the number and gauge kinds, in name order.
func shownFeeds(meta map[string]FeedMeta) []FeedMeta {
	var out []FeedMeta
	for _, m := range meta {
		if m.Kind == kindNumber || m.Kind == kindGauge {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Feed < out[j].Feed })
	return out
}

func feedKey(list []FeedMeta) string {
	var b strings.Builder
	for _, m := range list {
		fmt.Fprintf(&b, "%s|%s|%s|%s;", m.Feed, m.Kind, m.Unit, formatStages(m.Stages))
	}
	return b.String()
}

// rebuild makes the cards and the gauges again when the set of feeds, or how they show, has changed.
func (r *feedRow) rebuild(list []FeedMeta) {
	key := feedKey(list)
	if key == r.key {
		return
	}
	r.key = key
	r.items = nil
	r.box.Objects = nil
	var objs []fyne.CanvasObject
	var weights []float32
	for _, m := range list {
		it := &feedItem{meta: m}
		if m.Kind == kindGauge {
			it.gauge = newGauge(m.Feed, m.Stages)
			objs = append(objs, it.gauge.obj)
			weights = append(weights, float32(max(2, (len(m.Stages)+1)/2)))
		} else {
			it.card = newCard(strings.ToUpper(m.Feed), m.Unit, true)
			objs = append(objs, it.card.obj)
			weights = append(weights, 1)
		}
		r.items = append(r.items, it)
	}
	if len(objs) > 0 {
		r.box.Add(container.New(&weightedRow{weights: weights}, objs...))
	}
	r.box.Refresh()
}

// show writes the newest values into the row. A quiet feed shows its age, and its colour fades.
func (r *feedRow) show(values map[string]feedValue, now time.Time) {
	for _, it := range r.items {
		v := values[it.meta.Feed]
		age := now.Sub(v.T)
		if it.gauge != nil {
			it.gauge.set(v.V, v.Have, age)
			continue
		}
		if !v.Have {
			it.card.dim()
			it.card.sub.Text = it.meta.Unit
			it.card.sub.Refresh()
			continue
		}
		sub := it.meta.Unit
		if age > feedStaleAfter {
			if sub != "" {
				sub += " · "
			}
			sub += ageText(age)
		}
		it.card.set(formatFeedNumber(v.V), sub)
		if age > feedStaleAfter {
			it.card.value.Color = color.Color(colMuted)
			it.card.value.Refresh()
		}
	}
}
