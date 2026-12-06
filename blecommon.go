package main

import "strings"

// seenDevice is one device that a scan found.
type seenDevice struct {
	Name     string   `json:"name"`
	Address  string   `json:"address"` // a UUID on macOS, a MAC address elsewhere
	RSSI     int      `json:"rssi"`
	Seen     string   `json:"seen"` // time of the advertisement
	Services []string `json:"services,omitempty"`
	Match    bool     `json:"fnb58_like"`
}

// looksLikeFNB58 reports whether a name or service list looks like a FNIRSI meter.
func looksLikeFNB58(name string, hasFFE0 bool) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "fnb") || strings.Contains(n, "fnirsi") || hasFFE0
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func countMatches(d []seenDevice) (n int) {
	for _, x := range d {
		if x.Match {
			n++
		}
	}
	return
}
