<div align="center">

# fnb58

**See every milliamp.**

One small program for the FNIRSI FNB58 USB power meter.<br>
It records every sample, finds the moments the load changes, and draws a live dark dashboard.

<img src="docs/images/overview.png" alt="The fnb58 window with live readouts and graphs of current, voltage, D+ and D-, and bus activity" width="900">

</div>

## Why

The meter shows one number. `fnb58` keeps all of them. You can then ask what happened at 19:54, not only what is happening now.

- **Records everything.** The daemon writes 100 samples each second to a SQLite file.
- **Finds events for you.** Power on, power off, and load steps latch as events. A script can wait for one.
- **One binary.** Recorder, query tool, and window are the same file.
- **Live while it records.** The window reads the database, so it runs next to the daemon.
- **Shows the data lines too.** D+ and D- are graphed, with a bus activity strip and USB reset markers.

## Screens

| | |
|---|---|
| <img src="docs/images/burst.png" alt="A ten second window"> | <img src="docs/images/events.png" alt="A 25 minute window with event markers"> |
| **10 seconds.** Each pulse of the load, with the matching dip in voltage from the cable. | **Events on the graph.** The board turns off and on, a benchmark starts, and every change has a labelled line. |
| <img src="docs/images/hour.png" alt="A one hour window"> | <img src="docs/images/feeds.png" alt="A five minute window with an injected feed, a gauge, and a number"> |
| **1 hour.** The charge and energy cards add up the visible range. | **Extra feeds.** `fnb58 inject` adds a line, a number card, or a gauge with named stages. |
| <img src="docs/images/stopped.png" alt="The window when no data arrives"> | |
| **No data yet?** The cards show no signal, the gap is shaded, and one click starts the recorder. | |

The window shows:

| Area | Content |
|---|---|
| Top row | Voltage, current, power, and the charge (mAh) and energy (Wh) of the visible range |
| Second row | D+, D-, temperature, and the minimum, average, and maximum current |
| Graphs | Current, voltage, D+ and D- together, and bus activity |
| Controls | A window of 10 s, 1 min, 5 min, or 1 h. Pause. Start recording |

Move the pointer over a graph to read the exact value at that time. Event rows from the `events` table show as labelled vertical lines. Times use your local time zone.

The screenshots use made-up data from `scripts/gen-demo.go` and `fnb58 inject`, not a real board.

## Install

Download the archive for your system from the releases page. Each release has a `SHA256SUMS` file. Unpack the archive and copy `fnb58` to a folder on your `PATH`.

To build from source, install Go 1.26 or later and a C compiler. Then run:

```bash
go build -o fnb58 .
```

The build needs cgo. Fyne draws with OpenGL, and `go-hid` builds the bundled `hidapi`.

| System | Packages for a source build |
|---|---|
| Debian, Ubuntu | `gcc pkg-config libgl1-mesa-dev xorg-dev libudev-dev libwayland-dev libxkbcommon-dev wayland-protocols` |
| macOS | Xcode command line tools |
| Windows | MinGW-w64 `gcc` |

### macOS

Nothing to install. macOS reads the meter through `hidapi` and needs no driver. The first run of a downloaded binary can need approval in System Settings, under Privacy and Security.

### Linux

Copy the udev rule, so a normal user can open the device:

```bash
sudo cp contrib/99-fnb58.rules /etc/udev/rules.d/
sudo udevadm control --reload-rules && sudo udevadm trigger
```

Unplug the meter and plug it in again. The window needs OpenGL and a display.

### Windows

Run `fnb58.exe` from a terminal. Windows needs no driver for a HID device.

## Use

Start the recorder in one terminal and open the window in another:

```bash
fnb58 daemon -db power.db
fnb58 gui -db power.db
```

