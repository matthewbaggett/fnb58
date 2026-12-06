//go:build darwin && !ble

package main

import (
	"database/sql"
	"errors"
)

// On macOS the Bluetooth library starts CoreBluetooth when the program starts. macOS then ends a process
// that has no Bluetooth permission text, such as one that a script starts. So the default macOS build leaves
// Bluetooth out. Build with -tags ble, and run the result from an app bundle (scripts/macos-ble-app.sh).
// haveBLE tells whether this build has Bluetooth.
const haveBLE = false

var errNoBLE = errors.New("this build has no Bluetooth. Build with: go build -tags ble (see README)")

func scan([]string) { must(errNoBLE) }

func recordBLE(*sql.DB, string, string) error { return errNoBLE }
