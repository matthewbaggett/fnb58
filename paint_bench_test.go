package main

import (
	"math"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

func benchRenderer(n int) *chartRenderer {
	test.NewApp()
	c := newChart(seriesCurrent, &hover{update: func() {}}, 300, true)
	var d []GBucket
	for i := 0; i < n; i++ {
		v := 400 + 80*math.Sin(float64(i)/7)
		d = append(d, GBucket{T: 1e9 + float64(i)*0.075, AvgMA: v, MinMA: v - 20, MaxMA: v + 20, N: 1})
	}
	c.data, c.bucket, c.from, c.to = d, 0.075, 1e9, 1e9+float64(n)*0.075
	r := &chartRenderer{c: c, size: fyne.NewSize(1160, 330)}
	r.build()
	return r
}

func BenchmarkPaintChart(b *testing.B) {
	r := benchRenderer(800)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.paint(2320, 660)
	}
}

func BenchmarkBuildChart(b *testing.B) {
	r := benchRenderer(800)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.build()
	}
}