| Mode | What it does |
|---|---|
| `daemon` | Records every sample to the database. Runs until you stop it |
| `query` | Prints a summary of a time range. Can also write JSON, CSV, or an SVG chart |
| `events` | Lists the power events that the daemon latched |
| `mark` | Inserts a marker event with a note, to match actions to the data |
| `wait` | Blocks until a matching event arrives. Exits 0 on a match, 1 on a time out |
| `gui` | Opens the live window. It reads the database, so it runs while a daemon runs |
| `scan` | Lists nearby Bluetooth devices. It only listens. See [Bluetooth](#bluetooth) |
| `inject` | Streams extra voltage and current readings into the database. See [Extra feeds](#extra-feeds) |
| `feeds` | Lists the injected feeds |

Every mode that uses the database takes `-db <file>`. The default is `~/Documents/gemini-backup/fnb58/power.db`. Run `fnb58 -version` to see the version.

```bash
fnb58 query -last 5m -bucket 1s -json -
fnb58 query -from 19:40:00 -to 19:45:00 -csv out.csv -svg out.svg
fnb58 events -last 10m -kind step_up -json
fnb58 mark "pressed power button"
fnb58 wait -kind step_up -min-to 300 -timeout 120s
fnb58 gui -window 60
```

The GUI opens the database read-only. When no data arrives, it shows a **Start recording** button. The button starts `fnb58 daemon` as a child process. The child stops when you close the window.

### Events

The daemon averages the current in 200 ms buckets. It keeps the last stable level. It latches an event when the 600 ms average leaves that level by more than the larger of 30 mA and 25 %, for three buckets in a row.

| Kind | Meaning |
|---|---|
| `on` | The level rose from below 8 mA to 8 mA or more |
| `off` | The level fell below 8 mA |
| `step_up` | The level rose |
| `step_down` | The level fell |
| `mark` | A marker that `fnb58 mark` inserted |

`wait` without `-kind` matches any kind except `mark`.

## Bluetooth

The FNB58 also speaks Bluetooth Low Energy. `fnb58 scan` lists nearby devices, and `fnb58 daemon -transport ble` records from one. The data model, the database, and the other modes stay the same.

```bash
fnb58 scan -timeout 15s                         # listens only, connects to nothing
fnb58 daemon -transport ble -ble-name FNB58-053261
```

| Flag | Meaning |
|---|---|
| `-transport usb\|ble` | How to reach the meter. The default is `usb` |
| `-ble-name` | Part of the Bluetooth name. Default `FNB58`. Use the full name to pick one unit |
| `-ble-addr` | Exact device address, or the device ID on macOS. It beats `-ble-name` |

The meter advertises a name such as `FNB58-053261` and the service `ffe0`. To stream, the program enables notifications on characteristic `ffe4`. It then writes `aa 81 00 f4` and, 2 s later, `aa 82 00 a7` to characteristic `ffe9`. The USB mode sends the same start commands. The frames and their layout are in `blecodec.go`, and the decoder has tests. The streaming ran for 49 s on one meter, FNB58-053261. No other unit has run it. The program doesn't check the checksum of a Bluetooth frame, because no source documents it.

The Bluetooth stream carries voltage, current, D+, D-, and temperature. It runs at about 10 samples each second. The program stamps each reading with its arrival time.

### macOS

On macOS the Bluetooth library starts CoreBluetooth when the program starts. macOS ends a process that has no Bluetooth permission text. So the default macOS build **leaves Bluetooth out**, and `scan` and `-transport ble` say so. This keeps `daemon`, `wait`, and the other modes safe when a script or an app starts them.

To get Bluetooth on macOS, build the app bundle. It has the permission text, so macOS asks once:

```bash
scripts/macos-ble-app.sh dist/fnb58.app
open -W -n -a dist/fnb58.app --stdout "$PWD/scan.txt" --stderr "$PWD/scan.err" --args scan -timeout 15s
```

Linux uses BlueZ and Windows uses the system Bluetooth service. Both builds include Bluetooth.

### Bluetooth in the window

The window shows where the data comes from, for example `Bluetooth · FNB58-053261 · 10 Hz`. The daemon writes a row to the `source` table when it connects. For an older recorder, the window guesses from the rate of the readings.

When no data arrives, the window shows **Start recording** and a choice of `Bluetooth` or `USB`. The default is Bluetooth. Flags of `fnb58 gui`: `-transport ble|usb`, `-ble-name`, `-ble-addr`. In a macOS build without Bluetooth, Start recording starts the recorder through the app bundle (`fnb58.app` next to the program, in `~/Library/Application Support/fnb58`, in `/Applications`, or the path in `FNB58_APP`). That recorder keeps running after you close the window. The graphs use buckets that are never shorter than the time between two readings. So the 10 Hz Bluetooth stream draws as one clean line, and the charge and energy sums stay right.

## Extra feeds

Another program can stream its own voltage and current readings into the database. The window then draws them over the meter, so you can compare two sources or check the timing between them. A reading has a time, a feed name, and a voltage, a current, or both. Either value can be missing.

```bash
# one reading
fnb58 inject -feed rail-3v3 -v 3.29 -ma 41.5

# a stream: one reading on each line, from a pipe or a file
my-sensor | fnb58 inject -feed rail-3v3
fnb58 inject -feed rail-3v3 -format json -offset -150ms readings.jsonl

# list the feeds, and read one back
fnb58 feeds
fnb58 query -feed rail-3v3 -last 5m -bucket 1s -csv -
```

| Line format | Example |
|---|---|
| CSV, arrival time | `3.29,41.5` (volts, milliamps) |
| CSV, with time | `1796591410.25,3.29,41.5` |
| JSON | `{"t":1796591410.25,"v":3.29,"ma":41.5}`. `"a"` in amps works instead of `"ma"` |

- A line with no time gets the time it arrives. A time can be in seconds, milliseconds, microseconds, or nanoseconds. `-t-unit auto` picks from the size of the number.
- `-offset` adds its value to every time. Use it for a clock that runs early or late, for example `-offset -150ms`.
- The stream skips a blank line, a `#` comment, and a CSV header. It skips a bad line with a warning, and goes on.

### Numbers and gauges

A feed is a line on the charts by default. A feed can show as a number on a card, or as a gauge with named stages. Use `-kind` to say which. The window reads it from the database, so the program that injects the feed decides.

```bash
# a number on a card, for example the uptime in seconds
fnb58 inject -feed uptime -kind number -unit s
fnb58 inject -feed uptime -value 30

# a gauge: the stages and their names, from low to high
fnb58 inject -feed stage -stages 0=off,1=boot,2=link,3=run,4=ready
fnb58 inject -feed stage -value 3
```

- `-value` is the same as `-ma`. A number or a gauge shows the newest value of the feed.
- The gauge lights the segments up to the stage that has the highest value at or below the reading. The label of that stage is in large type over the bar.
- A feed that stays quiet for 30 seconds fades, and its card shows how long ago the last reading came.
- A call with `-kind`, `-unit`, or `-stages` and no reading saves how the feed shows, and stops. Add a file name or `-` to stream readings in the same call.
- `fnb58 feeds` lists the kind of each feed.
- The name `meter` is for the meter. A feed can't use it.
- The window draws up to three feeds in the range. It draws a feed in the current graph when it has current readings, and in the voltage graph when it has voltage readings.

A program that doesn't want to run `fnb58` can write to the table itself. The table is `ext(t_us INTEGER, feed TEXT, v REAL, ma REAL)`. Create it with `CREATE TABLE IF NOT EXISTS`, and insert with times in microseconds since the Unix epoch.

## Tray icon

On a desktop, `fnb58 daemon` puts an icon in the system tray. The colour of the badge shows the state of the recorder: teal when it gets data, amber while it waits for the meter, red after an error. The menu shows the transport, the device, and the rate. **Open window** starts `fnb58 gui` on the same database. **Quit** stops the daemon.

| Flag | Meaning |
|---|---|
| `-tray auto` | The default. Show the icon on macOS and Windows, and on Linux when a display exists |
| `-tray on` | Always show the icon |
| `-tray off` | Never show the icon. Use it for a plain background process |

A daemon on a server, or in a login over ssh, has no display, so `auto` shows no icon there. If launchd starts the daemon with `KeepAlive`, it starts again after Quit. Stop it with `launchctl bootout` instead.

## D+ and D-, and bus activity

The meter reports the voltage on the two USB data lines. It does not show packets. The meter samples 100 times each second, and USB signals are millions of times faster. The window can show the state of the bus, not its content:

| What you see | What it can mean |
|---|---|
| D+ near 3.3 V, D- near 0 V | A full-speed device is attached |
| Both lines near 0 V | No device, or a high-speed device that is idle |
| A **USB reset** marker | Both lines fell low after one was high. A reset lasts 10 ms or more, so a few samples show it. It usually marks the start of enumeration |
| The bus activity strip rises | The lines move from sample to sample, so the bus is busy. A flat strip means a steady bus |

The strip shows the mean change between neighbouring samples, in millivolts, for both lines. The window computes it when it draws. It writes nothing to the `events` table.

> **Not yet checked on a real meter.** The reset test uses fixed levels: both lines below 0.3 V after one was above 1.0 V. These levels are guesses. A high-speed device signals at about 400 mV, so it can be too small to see. Check the strip with a device that you know, and plug it in and out.

## Database

SQLite, WAL mode. Times are microseconds since the Unix epoch.

| Table | Columns |
|---|---|
| `samples` | `t_us INTEGER`, `v REAL` (volts), `ma REAL` (milliamps) |
| `events` | `t_us INTEGER`, `kind TEXT`, `from_ma REAL`, `to_ma REAL`, `note TEXT` |
| `aux` | `t_us INTEGER`, `dp REAL` (volts), `dn REAL` (volts), `temp_c REAL`. One row for each sample |
| `ext` | `t_us INTEGER`, `feed TEXT`, `v REAL` (volts), `ma REAL` (milliamps). Injected readings. Either value can be `NULL` |
| `source` | `t_us INTEGER`, `transport TEXT` (`usb` or `ble`), `device TEXT`. One row each time a recorder connects |

`samples` and `events` are the same as in earlier versions. Only the daemon creates `aux` and `source`. `inject` creates `ext`. Old databases work without it, and the window then shows `not recorded`.

## Protocol notes

The meter is a USB HID device. USB ID `2e3c:5558`. Reports are 64 bytes. Byte 0 of a write buffer is the report ID, `0`.

| Frame | Bytes | Purpose |
|---|---|---|
| `aa 81 ... 8e` | Command, 61 zero bytes, checksum | Start. Send first |
| `aa 82 ... 96` | The same layout | Start. Send second |
| `aa 83 ... 9e` | The same layout | Keep-alive. Send about once each second |
| `aa 04 ...` | Four samples of 15 bytes, from byte 2 | Data. 100 samples each second |

The checksum in byte 63 is CRC-8 with polynomial `0x39`, initial value `0x42`, no reflection, no final XOR, over bytes 1 to 62. The tests check it against the three known frames.

One sample, little endian:

| Bytes | Field | Unit |
|---|---|---|
| 0 to 3 | Voltage, `uint32` | 10 µV |
| 4 to 7 | Current, `uint32` | 10 µA |
| 8 to 9 | D+, `uint16` | mV |
| 10 to 11 | D-, `uint16` | mV |
| 12 | Unknown. Reads as 1 | |
| 13 to 14 | Temperature, `uint16` | 0.1 °C |

Two public logger projects document this layout. This project checked the voltage and current fields on a real meter. It has not yet checked D+, D-, and temperature on a real meter.

### What the host cannot do

No public source documents a command that switches the meter output or cuts power or data. The FNB58 is an in-line meter and has no switching part. The only write that changes the meter behaviour is a fast-charge trigger, which asks the power source for another voltage. The public trigger frames conflict with each other and no source marks them as verified, so this project does not send them.

## Releases and CI

A push runs `go vet`, `go build`, and the tests. A tag named `v*` builds the release archives and publishes them. Read `.github/workflows/release.yaml` for the runner labels that each target needs. Today only the Linux amd64 job is enabled. The other targets need native runners.

## Microsite

The `site/` folder holds a static page for the project. Open `site/index.html` in a browser, or serve the folder with any static file server.
