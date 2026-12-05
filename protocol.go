package main

import "encoding/binary"

// Meter USB IDs and packet layout (FNIRSI FNB58, HID, report ID 0).
//
//	init:       0xaa 0x81 ... crc 0x8e, then 0xaa 0x82 ... crc 0x96
//	keep-alive: 0xaa 0x83 ... crc 0x9e, about once per second
//	data:       0xaa 0x04, then four 15-byte samples, 100 samples per second
//
// Sample (little endian):
//
//	0..3   voltage, uint32, 1e-5 V
//	4..7   current, uint32, 1e-5 A
//	8..9   D+ voltage, uint16, 1e-3 V
//	10..11 D- voltage, uint16, 1e-3 V
//	12     unused
//	13..14 temperature, uint16, 0.1 degree C
const (
	vendorID  = 0x2e3c
	productID = 0x5558

	sampleLen     = 15
	samplesPerPkt = 4
	sampleOffset  = 2
	sampleSpacing = 10000 // microseconds between samples in one packet
)

// Sample is one decoded meter reading.
type Sample struct {
	V     float64 // volts
	MA    float64 // milliamps
	DP    float64 // D+ volts
	DN    float64 // D- volts
	TempC float64 // degrees Celsius
}

// pkt builds a 65-byte output report (byte 0 is the report ID).
func pkt(cmd, crc byte) []byte {
	b := make([]byte, 65)
	b[1], b[2], b[64] = 0xaa, cmd, crc
	return b
}

// decodePacket decodes a 64-byte input report. It returns false when the
// report is not a data packet.
func decodePacket(buf []byte) ([samplesPerPkt]Sample, bool) {
	var out [samplesPerPkt]Sample
	if len(buf) < 64 || buf[0] != 0xaa || buf[1] != 0x04 {
		return out, false
	}
	for i := range out {
		o := sampleOffset + sampleLen*i
		out[i] = Sample{
			V:     float64(binary.LittleEndian.Uint32(buf[o:])) / 1e5,
			MA:    float64(binary.LittleEndian.Uint32(buf[o+4:])) / 1e5 * 1000,
			DP:    float64(binary.LittleEndian.Uint16(buf[o+8:])) / 1e3,
			DN:    float64(binary.LittleEndian.Uint16(buf[o+10:])) / 1e3,
			TempC: float64(binary.LittleEndian.Uint16(buf[o+13:])) / 10,
		}
	}
	return out, true
}

// crc8 is the checksum in byte 63 of each 64-byte frame: polynomial 0x39,
// initial value 0x42, no reflection, no final xor, over frame bytes 1..62.
// It reproduces the known init and keep-alive checksums 0x8e, 0x96 and 0x9e.
func crc8(b []byte) byte {
	c := byte(0x42)
	for _, x := range b {
		c ^= x
		for i := 0; i < 8; i++ {
			if c&0x80 != 0 {
				c = c<<1 ^ 0x39
			} else {
				c <<= 1
			}
		}
	}
	return c
}
