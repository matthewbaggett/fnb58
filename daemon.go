package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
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

// add queues one reading. The time t is in microseconds.
func (r *recorder) add(t int64, s Sample) {
	r.mu.Lock()
	r.batch = append(r.batch, row{t, s})
	r.mu.Unlock()
}

// feed gives the detector one current reading and stores the event it may latch.
func (r *recorder) feed(t int64, ma float64) {
	if ev, ok := r.det.feed(t, ma); ok {
		_, err := r.db.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", ev.TUS, ev.Kind, ev.FromMA, ev.ToMA, "")
		dbWarn("store an event", err)
		fmt.Printf("%s event %s %.0f -> %.0f mA\n", time.Now().Format("15:04:05"), ev.Kind, ev.FromMA, ev.ToMA)
	}
}

// flushEvery is how often the recorder writes a batch. A short interval lets a window show data as it arrives.
// A small transaction costs little, because the database runs in WAL mode with synchronous off.
const flushEvery = 250 * time.Millisecond

// flushIfDue writes the batch every flushEvery.
func (r *recorder) flushIfDue() {
	if time.Since(r.lastFlush) >= flushEvery {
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
	st, err := tx.Prepare("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)")
	if err != nil {
		dbWarn("prepare the samples insert", err)
		_ = tx.Rollback()
		return
	}
	ax, err := tx.Prepare("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)")
	if err != nil {
		dbWarn("prepare the aux insert", err)
		_ = st.Close()
		_ = tx.Rollback()
		return
	}
	for _, b := range batch {
		_, err := st.Exec(b.t, b.s.V, b.s.MA)
		dbWarn("store a sample", err)
		_, err = ax.Exec(b.t, b.s.DP, b.s.DN, b.s.TempC) // D+, D-, and temperature for every reading
		dbWarn("store the data lines", err)
	}
	_ = st.Close()
	_ = ax.Close()
	dbWarn("commit a batch", tx.Commit())
}

// lastDBWarn is when the last database error reached the log. A broken database would fill the log 100 times
// each second, so the log gets one line in 10 seconds.
var lastDBWarn atomic.Int64

// dbWarn logs a database error, at most once in 10 seconds. It does nothing for a nil error.
func dbWarn(what string, err error) {
	if err == nil {
		return
	}
	now := time.Now().UnixNano()
	last := lastDBWarn.Load()
	if now-last < int64(10*time.Second) || !lastDBWarn.CompareAndSwap(last, now) {
		return
	}
	fmt.Fprintln(os.Stderr, time.Now().Format("15:04:05"), "database: could not", what+":", err)
}

// daemonState is what the heartbeat reports.
var daemonState atomic.Value

func setDaemonState(s string) { daemonState.Store(s) }
func getDaemonState() string {
	if s, ok := daemonState.Load().(string); ok {
		return s
	}
	return "starting"
}

func shorten(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func daemon(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	transport := fs.String("transport", "usb", "how to reach the meter: usb or ble")
	bleName := fs.String("ble-name", "FNB58", "ble: part of the Bluetooth name to match, for example FNB58-053261")
	bleAddr := fs.String("ble-addr", "", "ble: exact device address (a UUID on macOS). Beats -ble-name")
	trayMode := fs.String("tray", "auto", "show a system tray icon: auto (on a desktop), on, or off")
	fs.Parse(args)
	if *transport != "usb" && *transport != "ble" {
		must(fmt.Errorf("unknown -transport %q (use usb or ble)", *transport))
	}
	show, err := wantTray(*trayMode, runtime.GOOS, os.Getenv)
	must(err)
	db, err := openDB(*dbp)
	must(err)
	_, err = db.Exec(auxSchema)
	must(err)
	_, err = db.Exec(sourceSchema)
	must(err)
	_, err = db.Exec(heartbeatSchema)
	must(err)
	if *transport == "usb" {
		must(hid.Init())
	}
	setDaemonState("starting")
	go func() { // a heartbeat every 2 s, even while the meter is missing
		for {
			beat(db, *transport, getDaemonState())
			time.Sleep(2 * time.Second)
		}
	}()
	loop := func() {
		for {
			setDaemonState("searching")
			var err error
			if *transport == "ble" {
				err = recordBLE(db, *bleName, *bleAddr)
			} else {
				err = record(db)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, time.Now().Format("15:04:05"), "meter:", err, "(retrying)")
				setDaemonState("error: " + shorten(err.Error(), 80))
			}
			time.Sleep(2 * time.Second)
		}
	}
	if show { // the windowing library needs the main thread, so the tray runs here and the loop runs behind it
		runWithTray(db, *dbp, *transport, loop)
		return
	}
	loop()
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
	recordSource(db, "usb", "FNB58 USB 2e3c:5558")
	setDaemonState("recording")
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
