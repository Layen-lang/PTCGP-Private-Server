# Installation

This guide takes you from a clean Windows machine to a working local profile.
If the server is already installed, continue with the [user guide](USAGE.md).

## Choose how to install

For most people, use the published Windows release. It contains the launcher,
server, web interface, extraction rules, and precompiled Rust tools. Game
data is prepared locally on first launch. Building from source is for
contributors and developers.

| Method | Requires Go and Rust | Recommended for |
| --- | --- | --- |
| [Windows release](#install-a-windows-release) | No | Almost everyone |
| [Source checkout](#run-from-source) | Yes | Development and contributions |

## Requirements

### Windows computer

- Windows 10 or later.
- Permission to run the extracted executables and bind local ports `443`,
  `8080`, and `8081`.
- Enough free space for the release, imported game data, your profiles, and any emulator.

### Android device: emulator or rooted phone

The Android device must provide all of the following:

- a 64-bit Android system (x86-64 or ARM64) able to run the supported ARM64 game;
- ADB access;
- root through `su`;
- support for `adb reverse`;
- writable or bind-mountable system files;
- Pokémon TCG Pocket **1.8.1**, installed by you.

These requirements are stricter than simply enabling Android developer mode.
If a device cannot provide root or system mounts, it is not compatible.
Root is mandatory on physical phones as well as emulators. A rooted physical
Android phone has been tested successfully, including over Wi-Fi ADB. This
confirms the tested setup; other models and ROMs must satisfy the same checks.

### ADB

1. Download
   [Android SDK Platform-Tools](https://developer.android.com/tools/releases/platform-tools)
   from the official Android Developers website.
2. Extract it to a stable folder, for example
   `C:\Android\platform-tools`.
3. Open **Edit the system environment variables** from the Windows Start menu.
4. Select **Environment Variables**, edit your user **Path**, and add the folder
   containing `adb.exe`.
5. Close any existing terminals and open a new Command Prompt.

Verify the installation:

```bat
adb version
adb devices
```

Your Android device must appear with the state `device`, not `offline` or
`unauthorized`.

You can also verify root access:

```bat
adb -s DEVICE_SERIAL shell su -c id
```

Replace `DEVICE_SERIAL` with the exact serial from `adb devices`. Accept the
root manager's request on Android if shown. The result must identify user
`root` or UID `0`.

## Physical Android phone: USB or Wi-Fi

The phone runs the game; the Windows computer runs the private server. Keep
the computer and the chosen ADB connection available throughout preparation,
playing, and restoration. Install the supported game and finish its resource
download on the phone before preparing local data.

### USB connection

1. Enable **Developer options**, then **USB debugging** on the phone.
2. Connect it with a USB data cable, unlock it, and accept the computer's
   debugging authorization prompt.
3. Run `adb devices -l` on Windows. If nothing appears, check the cable and
   install the manufacturer's Windows ADB USB driver if needed. See
   [Android's hardware-device setup](https://developer.android.com/studio/run/device).
4. Run the root check above using the phone's serial and grant shell root access
   in its root manager.
5. Keep the cable connected, then follow [First launch](#first-launch). Select
   the phone beside **Refresh**, enable **Local**, and open a local account.

### Wi-Fi connection on Android 11 or later

Use current Android SDK Platform-Tools. On the phone, enable **Developer
options → Wireless debugging** on the same local network as the computer.

The app does this for you in **Settings → Devices → Phone over Wi-Fi**:

1. On the phone, choose **Pair device with pairing code**. In the app, enter
   the IP address and port and the 6-digit code it shows, then click **Pair**.
   Pairing is needed once per computer.
2. The app connects automatically when the phone announces itself on the
   network. Otherwise, enter the address and port from the main **Wireless
   debugging** screen and click **Connect**. This port changes each time
   wireless debugging is turned on: reconnect with the new one.
3. Choose the phone beside **Refresh** and follow [First launch](#first-launch).

To do the same from a terminal:

1. Choose **Pair device with pairing code** on the phone.
2. On Windows, run `adb pair` with the address and pairing port shown there:

   ```bat
   adb pair 192.168.1.50:37099
   ```

   Enter the displayed pairing code when asked. Addresses and ports here are
   examples; substitute the phone's values.
3. Return to the main **Wireless debugging** screen. If `adb devices -l` does
   not list the connected phone, use `adb connect` with that screen's address
   and connection port:

   ```bat
   adb connect 192.168.1.50:41815
   adb devices -l
   ```

   The connection port is distinct from the pairing port. Use the displayed
   connection port rather than assuming `5555`.
4. Check root using the exact serial listed by ADB, then follow
   [First launch](#first-launch). The USB cable is not needed for this method.

These steps follow the official
[ADB wireless-debugging guide](https://developer.android.com/tools/adb#connect-to-a-device-over-wi-fi).

### Wi-Fi after an initial USB connection

If Wireless debugging is unavailable, connect and authorize the phone over USB
first. With both devices on the same local network, run:

```bat
adb -s PHONE_USB_SERIAL tcpip 5555
adb connect 192.168.1.50:5555
adb devices -l
```

Replace `PHONE_USB_SERIAL` with the USB serial and `192.168.1.50` with the
phone's Wi-Fi address. Once the network connection reports `device`, unplug
USB and select the Wi-Fi phone entry in the panel. This method requires the
phone's ADB daemon to support TCP mode. Android documents it as the
[USB-assisted Wi-Fi method](https://developer.android.com/tools/adb#wireless).

After playing, restore **Official** while ADB is still connected. For this TCP
method, `adb -s 192.168.1.50:5555 usb` returns ADB to USB mode; for paired
Wireless debugging, switch **Wireless debugging** off on the phone.

### Using the game over Wi-Fi

Wi-Fi access alone is insufficient: the phone must be connected to ADB and
listed as `device`. **Refresh** updates the selector after that connection;
it does not pair phones automatically. Local mode creates the game's ADB
reverse tunnel automatically, just as it does over USB. Keep game and internal
administration listeners on loopback; you do not need to expose port `443`
for this ADB setup.

If the Wi-Fi address or connection port changes, reconnect using the current
values, select **Refresh**, and re-enable **Local** to restore the tunnel.
When changing between USB and Wi-Fi, restore **Official** through the current
connection first, then connect and select the new transport before enabling
**Local** again. Restore **Official** or use **Stop all** before disconnecting
ADB; an unavailable device's restoration remains pending until it reconnects.

## Install a Windows release

1. Open the
   [latest release](https://github.com/Layen-lang/PTCGP-Private-Server/releases/latest).
2. Download `PTCGPPrivateServer-win-Setup.exe` and run it. It installs for
   your Windows user, without administrator rights, creates the shortcuts and
   opens the control panel. Windows may warn that the publisher is unknown:
   the installer is not code-signed.

To keep everything in a folder of your choice instead, download
`PTCGPPrivateServer-win-Portable.zip`, extract the **entire** archive into a
folder your Windows user can modify and launch `PTCGP Private Server.exe`.
Both forms update themselves the same way.

The installation (`%LocalAppData%\PTCGPPrivateServer`, or the extracted
portable folder) is laid out as follows:

```text
PTCGPPrivateServer/
├── current/          program files, replaced as a whole by every update
│   ├── ptcgp-private-server.exe
│   └── bin/ptcgp-server.exe
├── data/             accounts, imported game data, logs (created on first use)
├── certs/            local certificate authority (created on first use)
├── server.local.json optional local settings
└── Update.exe
```

Never store your own files in `current`: an update replaces that folder.

Do not copy certificates from another installation. The launcher creates a
unique local certificate authority on first use.

## First launch

1. Start the emulator or connect the rooted phone over USB or Wi-Fi ADB, and
   wait for Android to finish booting.
2. Close the game if it is already running.
3. Double-click `ptcgp-private-server.exe`.
4. The control panel window opens.
5. Wait for preparation to import the installed game's data and all nine languages.
   Select the Android device if several are connected. The panel switches to Accounts
   when validation succeeds.
6. Select **Local** in the top bar.
7. Wait until the status becomes **Private server active**.
8. Create or select a profile under **Accounts**, then select **Open account**.

The first switch to Local mode can take longer because certificates, runtime
folders, and a verified Android backup are created.

## Multiple emulators or devices

Use the device selector at the top right, next to **Refresh**. It remains visible
with one device, and the panel remembers your choice in `data/device.json`.
Leave `android.serial` empty to restore that remembered choice on startup;
setting it explicitly overrides the saved selection.

You can use several emulators at once: select A, enable **Local**, and open one
account; then select B, enable **Local**, and open another. Each emulator has
its own game session, server endpoint, tunnel, and restoration state. A running
account cannot be opened on another emulator. **Official** affects the selected
emulator; **Stop all** restores and stops every managed game session.

Connected rooted phones use the same selector and per-device controls. A local
account cannot run on a phone and an emulator at the same time either.

Switching devices does not repeat installation preparation. Imported game data
is shared, and compatibility is checked before Local mode starts on each device.
ADB transports that refer to the same Android instance are treated as one device.

You can test a serial before saving it with a one-off status command:

```bat
ptcgp-private-server.exe status -Serial 127.0.0.1:5555
```

## Run from source

Install these development tools first:

- Go 1.26.12 or a later compatible Go 1.26 release;
- Rust with both Linux musl targets listed below;
- ADB and the Android-device requirements above.

Then run:

```powershell
git clone https://github.com/Layen-lang/PTCGP-Private-Server.git
cd PTCGP-Private-Server
rustup target add x86_64-unknown-linux-musl aarch64-unknown-linux-musl
powershell -ExecutionPolicy Bypass -File desktop/build.ps1
.\ptcgp-private-server.exe
```

`desktop/build.ps1` builds `bin\ptcgp-server.exe` and `ptcgp-private-server.exe`
(with the Android readers compiled in). Run it again after changing the
sources. For the full manual build and validation workflow, see
[Development](DEVELOPMENT.md).

## Updating

The installed app checks the project's GitHub releases at startup and every
six hours, and downloads a new version in the background. Use
**Update and restart** (or **Mettre à jour et redémarrer** in French) at the
bottom of the sidebar to install it. The program folder is replaced as a whole
and the app restarts; accounts, imported data, certificates and local settings
are outside that folder and stay in place. Update the game itself through its official source, in Official mode. When
the game has downloaded new data or a new build is installed, the app asks to
update the server data (**Update**); only what changed is imported. Local mode
waits for that update, and refuses a game build that uses another protocol.

See [Preparation and updates](LOCAL-DATA-UPDATES.md#program-updates) for
details and for moving from a 1.8.1.0 or older ZIP installation.

## Uninstalling safely

1. Connect every Android device used with Local mode and make sure ADB can see them.
2. Select each device in the panel, select **Official**, and wait for its
   restoration to complete.
3. Confirm each device's routing, certificate, and native-library states are
   official. For a command-line check, use `ptcgp-private-server.exe status -Serial <serial>`.
4. Select **Stop all**.
5. Uninstall **PTCGP Private Server** from Windows **Installed apps**, or
   delete the folder of a portable installation. Copy `data` elsewhere first
   if you want to keep your accounts.

Do not delete the installation while Android restoration is pending. If a step
fails, use the [troubleshooting guide](TROUBLESHOOTING.md).
