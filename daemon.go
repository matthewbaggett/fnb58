package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/sstallion/go-hid"
)

func daemon(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dbp := fs.String("db", defaultDB(), "SQLite file")
	fs.Parse(args)
	db, err := openDB(*dbp)
	must(err)
	_, err = db.Exec(auxSchema)
	must(err)
	must(hid.Init())
	for {
		if err := record(db); err != nil {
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
	type row struct {
		t int64
		s Sample
	}
	var batch []row
	flush := func() {
		if len(batch) == 0 {
			return
		}
		tx, err := db.Begin()
		if err != nil {
			return
		}
		st, _ := tx.Prepare("INSERT INTO samples(t_us,v,ma) VALUES(?,?,?)")
		ax, _ := tx.Prepare("INSERT INTO aux(t_us,dp,dn,temp_c) VALUES(?,?,?,?)")
		for i, r := range batch {
			st.Exec(r.t, r.s.V, r.s.MA)
			if i%samplesPerPkt == samplesPerPkt-1 { // one aux row per packet
				ax.Exec(r.t, r.s.DP, r.s.DN, r.s.TempC)
			}
		}
		st.Close()
		ax.Close()
		tx.Commit()
		batch = batch[:0]
	}
	lastFlush := time.Now()
	lastData := time.Now()
	det := &detector{}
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
				if ev, ok := det.feed(now, ss[0].MA); ok {
					db.Exec("INSERT INTO events(t_us,kind,from_ma,to_ma,note) VALUES(?,?,?,?,?)", ev.TUS, ev.Kind, ev.FromMA, ev.ToMA, "")
					fmt.Printf("%s event %s %.0f -> %.0f mA\n", time.Now().Format("15:04:05"), ev.Kind, ev.FromMA, ev.ToMA)
				}
				for i, s := range ss {
					batch = append(batch, row{now - int64(samplesPerPkt-1-i)*sampleSpacing, s})
				}
			}
		}
		if time.Since(lastFlush) > 3*time.Second {
			flush()
			lastFlush = time.Now()
		}
		if time.Since(lastData) > 10*time.Second {
			flush()
			return fmt.Errorf("no data for 10 s")
		}
	}
}
