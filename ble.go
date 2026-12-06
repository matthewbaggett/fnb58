//go:build !darwin || ble

// Bluetooth transport. On macOS the library starts CoreBluetooth when the program starts, and macOS ends a
// process that has no Bluetooth permission text. So macOS builds leave it out unless built with -tags ble.

package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

// haveBLE tells whether this build has Bluetooth.
const haveBLE = true

// scanBLE does a passive scan: it listens for advertisements and connects to nothing.
func scanBLE(d time.Duration) ([]seenDevice, error) {
	ad := bluetooth.DefaultAdapter
	if err := ad.Enable(); err != nil {
		return nil, err
	}
	ffe0, _ := bluetooth.ParseUUID(bleNotifyService)
	seen := map[string]*seenDevice{}
	timer := time.AfterFunc(d, func() { _ = ad.StopScan() })
	defer timer.Stop()
	err := ad.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		key := r.Address.String()
		dev := seen[key]
		if dev == nil {
			dev = &seenDevice{Address: key}
			seen[key] = dev
		}
		if n := r.LocalName(); n != "" {
			dev.Name = n
		}
		dev.RSSI, dev.Seen = int(r.RSSI), time.Now().Format("15:04:05")
		for _, u := range r.ServiceUUIDs() {
			if s := u.String(); !contains(dev.Services, s) {
				dev.Services = append(dev.Services, s)
			}
		}
		dev.Match = looksLikeFNB58(dev.Name, r.HasServiceUUID(ffe0))
	})
	if err != nil {
		return nil, err
	}
	out := make([]seenDevice, 0, len(seen))
	for _, v := range seen {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RSSI > out[j].RSSI })
	return out, nil
}

// fnb58 scan [-timeout 10s] [-all] [-json]
// Lists Bluetooth devices that advertise near this computer. It only listens.
func scan(args []string) {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	timeout := fs.Duration("timeout", 10*time.Second, "how long to listen")
	all := fs.Bool("all", false, "list every device, not only FNB58 and FNIRSI looking ones")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args) // the flag set exits on an error
	devs, err := scanBLE(*timeout)
	must(err)
	var list []seenDevice
	for _, d := range devs {
		if *all || d.Match {
			list = append(list, d)
		}
	}
	if *asJSON {
		must(json.NewEncoder(os.Stdout).Encode(list))
		return
	}
	fmt.Fprintf(os.Stderr, "heard %d devices in %s, %d match\n", len(devs), *timeout, countMatches(devs))
	for _, d := range list {
		name := d.Name
		if name == "" {
			name = "(no name)"
		}
		fmt.Printf("%-24s %-38s %4d dBm  seen %s  match=%v\n", name, d.Address, d.RSSI, d.Seen, d.Match)
	}
}

// findBLE scans until it hears a device that matches, and returns it. addr beats name. A name matches as
// a part of the advertised name, ignoring case.
func findBLE(name, addr string, timeout time.Duration) (seenDevice, bluetooth.Address, error) {
	ad := bluetooth.DefaultAdapter
	if err := ad.Enable(); err != nil {
		return seenDevice{}, bluetooth.Address{}, err
	}
	var found seenDevice
	var foundAddr bluetooth.Address
	ok := false
	timer := time.AfterFunc(timeout, func() { _ = ad.StopScan() })
	defer timer.Stop()
	err := ad.Scan(func(a *bluetooth.Adapter, r bluetooth.ScanResult) {
		var match bool
		if addr != "" {
			match = strings.EqualFold(r.Address.String(), addr)
		} else {
			match = name != "" && strings.Contains(strings.ToLower(r.LocalName()), strings.ToLower(name))
		}
		if match {
			found = seenDevice{Name: r.LocalName(), Address: r.Address.String(), RSSI: int(r.RSSI)}
			foundAddr = r.Address
			ok = true
			_ = a.StopScan()
		}
	})
	if err != nil {
		return seenDevice{}, bluetooth.Address{}, err
	}
	if !ok {
		return seenDevice{}, bluetooth.Address{}, fmt.Errorf("no Bluetooth device matched in %s", timeout)
	}
	return found, foundAddr, nil
}

// recordBLE records from a meter over Bluetooth until the stream stops. It subscribes to the notify
// characteristic, then sends the two start commands that the meter needs before it streams.
func recordBLE(db *sql.DB, name, addr string) error {
	dev, devAddr, err := findBLE(name, addr, 15*time.Second)
	if err != nil {
		return err
	}
	d, err := bluetooth.DefaultAdapter.Connect(devAddr, bluetooth.ConnectionParams{})
	if err != nil {
		return err
	}
	defer func() { _ = d.Disconnect() }()
	notify, err := bleChar(d, bleNotifyService, bleNotifyChar)
	if err != nil {
		return err
	}
	write, err := bleChar(d, bleWriteService, bleWriteChar)
	if err != nil {
		return err
	}
	rec := newRecorder(db)
	dec := &bleDecoder{}
	var mu sync.Mutex
	lastData := time.Now()
	if err := notify.EnableNotifications(func(buf []byte) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range dec.feed(buf) {
			now := time.Now().UnixMicro()
			lastData = time.Now()
			rec.feed(now, s.MA)
			rec.add(now, s)
		}
	}); err != nil {
		return err
	}
	if _, err := write.WriteWithoutResponse(bleStart1); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	if _, err := write.WriteWithoutResponse(bleStart2); err != nil {
		return err
	}
	fmt.Println(time.Now().Format("15:04:05"), "recording over Bluetooth from", dev.Name)
	recordSource(db, "ble", dev.Name)
	setDaemonState("recording")
	for {
		time.Sleep(200 * time.Millisecond)
		rec.flushIfDue()
		mu.Lock()
		silent := time.Since(lastData)
		mu.Unlock()
		if silent > 3*time.Second {
			setDaemonState("connected, no data")
		} else {
			setDaemonState("recording")
		}
		if silent > 10*time.Second {
			rec.flush()
			return fmt.Errorf("no data for 10 s")
		}
	}
}

// bleChar finds one characteristic of a connected device.
func bleChar(d bluetooth.Device, service, char string) (bluetooth.DeviceCharacteristic, error) {
	su, err := bluetooth.ParseUUID(service)
	if err != nil {
		return bluetooth.DeviceCharacteristic{}, err
	}
	cu, err := bluetooth.ParseUUID(char)
	if err != nil {
		return bluetooth.DeviceCharacteristic{}, err
	}
	svcs, err := d.DiscoverServices([]bluetooth.UUID{su})
	if err != nil || len(svcs) == 0 {
		return bluetooth.DeviceCharacteristic{}, fmt.Errorf("service %s not found", service)
	}
	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{cu})
	if err != nil || len(chars) == 0 {
		return bluetooth.DeviceCharacteristic{}, fmt.Errorf("characteristic %s not found", char)
	}
	return chars[0], nil
}
