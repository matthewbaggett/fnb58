package main

import (
	"encoding/binary"
	"testing"
)

func u16(v uint16) []byte { b := make([]byte, 2); binary.LittleEndian.PutUint16(b, v); return b }

// bleFrame builds aa, type, length, data, and a checksum byte (not checked by the decoder).
func bleFrame(typ byte, data ...byte) []byte {
	return append(append([]byte{0xaa, typ, byte(len(data))}, data...), 0x00)
}

func vi(mv, ma uint16) []byte { return bleFrame(0x07, append(u16(mv), u16(ma)...)...) }

func TestBLEVoltageCurrent(t *testing.T) {
	d := &bleDecoder{}
	ss := d.feed(vi(5042, 437))
	if len(ss) != 1 || !near(ss[0].V, 5.042, 1e-9) || !near(ss[0].MA, 437, 1e-9) {
		t.Fatalf("got %+v", ss)
	}
}

func TestBLEKeepsDataLinesAndTemperature(t *testing.T) {
	d := &bleDecoder{}
	if ss := d.feed(bleFrame(0x06, append(append(u16(3300), u16(10)...), 0, 0)...)); len(ss) != 0 {
		t.Fatalf("a D+ frame gave samples: %+v", ss)
	}
	if ss := d.feed(bleFrame(0x05, 0, 0, 0, 0, 0, 0xea, 0x00)); len(ss) != 0 { // 234 = 23.4 degree C
		t.Fatalf("a status frame gave samples: %+v", ss)
	}
	ss := d.feed(vi(5000, 100))
	if len(ss) != 1 || !near(ss[0].DP, 3.3, 1e-9) || !near(ss[0].DN, 0.01, 1e-9) || !near(ss[0].TempC, 23.4, 1e-9) {
		t.Fatalf("got %+v", ss)
	}
}

func TestBLEManyFramesInOneChunk(t *testing.T) {
	d := &bleDecoder{}
	chunk := append(append(vi(5000, 100), bleFrame(0x03, make([]byte, 14)...)...), vi(5001, 101)...)
	ss := d.feed(chunk)
	if len(ss) != 2 || ss[1].MA != 101 {
		t.Fatalf("got %+v", ss)
	}
}

func TestBLEFrameSplitAcrossChunks(t *testing.T) {
	d := &bleDecoder{}
	f := vi(5000, 250)
	for i := 1; i < len(f); i++ { // every possible split point
		d = &bleDecoder{}
		a := d.feed(f[:i])
		b := d.feed(f[i:])
		if len(a) != 0 || len(b) != 1 || b[0].MA != 250 {
			t.Fatalf("split at %d: %+v %+v", i, a, b)
		}
	}
}

func TestBLEResyncsAfterGarbage(t *testing.T) {
	d := &bleDecoder{}
	junk := []byte{0x00, 0x13, 0xaa, 0xff, 0xaa, 0x07, 0x09} // stray bytes, a bad type, a wrong length
	ss := d.feed(append(junk, vi(4900, 321)...))
	if len(ss) != 1 || ss[0].MA != 321 {
		t.Fatalf("got %+v", ss)
	}
}

func TestBLEStartCommands(t *testing.T) {
	if len(bleStart1) != 4 || bleStart1[0] != 0xaa || bleStart1[1] != 0x81 || bleStart2[1] != 0x82 {
		t.Fatalf("start commands: % x % x", bleStart1, bleStart2)
	}
}

func TestLooksLikeFNB58(t *testing.T) {
	for name, want := range map[string]bool{"FNB58-053261": true, "fnirsi-c1": true, "FNB48S": true, "JBL Flip": false, "": false} {
		if got := looksLikeFNB58(name, false); got != want {
			t.Errorf("%q: got %v", name, got)
		}
	}
	if !looksLikeFNB58("", true) {
		t.Error("a device with service ffe0 should match")
	}
}
