# Configuration reference

The release works with the bundled `server.json`; most users need no
configuration. This reference is for development, fixed-device selection, and
diagnosis.

## Local settings

`server.json` belongs to the program: every update replaces it, so new fields
and new compatibility metadata arrive with the release. Do not edit it in an
installed app.

To change a setting, create `server.local.json` in the installation folder
(next to `Update.exe`, or next to `server.json` in a source checkout) and put
only the values you want to change in it:

```json
{
  "runtime": { "launcherAddress": "127.0.0.1:9090" },
  "android": { "serial": "emulator-5554" }
}
```

Each value in this file replaces the published one; everything else keeps
following the installed release. A setting that a later release no longer
knows is ignored.

The published configuration file is strict JSON. Unknown fields, missing required values,
invalid addresses, and incompatible release metadata stop startup.

## Selecting a configuration file

By default, the launcher searches for `server.json` from the current directory
upward, then beside the installed executables. Override it with either:

```bat
ptcgp-private-server.exe --config C:\path\to\server.json
```

```powershell
$env:PTCGP_SERVER_CONFIG = 'C:\path\to\server.json'
.\ptcgp-private-server.exe ui
```

Relative data and runtime paths are resolved from the installation folder
(the parent of `current` in an installed app, otherwise the directory containing
the configuration file), not from the terminal's current directory.

## Runtime

| Field | Default | Purpose |
| --- | --- | --- |
| `runtime.address` | `127.0.0.1:443` | First device's local HTTPS and gRPC game endpoint |
| `runtime.adminAddress` | `127.0.0.1:8081` | First device's internal administration API |
| `runtime.launcherAddress` | `127.0.0.1:8080` | Control panel API used by the desktop app |
| `runtime.database` | `data/ptcgp.db` | SQLite profile database |
| `runtime.certificate` | `certs/server.pem` | Generated server certificate |
| `runtime.privateKey` | `certs/server-key.pem` | Generated private key |
| `runtime.certificateAuthority` | `certs/ca.pem` | Generated local CA certificate |
| `runtime.trafficLog` | `data/runtime/traffic.jsonl` | Sanitized traffic history |
| `runtime.runtimeDirectory` | `data/runtime` | Process IDs, logs, mode, and recovery state |
| `runtime.strictMetadata` | `true` | Require the approved client metadata profile |

`adminAddress` and `launcherAddress` must use `127.0.0.1` and must be different.
Keep the game, internal administration, and panel services on loopback.

Additional devices receive independent loopback game and administration ports
automatically. Their addresses are saved in `emulators.json` under
`runtime.runtimeDirectory`; no manual port configuration is needed. Each
device's ADB tunnel maps Android port `443` to its own Windows game endpoint.

## Android

| Field | Purpose |
| --- | --- |
| `android.serial` | Optional startup ADB serial; empty restores `data/device.json`, then enables automatic discovery |
| `android.package` | Installed Android game package |
| `android.activity` | Activity opened by the launcher |
| `android.redirectHosts` | Hosts redirected only while Local mode is active |

