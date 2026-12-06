// fnb58: record a FNIRSI FNB58 USB power meter (HID, VID 2e3c PID 5558) into SQLite and query it.
//
//	fnb58 daemon [-db power.db]            record forever (run once, keep running)
//	fnb58 query  [-db power.db] -last 5m   print the summary of a range
//	             [-from 19:40:00 -to 19:45:00] [-bucket 1s] [-json out.json] [-svg out.svg] [-csv out.csv]
//	fnb58 events [-db power.db] -last 10m  list latched power events
//	fnb58 mark   [-db power.db] text...    insert a marker event
//	fnb58 wait   [-db power.db] -kind ...  block until a matching event (exit 0), or time out (exit 1)
//	fnb58 gui    [-db power.db]            live window that reads the database
//	fnb58 scan   [-timeout 10s]            list nearby Bluetooth devices (listens only)
//	fnb58 inject -feed NAME [file]        stream extra voltage and current readings in (csv or json lines)
//	fnb58 feeds                           list the injected feeds
//	fnb58 -version
//
// See README.md for the protocol notes and the database schema.
package main

import (
	"fmt"
	"os"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fnb58:", err)
		os.Exit(1)
	}
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fnb58 daemon|query|gui|events|mark|wait|scan|inject|feeds|-version [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "-version", "--version", "version":
		fmt.Println("fnb58", version)
	case "daemon":
		daemon(os.Args[2:])
	case "query":
		query(os.Args[2:])
	case "gui":
		gui(os.Args[2:])
	case "events":
		events(os.Args[2:])
	case "mark":
		mark(os.Args[2:])
	case "wait":
		wait(os.Args[2:])
	case "scan":
		scan(os.Args[2:])
	case "inject":
		inject(os.Args[2:])
	case "feeds":
		feeds(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1])
		os.Exit(2)
	}
}
