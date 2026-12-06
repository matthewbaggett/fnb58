package main

import "encoding/binary"

// BLE transport of the FNB58, as documented by public loggers. Not yet checked on a real meter.
//
//	notify:  service ffe0, characteristic ffe4. Enable notifications on it.
//	write:   service ffe5, characteristic ffe9.
//	start:   write aa 81 00 f4, wait 2 s, then write aa 82 00 a7. Without them no data flows.
//
// A notification holds one or more frames: aa, type, length, data (length bytes), checksum.
// The decoder doesn't check the checksum, because no source documents it. All numbers are little endian.
//
//	type 07, 4 bytes:  VBUS uint16 / 1000 V, IBUS uint16 / 1000 A
//	type 06, 6 bytes:  D+ uint16 / 1000 V, D- uint16 / 1000 V, 2 unknown bytes
//	type 05, 7 bytes:  temperature at bytes 5 and 6, uint16 / 10 degree C
//	type 03 (14 bytes), 04 (12 bytes), 08 (17 bytes): device information, charge, configuration. Not decoded.
const (
	bleNotifyService = "0000ffe0-0000-1000-8000-00805f9b34fb"
	bleNotifyChar    = "0000ffe4-0000-1000-8000-00805f9b34fb"
	bleWriteService  = "0000ffe5-0000-1000-8000-00805f9b34fb"
	bleWriteChar     = "0000ffe9-0000-1000-8000-00805f9b34fb"
)

var (
	bleStart1 = []byte{0xaa, 0x81, 0x00, 0xf4}
	bleStart2 = []byte{0xaa, 0x82, 0x00, 0xa7}
)

// blePayloadLen gives the data length of each known frame type.
var blePayloadLen = map[byte]int{0x03: 14, 0x04: 12, 0x05: 7, 0x06: 6, 0x07: 4, 0x08: 17}

// bleDecoder turns notification chunks into samples. A frame can span two chunks, so it keeps the tail.
// It emits one reading for each type 07 frame, with the newest D+, D-, and temperature values.
type bleDecoder struct {
	buf []byte
	cur Sample
}

func (d *bleDecoder) feed(chunk []byte) []Sample {
	d.buf = append(d.buf, chunk...)
	var out []Sample
	for {
		// Find the start of a frame.
		i := 0
		for i < len(d.buf) && d.buf[i] != 0xaa {
			i++
		}
		d.buf = d.buf[i:]
		if len(d.buf) < 3 {
			return out
		}
		typ, n := d.buf[1], int(d.buf[2])
		want, known := blePayloadLen[typ]
		if !known || n != want {
			d.buf = d.buf[1:] // not a frame: skip this 0xaa and look for the next
			continue
		}
		total := n + 4
		if len(d.buf) < total {
			return out // wait for the rest
		}
		data := d.buf[3 : 3+n]
		switch typ {
		case 0x07:
			d.cur.V = float64(binary.LittleEndian.Uint16(data[0:])) / 1000
			d.cur.MA = float64(binary.LittleEndian.Uint16(data[2:]))
			out = append(out, d.cur)
		case 0x06:
			d.cur.DP = float64(binary.LittleEndian.Uint16(data[0:])) / 1000
			d.cur.DN = float64(binary.LittleEndian.Uint16(data[2:])) / 1000
		case 0x05:
			d.cur.TempC = float64(binary.LittleEndian.Uint16(data[5:])) / 10
		}
		d.buf = d.buf[total:]
	}
}