For normal use, choose the device in the panel; no manual serial is required.
A rooted phone connects through USB or Wi-Fi ADB, following the
[phone setup guide](INSTALLATION.md#physical-android-phone-usb-or-wi-fi).
`data/device.json` is written automatically after selection. Independent server
addresses are saved in `data/runtime/emulators.json`; additional device runtime
files live under `data/runtime/emulators/`. Accounts and imported data are shared.
These runtime paths assume the default `runtime.runtimeDirectory`.
For a temporary command-line device override, use `-Serial` instead of editing the file.
Do not change package, activity, routing, or host values unless you are building
and validating a different supported client profile.

## Data

| Field | Purpose |
| --- | --- |
| `data.masterData` | Locale-aware master-data directory |
| `data.images` | Indexed image directory |

The bundled `server.json` does not set these paths. Before the panel enables
Local mode, the launcher resolves a validated generation under
`data/generations/`. The server performs the same resolution when started
directly. Do not point these fields at an incomplete `.pending` generation;
only development installations normally override them.

## Client, contracts, and patch

The `client`, `contracts`, and `patch` sections describe one approved game
build:

- `client` pins application, SDK, protocol, host, and build identifiers;
- `contracts` pins the Protobuf descriptor fingerprint compiled into the
  server;
- `patch` defines a byte- and hash-guarded TLS patch for the exact native
  library.

These values are release metadata, not user preferences. Do not edit version or
hash fields to bypass compatibility checks. Supporting another game build
requires a newly validated profile and patch.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `PTCGP_SERVER_CONFIG` | Select another configuration file |
| `PTCGP_ADB_SERIAL` | Select a default ADB device serial |
| `PTCGP_TEST_MASTER_DATA` | Opt in to development integration checks against a local dataset |

An explicit command-line option takes precedence over its environment default.

## Command-line reference

```text
ptcgp-private-server.exe [action] [options]
```

### Actions

| Action | Effect |
| --- | --- |
| omitted or `ui` | Start and open the control panel |
| `local` | Enable Local mode on the selected device, then open the panel |
| `online` | Restore Official mode on the selected device, then open the panel |
| `stop` | Restore all managed devices and stop their servers and the panel |
| `status` | Inspect and print the selected device's state |

### Options

| Option | Effect |
| --- | --- |
| `-Serial <serial>` | Override the selected ADB device; `stop` still affects all managed devices |
| `-Package <name>` | Override the Android package for this command |
| `-NoOpen` | Do not open the desktop window |
| `-Json` | Print action or status output as JSON |
| `--config <path>` | Use another `server.json` |

Windows-style option names are case-insensitive. Example:

```bat
ptcgp-private-server.exe status -Serial 127.0.0.1:5555 -Json
```

## Tailscale phone access

An optional local override enables direct gameplay for one physical phone:

```
{
  "android": {
    "tailscale": {
      "deviceSerial": "PHONE1234",
      "serverIP": "100.80.0.10",
      "phoneIP": "100.80.0.20"
    }
  }
}
```

Use the physical Android serial (ro.serialno) and each device's IPv4 Tailscale
address. Restart the desktop panel, connect the phone through ADB, select it,
and open the desired account. Setup checks the phone identity and applies
the normal game integration, retaining loopback hosts routing for Android
startup services. The bundled ARM64 phone relay listens on 127.0.0.1:443 and
forwards the traffic through Tailscale to the PC.

The panel starts a raw TCP bridge on the PC's Tailscale IP, port 443, pointing
to that phone's loopback game endpoint. Only the configured phone's Tailscale
source IP is admitted. TLS and HTTP/2 pass through unchanged. Other Android
devices keep using ADB tunnels; administration services remain on loopback.
The phone relay uses the existing temporary root to bind port 443 and selects
the current Android VPN network explicitly. It does not change the phone's
VPN settings or expose a phone listener to other devices.

After setup and login, ADB may disconnect: gameplay uses Tailscale directly.
The PC must remain awake with the server and Tailscale connected. The existing
temporary-root and phone integration must remain active. Rebooting the phone,
changing profiles, or reapplying setup requires reconnecting it for setup.
If Wireless debugging changes port, select the newly connected phone in the
desktop panel before opening its account.

Official or Stop stops the owned phone relay, closes the remote bridge and
restores the normal Android routing. PID reuse is guarded by the exact relay
command line and the bundled binary is checked by SHA-256 before execution. If the phone is unreachable, Stop still closes the bridge/server and
defers phone restoration until reconnection. Do not close the server while
expecting to play remotely. To disable remote mode, remove android.tailscale
from server.local.json, restart the panel, reconnect and reopen the phone's
account so the normal ADB routing is applied again.


Build the bundled phone component with the existing Go toolchain:

```
$env:GOOS = 'linux'
$env:GOARCH = 'arm64'
$env:CGO_ENABLED = '0'
go build -trimpath -ldflags '-s -w' -o <runtime>/bin/ptcgp-phone-relay ./cmd/ptcgp-phone-relay
```

Then build the Windows backend with GOOS/GOARCH restored to windows/amd64.
The component is deployed during normal phone setup; no Android APK or
additional third-party program is installed.

Remote app relaunch:
- While a configured Tailscale game host is running, its selected account stays
  reserved even if the Android game closes or ADB disconnects. Launch the game
  directly on the phone to authenticate again; Open account is only needed to
  establish or change the selected account.
- Official, Stop and ending hosting release the reservation. Ordinary emulator
  sessions retain their existing automatic release after the game closes.
- This fixes the former GUI polling behavior that revoked the account/session
  after app exit and caused a fresh launch to require Open account again.

The remote listener is opt-in and accepts only the configured phone over a
private Tailscale network. The panel and administration listeners remain on
loopback; no public-interface listener or Internet port forwarding is added.
The tailnet access policy must allow this phone to reach the PC's TCP port 443.

The PvP engine introduced in 1.8.1.5 uses its separate upstream ADB engine
connection. This relay currently covers login, collection, packs and solo play;
remote PvP engine transport is not included. USB or Wi-Fi ADB is still needed
for that engine connection.
