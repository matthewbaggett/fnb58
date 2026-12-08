package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"time"
)

// sourceSchema records which transport and device a recorder used. The window shows it. Only a daemon
// creates the table, and an older database has none, so readers must cope with a missing table.
const sourceSchema = `CREATE TABLE IF NOT EXISTS source (t_us INTEGER NOT NULL, transport TEXT NOT NULL, device TEXT);`

// recordSource notes that a recorder started on a transport, for example ("ble", "FNB58-053261").
func recordSource(db *sql.DB, transport, device string) {
	_, err := db.Exec("INSERT INTO source(t_us,transport,device) VALUES(?,?,?)", time.Now().UnixMicro(), transport, device)
	dbWarn("record the source", err)
}

// querySource returns the transport and device of the newest recorder start. Both are empty when the
// database has no such row.
func querySource(db *sql.DB) (transport, device string) {
	var d sql.NullString
	if err := db.QueryRow(`SELECT transport, device FROM source ORDER BY t_us DESC LIMIT 1`).Scan(&transport, &d); err != nil {
		return "", ""
	}
	return transport, d.String
}

// queryRate estimates the rate in readings each second from the newest 5 seconds of data. It
// returns 0 when there are too few samples.
func queryRate(db *sql.DB) float64 {
	var n int
	var lo, hi sql.NullInt64
	err := db.QueryRow(`SELECT COUNT(*), MIN(t_us), MAX(t_us) FROM samples
WHERE t_us > (SELECT MAX(t_us) FROM samples) - 5000000`).Scan(&n, &lo, &hi)
	if err != nil || n < 3 || !lo.Valid || hi.Int64 <= lo.Int64 {
		return 0
	}
	return float64(n-1) / (float64(hi.Int64-lo.Int64) / 1e6)
}

// inferTransport guesses the transport from the rate. USB gives 100 readings each second and
// Bluetooth gives about 10.
func inferTransport(hz float64) string {
	switch {
	case hz <= 0:
		return ""
	case hz < 40:
		return "ble"
	}
	return "usb"
}

func transportLabel(t string) string {
	switch t {
	case "ble":
		return "Bluetooth"
	case "usb":
		return "USB"
	}
	return ""
}

// chooseBucket picks the bucket for a graph. About 800 buckets fit the width. A bucket shorter than the
// time between two samples would leave empty buckets and make the line and the charge sum wrong, so the
// bucket is never shorter than that.
func chooseBucket(win time.Duration, hz float64) time.Duration {
	b := win / 800
	if hz > 0 {
		if iv := time.Duration(float64(time.Second) / hz); iv > b {
			b = iv
		}
	}
	return niceBucket(b)
}

// bucketSteps are the bucket sizes the chart can use. The measured rate moves a little on every refresh. A
// bucket that follows it exactly would cut the data on a new grid each time, and the line would change on
// every draw. A fixed set of sizes keeps the grid the same between draws.
var bucketSteps = []time.Duration{
	10 * time.Millisecond, 20 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond,
	100 * time.Millisecond, 200 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond,
	time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour,
}

// niceBucket gives the smallest step that's at least b, with 5% of room for a rate that reads a little fast.
func niceBucket(b time.Duration) time.Duration {
	for _, s := range bucketSteps {
		if float64(s) >= float64(b)*0.95 {
			return s
		}
	}
	return bucketSteps[len(bucketSteps)-1]
}

// daemonCmd is a command that starts a recorder.
type daemonCmd struct {
	Name     string
	Args     []string
	Detached bool // the process outlives this one, so it isn't a child to stop
}

// daemonCommand builds the command that starts a recorder for a transport. On macOS a build without
// Bluetooth starts the recorder through the app bundle, because only the bundle has the Bluetooth
// permission text. `open` starts the app as its own responsible app.
func daemonCommand(transport, goos string, haveBLE bool, exe, app, db, bleName, bleAddr string) (daemonCmd, error) {
	switch transport {
	case "usb":
		return daemonCmd{Name: exe, Args: []string{"daemon", "-db", db}}, nil
	case "ble":
		args := []string{"daemon", "-transport", "ble", "-ble-name", bleName, "-db", db}
		if bleAddr != "" {
			args = append(args, "-ble-addr", bleAddr)
		}
		if haveBLE {
			return daemonCmd{Name: exe, Args: args}, nil
		}
		if goos != "darwin" {
			return daemonCmd{}, fmt.Errorf("this build has no Bluetooth")
		}
		if app == "" {
			return daemonCmd{}, fmt.Errorf("no fnb58.app found. Run scripts/macos-ble-app.sh, or set FNB58_APP")
		}
		return daemonCmd{Name: "/usr/bin/open", Args: append([]string{"-n", "-a", app, "--args"}, args...), Detached: true}, nil
	}
	return daemonCmd{}, fmt.Errorf("unknown transport %q", transport)
}

// findApp looks for the macOS app bundle that has Bluetooth: the FNB58_APP setting, next to the program,
// in the application support folder, then in /Applications. exists tells whether a path exists.
func findApp(env, exe, home string, exists func(string) bool) string {
	for _, p := range []string{
		env,
		filepath.Join(filepath.Dir(exe), "fnb58.app"),
		filepath.Join(home, "Library", "Application Support", "fnb58", "fnb58.app"),
		"/Applications/fnb58.app",
	} {
		if p != "" && exists(p) {
			return p
		}
	}
	return ""
}

// heartbeat tells readers that a recorder process is alive, even while it has no data. Without it, a window
// can't tell "the recorder is searching for the meter" from "no recorder runs".
const heartbeatSchema = `CREATE TABLE IF NOT EXISTS heartbeat (id INTEGER PRIMARY KEY CHECK (id = 1), t_us INTEGER NOT NULL, transport TEXT NOT NULL, state TEXT NOT NULL);`

// beat records that the recorder is alive, with its state: starting, searching, recording, or an error text.
func beat(db *sql.DB, transport, state string) {
	_, err := db.Exec(`INSERT INTO heartbeat(id,t_us,transport,state) VALUES(1,?,?,?)
ON CONFLICT(id) DO UPDATE SET t_us=excluded.t_us, transport=excluded.transport, state=excluded.state`,
		time.Now().UnixMicro(), transport, state)
	dbWarn("write the heartbeat", err)
}

// queryHeartbeat returns the age and the state of the newest heartbeat. ok is false when there is none.
func queryHeartbeat(db *sql.DB) (age time.Duration, transport, state string, ok bool) {
	var t int64
	if err := db.QueryRow(`SELECT t_us, transport, state FROM heartbeat WHERE id = 1`).Scan(&t, &transport, &state); err != nil {
		return 0, "", "", false
	}
	return time.Since(time.UnixMicro(t)), transport, state, true
}

// recorderAlive tells whether a heartbeat is new enough to trust.
const heartbeatMaxAge = 8 * time.Second

// findGaps returns the spans, in unix seconds, where a series has no data: between two buckets that are
// farther apart than maxGap, and from the last bucket to the end of the range when that's longer than
// trailGap. The recorder writes in batches of a few seconds, so the trailing limit must be larger. A bucket
// covers bucket seconds from its start.
func findGaps(data []GBucket, bucket, maxGap, trailGap, to float64) [][2]float64 {
	var out [][2]float64
	for i := 1; i < len(data); i++ {
		if data[i].T-data[i-1].T > maxGap {
			out = append(out, [2]float64{data[i-1].T + bucket, data[i].T})
		}
	}
	if n := len(data); n > 0 && to-(data[n-1].T+bucket) > trailGap {
		out = append(out, [2]float64{data[n-1].T + bucket, to})
	}
	return out
}
