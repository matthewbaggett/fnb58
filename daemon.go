package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/sstallion/go-hid"
)

// recorder batches samples for the database and runs the event detector. Both transports use it.
type recorder struct {
	mu        sync.Mutex
	db        *sql.DB
	batch     []row
	det       *detector
	lastFlush time.Time
}

type row struct {
	t int64
	s Sample
}

func newRecorder(db *sql.DB) *recorder {
	return &recorder{db: db, det: &detector{}, lastFlush: time.Now()}
}

// add queues one sample taken at t (microseconds).
func (r *recorder) add(t int64, s Sample) {
	r.mu.Lock()
	r.batch = append(r.batch, row{t, s})
	r.mu.Unlock()
}

// feed gives the detector one current reading and stores the event it may latch.
func (r *recorder) feed(t int64, ma float64) {
	if ev, ok := r.det.feed(t, ma); ok {
		r.db.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", ev.TUS, ev.Kind, ev.FromMA, ev.ToMA, "")
		fmt.Printf("%s event %s %.0f -> %.0f mA\n", time.Now().Format("15:04:05"), ev.Kind, ev.FromMA, ev.ToMA)
	}
}

// flushIfDue writes the batch every 3 seconds.
func (r *recorder) flushIfDue() {
	if time.Since(r.lastFlush) > 3*time.Second {
		r.flush()
	}
}

func (r *recorder) flush() {
	r.mu.Lock()
	batch := r.batch
	r.batch = nil
	r.mu.Unlock()
	r.lastFlush = time.Now()
	if len(batch) == 0 {
		return
	}
	tx, err := r.db.Begin()
	if err != nil {
		return
	}
	st, _ := tx.Prepare("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)")
	ax, _ := tx.Prepare("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)")
	for _, b := range batch {
		st.Exec(b.t, b.s.V, b.s.MA)
		ax.Exec(b.t, b.s.DP, b.s.DN, b.s.TempC) // D+, D- and temperature at the full sample rate
	}
	st.Close()
	ax.Close()
	tx.Commit()
}

func daemon(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	transport := fs.String("transport", "usb", "how to reach the meter: usb or ble")
	bleName := fs.String("ble-name", "FNB58", "ble: part of the Bluetooth name to match, for example FNB58-053261")
	bleAddr := fs.String("ble-addr", "", "ble: exact device address (a UUID on macOS). Beats -ble-name")
	fs.Parse(args)
	if *transport != "usb" && *transport != "ble" {
		must(fmt.Errorf("unknown -transport %q (use usb or ble)", *transport))
	}
	db, err := openDB(*dbp)
	must(err)
	_, err = db.Exec(auxSchema)
	must(err)
	if *transport == "usb" {
		must(hid.Init())
	}
	for {
		if *transport == "ble" {
			err = recordBLE(db, *bleName, *bleAddr)
		} else {
			err = record(db)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, time.Now().Format("15:04:05"), "meter:", err, "(retrying)")
		}
		time.Sleep(2 * time.Second)
	}
}

func record(db *sql.DB) error {
	d, err := hid.OpenFirst(vendorID, productID)
	if err != nil {
		return err
	}
	defer d.Close()
	for _, p := range [][]byte{pkt(0x81, 0x8e), pkt(0x82, 0x96)} {
		if _, err := d.Write(p); err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Println(time.Now().Format("15:04:05"), "recording")
	keep := time.Now()
	buf := make([]byte, 64)
	rec := newRecorder(db)
	lastData := time.Now()
	for {
		if time.Since(keep) > time.Second {
			if _, err := d.Write(pkt(0x83, 0x9e)); err != nil {
				return err
			}
			keep = time.Now()
		}
		n, err := d.ReadWithTimeout(buf, 200*time.Millisecond)
		if err == nil && n >= 64 {
			if ss, ok := decodePacket(buf); ok {
				lastData = time.Now()
				now := time.Now().UnixMicro()
				rec.feed(now, ss[0].MA)
				for i, s := range ss {
					rec.add(now-int64(samplesPerPkt-1-i)*sampleSpacing, s)
				}
			}
		}
		rec.flushIfDue()
		if time.Since(lastData) > 10*time.Second {
			rec.flush()
			return fmt.Errorf("no data for 10 s")
		}
	}
}
