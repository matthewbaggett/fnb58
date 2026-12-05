# fnb58

`fnb58` is one program for the FNIRSI FNB58 USB power meter. It records every sample to a SQLite
database. It also queries the data, finds power events, and shows a live window.

The same binary runs in six modes. Run `fnb58 -version` to see the version.

## Install

Download the archive for your system from the releases page of this repository. Unpack it and
copy `fnb58` to a folder on your `PATH`. Each release has a `SHA256SUMS` file.

To build from source, install Go 1.26 or later and a C compiler. Then run:

```bash
go build -o fnb58 .
```

The build needs cgo. Fyne needs OpenGL, and `go-hid` builds the bundled `hidapi`.

| System | Packages for a source build |
|---|---|
| Debian, Ubuntu | `gcc pkg-config libgl1-mesa-dev xorg-dev libudev-dev libwayland-dev libxkbcommon-dev wayland-protocols` |
| macOS | Xcode command line tools |
| Windows | MinGW-w64 `gcc` |

## Modes

| Mode | What it does |
|---|---|
| `daemon` | Records every sample to the database. Runs until you stop it |
| `query` | Prints a summary of a time range. Can also write JSON, CSV, or an SVG chart |
| `events` | Lists the power events that the daemon latched |
| `mark` | Inserts a marker event with a note, to match actions to the data |
| `wait` | Blocks until a matching event arrives. Exits 0 on a match, 1 on a time out |
| `gui` | Opens the live window. It reads the database, so it runs while a daemon runs |

Every mode that uses the database takes `-db <file>`. The default is
`~/Documents/gemini-backup/fnb58/power.db`.

```bash
fnb58 daemon -db power.db
fnb58 query -last 5m -bucket 1s -json - 
fnb58 query -from 19:40:00 -to 19:45:00 -csv out.csv -svg out.svg
fnb58 events -last 10m -kind step_up -json
fnb58 mark "pressed power button"
fnb58 wait -kind step_up -min-to 300 -timeout 120s
fnb58 gui -window 60
```

### Events

The daemon averages the current in 200 ms buckets. It keeps the last stable level. It latches an
event when the 600 ms average leaves that level by more than the larger of 30 mA and 25 %, for
three buckets in a row.

| Kind | Meaning |
|---|---|
| `on` | The level rose from below 8 mA to 8 mA or more |
| `off` | The level fell below 8 mA |
| `step_up` | The level rose |
| `step_down` | The level fell |
| `mark` | A marker that `fnb58 mark` inserted |

### The GUI

The window shows the live voltage, current, power, and D+, D-, and temperature values. It shows
the charge (mAh) and energy (Wh) of the visible range. It also shows the minimum, average, and
maximum current. Below the read-outs are a current graph and a voltage graph. Pick a window of
10 s, 1 min, 5 min, or 1 h. Pause freezes the graphs. Move the pointer over a graph to read a
value. Event rows from the `events` table show as labelled vertical lines.

The GUI opens the database read-only. When no data arrives, it shows a **Start recording**
button. The button starts `fnb58 daemon` as a child process. The child stops when you close the
window. D+, D-, and temperature show only for samples that a daemon of this version recorded.

## Database

SQLite, WAL mode. Times are microseconds since the Unix epoch.

| Table | Columns |
|---|---|
| `samples` | `t_us INTEGER`, `v REAL` (volts), `ma REAL` (milliamps) |
| `events` | `t_us INTEGER`, `kind TEXT`, `from_ma REAL`, `to_ma REAL`, `note TEXT` |
| `aux` | `t_us INTEGER`, `dp REAL` (volts), `dn REAL` (volts), `temp_c REAL`. One row for each data packet |

`samples` and `events` are the same as in earlier versions. Only the daemon creates `aux`. Old
databases work without it.

## Protocol notes

The meter is a USB HID device. USB ID `2e3c:5558`. Reports are 64 bytes. Byte 0 of a write
buffer is the report ID, `0`.

| Frame | Bytes | Purpose |
|---|---|---|
| `aa 81 ... 8e` | Command, 61 zero bytes, checksum | Start. Send first |
| `aa 82 ... 96` | The same layout | Start. Send second |
| `aa 83 ... 9e` | The same layout | Keep-alive. Send about once each second |
| `aa 04 ...` | Four samples of 15 bytes, from byte 2 | Data. 100 samples each second |

The checksum in byte 63 is CRC-8 with polynomial `0x39`, initial value `0x42`, no reflection,
no final XOR, over bytes 1 to 62. The tests check it against the three known frames.

One sample, little endian:

| Bytes | Field | Unit |
|---|---|---|
| 0 to 3 | Voltage, `uint32` | 10 µV |
| 4 to 7 | Current, `uint32` | 10 µA |
| 8 to 9 | D+, `uint16` | mV |
| 10 to 11 | D-, `uint16` | mV |
| 12 | Unknown. Reads as 1 | |
| 13 to 14 | Temperature, `uint16` | 0.1 °C |

Two public logger projects document this layout. This project checked the voltage and current
fields on a real meter. It has not yet checked D+, D-, and temperature on a real meter.

### What the host cannot do

No public source documents a command that switches the meter output or cuts power or data. The
FNB58 is an in-line meter and has no switching part. The only write that changes the meter
behaviour is a fast-charge trigger, which asks the power source for another voltage. The public
trigger frames conflict with each other and no source marks them as verified, so this project
does not send them.

## Run on macOS

Nothing to install. macOS reads the meter through `hidapi` and needs no driver. The first run of
a downloaded binary can need approval in System Settings, under Privacy and Security.

## Run on Linux

Copy the udev rule, so a normal user can open the device:

```bash
sudo cp contrib/99-fnb58.rules /etc/udev/rules.d/
sudo udevadm control --reload-rules && sudo udevadm trigger
```

Unplug the meter and plug it in again. The GUI needs OpenGL and a display.

## Run on Windows

Run `fnb58.exe` from a terminal. Windows needs no driver for a HID device.

## Releases

A push runs `go vet`, `go build`, and the tests. A tag named `v*` builds the release archives and
publishes them. Read `.github/workflows/release.yaml` for the runner labels that each target
needs. Today only the Linux amd64 job is enabled. The other targets need native runners.
