# Configuration reference

The program has no configuration file: every setting has a built-in value, and
most users need no configuration. This reference is for development,
fixed-device selection, and diagnosis.

## Local settings

To change a setting, create `server.local.json` in the installation folder
(next to `Update.exe`, or at the root of a source checkout) and put only the
values you want to change in it:

```json
{
  "runtime": { "launcherAddress": "127.0.0.1:9090" },
  "android": { "serial": "emulator-5554" }
}
```

Each value in this file replaces the built-in one; everything else keeps
following the installed release. A setting that a later release no longer
knows is ignored, and game values (`client`, `patch`) are not settings: they
come from the prepared data. Invalid addresses stop startup.

## Selecting a settings file

By default, the program reads `server.local.json` from the installation folder.
The program folder is the one holding `bin\ptcgp-server.exe`. Override the
settings file with either:

```bat
ptcgp-private-server.exe --config C:\path\to\settings.json
```

```powershell
$env:PTCGP_SERVER_CONFIG = 'C:\path\to\settings.json'
.\ptcgp-private-server.exe ui
```

The folder of the settings file is the data folder: relative data and runtime
paths are resolved from it (the parent of `current` in an installed app,
otherwise the source checkout), not from the terminal's current directory.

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
The game's own hosts come from the prepared data; `android.redirectHosts` only
adds hosts the game's code does not name.

## Data

| Field | Purpose |
| --- | --- |
| `data.masterData` | Locale-aware master-data directory |
| `data.images` | Indexed image directory |

These paths have no built-in value. Before the panel enables
Local mode, the launcher resolves a validated generation under
`data/generations/`. The server performs the same resolution when started
directly. Do not point these fields at an incomplete `.pending` generation;
only development installations normally override them.

## Game profile

The game protocol (Takasho) the server implements, and the version it answers
with, are compiled in (`protocol.SDKVersion` and
`protocol.ResponseProtocolVersion`, next to the generated messages).

Everything that depends on the game is read from the device when the data is
prepared and saved with it, in `data/generations/<key>/game.json`:

- the client identity (application version, build hash, SDK versions, hosts),
  read from the installed game's code and configuration;
- the asset and master-data revisions, read from the game's own download record;
- the byte- and hash-guarded TLS patch, derived from the game's TLS library.

A game build that uses another protocol than `protocol.SDKVersion` is refused:
it needs a program update. Do not edit `game.json`; prepare the data again.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `PTCGP_SERVER_CONFIG` | Select another settings file |
| `PTCGP_PROGRAM_DIR` | Select the program folder (development) |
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
| `--config <path>` | Use another settings file |

Windows-style option names are case-insensitive. Example:

```bat
ptcgp-private-server.exe status -Serial 127.0.0.1:5555 -Json
```
