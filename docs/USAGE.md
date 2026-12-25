# Using PTCGP Private Server

The control panel is the main interface. Start it with `ptcgp-private-server.exe`.

You can use a rooted Android emulator or a rooted physical phone. A phone can
connect over USB or Wi-Fi ADB; follow the
[phone connection guide](INSTALLATION.md#physical-android-phone-usb-or-wi-fi)
before starting Local mode. The device selector, account exclusivity, and mode
controls work the same way for either kind of device.

## The safe daily workflow

```text
Connect rooted Android device → Open panel → Prepare data if prompted → Local
→ Open a local profile → Finish playing → Official (or Stop all)
```

1. Connect the Android device and open the control panel. On a new installation,
   wait for the game data import to finish; select the device if prompted.
2. Select **Local** and wait for **Private server active**. Local mode is
   available only after preparation succeeds and the device is connected.
3. Open an account from the **Accounts** page.
   To play on a second device, select it beside **Refresh**, enable **Local**,
   and open a different account. The first game keeps running. Accounts in use
   show their device in the account list and cannot be launched elsewhere.
4. Make any profile or pack changes from the panel.
5. Before using an official account, select **Official**.
6. Use **Stop all** when you want to restore all managed devices and close the
   local tools.

**Local** and **Official** act only on the selected device. **Stop all** stops
the servers and restores all managed devices, then closes the panel. If a
device is disconnected, its restoration is deferred until it is reconnected.
Switching the selected device never reruns the shared data import.

Do not launch an official account while Local mode is active.

After the first import, the panel can open Accounts using prepared data even
when the device is offline. Reconnect it before enabling Local mode. If
preparation stops or reports an error, use **Retry preparation** on the
preparation page; see [Preparation and updates](LOCAL-DATA-UPDATES.md) for
recovery details.

## Connection modes

### Local

Local mode checks the supported client and patch hashes on the selected
device, starts its private server, installs temporary Android routing and the
local certificate, and creates its ADB tunnel. The server starts while Android
is configured. If the device still carries a verified Local setup (for example
after the panel restarted), only the server and the ADB tunnel are restored.
Other devices keep their current mode. The game is not opened until you select
**Open account**. While a switch runs, the control bar shows its current step.

### Official

Official mode closes the game on the selected device, restores its verified
native-library backup, removes its local routing and Android certificate, and
stops its private server. Its account becomes available on another emulator.
Other game sessions continue running. Your profiles remain on disk and the
control panel stays open.

### Stop all

Stop all closes the games and performs the same Android restoration as Official
mode on every managed device, all at once, stops their private servers, and
closes the control panel after successful shutdown. A device that was never
switched to Local has nothing to restore: it is not searched for when it is
missing. If a device with local changes is unavailable, its server stops
immediately and Android restoration is recorded for the next time that device
is detected by the launcher.

### Remembered devices

**Settings → Remembered devices** lists every device the panel has managed,
connected or not. **Forget** removes an obsolete one (its ports, runtime files
and account reservation). The selected device, a device whose server runs, and
a device that still needs restoration cannot be forgotten: reconnect the latter
and switch it to **Official** first.

## Accounts

The Accounts page manages profiles that exist only in the local database.

### Create a profile

Select **New account**, then choose:

- **Empty account** for a clean inventory; or
- **God account** for cards, resources, and accessories, including the number
  of card copies per language.

Set the name, level, and experience, then create the account. You can duplicate
an existing profile when you want a safe starting point for experiments.

### Edit a profile

Choose a profile in the left column. The editor is split into:

| Section | What it changes |
| --- | --- |
| Profile | Name, level, experience, tutorial state, icon, and emblems |
| Resources | Currencies and other item quantities |
| Cards | Collection quantities by card and language |
| Battle | Playmats, sleeves, and coins |
| Showcases | Binders and display boards |

Profile identity changes require **Save profile**. Inventory changes are
applied from their own controls.

### Open a profile in the game

The selected device must be connected. Select the profile, then **Open
account**: Local mode is enabled first when it is not already active. The launcher writes that device's
local account state and starts its game. Opening another profile on the same
device replaces that game session without repeating data preparation.

A profile can run on only one device at a time. Accounts in use display their
device and cannot be opened elsewhere. Select **Official** on that device,
or **Stop all**, to release the account. The panel also releases it after
detecting that its game or server has stopped.

Deleting a local profile is permanent. It does not delete or change an official
account. A profile in use must be released before it can be deleted.

## Pack Studio

Pack Studio decides what the next packs opened in local mode contain, for all
local accounts. Click a tile to choose the kind of draw:

- **Official odds**: every pack opens as on the official servers.
- **Five chosen cards**: one pack always gives the five cards you choose, on
  their own page. The other packs keep the official odds.
- **Kind of pack**: always the same kind (regular, rare, one more card…), with
  random cards.
- **Guaranteed rarity**: every card has the chosen rarity.
- **Custom**: up to 11 cards per pack and 10 packs per x10 opening (more with
  the giant openings mod), drawn from the expansions, rarities and types you
  add. An x1 opening always gives one pack. Type the numbers or use their
  buttons; the link under them leads to the mod that raises these limits.

The left side shows a pack and an example of what it would give, drawn again
at each change. A pack without the chosen kind or rarity keeps the official
odds. Each choice applies at once to the next pack opened; five chosen cards
apply from the fifth one. The top of the page and a label on the tile say which
draw is active.

Two settings apply to every kind of draw: **Free openings** use no pack stamina
or Poké Gold, and **Repeat a draw** gives the same cards again for the same
number.

## Game Mods

Game Mods change the game installed on the emulator selected at the top of
the window. Each emulator keeps its own choices.

| Mod | What it does |
| --- | --- |
| **Giant openings** | Opens more than 10 packs at once (the game's limit) and sets the cards per pack. Pack Studio then offers these counts. |
| **Dark mode** | Dark interface colors. |
| **Versus auto battle** | The Auto button also works in versus battles: the game's own Auto AI plays as in solo battles, from what you see and what you saw during the battle, never from the opponent's hidden cards. |
| **Custom battle AI** | Replaces the game's battle AI with a model you import (`.ort`, in the format of the game's own): solo opponents and the versus Auto button. Local mode only. |
| **Game speed** | Plays the whole game faster, from x2 to x30: battles, openings and animations, on top of the game's own battle speed. The speed changes at once, even while the game is open. Sound, loading and real time limits keep their pace, and very high speeds may break the game. Local mode only. |

Each mod is **Off**, on in **Local** mode, or on **Everywhere**, the official
servers included (dark mode and versus auto battle only). For giant openings, set the
cards per pack and add the numbers of packs one by one. Changes wait in a bar under the list;
**Install** copies them to the emulator, and they take effect the next time the
game starts. Switching between Local and Official then installs the right mods
by itself. **Restore the original game** turns every mod off on that emulator.

Asset mods (giant openings, dark mode, custom battle AI) are built on the PC from the game's own
files the first time, then reused. Dark mode also installs a game module, like
versus auto battle, for the screens those files cannot reach (the transition
between screens, the background under the collection). After an official game data update the
game downloads its files again; install the mods again once it is done.

## Versus

The page follows the versus battles of the devices in local mode. The battle
being played is shown at the top with both players, their rank and its clock;
a player waiting for an opponent has a free place beside them. Below, each
device tells which account plays on it, then come the game's modes: random,
private and event matches need two devices, ranked matches also work alone when
bots are on. The **Ranked match** tile turns them on and sets how long a player
waits before one comes. The last battles, on the side, crown the winner; they
are kept until the server stops. Ranked points and event wins are edited in
**Accounts**.

## Wonder Pick

![The Wonder Pick page, with a bonus pick, a Chansey pick and simulated players' picks](assets/screenshots/wonder-pick.png)

The page shows the Wonder Pick list of one account in local mode, drawn like
the game's screen and three picks to a row: 12 picks and the last 4 expired
ones, renewed every 30 minutes. Picks come from packs opened by your other
accounts and from simulated players, whose packs follow the game's odds. Up to 4 picks come from the account's friends.
Expired picks can be restored in the game with a rewind watch or Poké Gold.
Bonus and Chansey picks are shown first, then the friends' picks, the other
players', the expired ones and those already picked.

- Click a card to decide the one that will be won, whichever card you turn
  over in the game: it gets a yellow frame. Click it again to leave it to
  chance.
- The **+** next to the stamina refills it.
- **New picks** replaces the simulated picks; composed picks and those of your
  accounts stay.
- **Compose a pick** opens a page that shows the pick as the game will, with
  its cost, beside every card in the order of their numbers. Filter the cards
  by name, expansion or rarity, click 5 of them, and click one in the pick to make it the card won.
- Point at a pick to show the button that removes it.
- **Settings**, shared by all accounts and saved as you change them, turn
  simulated players off, make picks free and set the chance of a Chansey or
  bonus pick at each renewal. **Like the game** puts a chance back.

The game shows changes the next time you open Wonder Pick.

## Traffic

The Traffic page follows the selected device's sanitized HTTP and gRPC
exchanges while its local server is running. Saved traffic history also belongs
to that emulator. You can pause the live view, filter by protocol or status, and
inspect decoded request and response previews.

Sanitization reduces accidental exposure but is not a guarantee that every
value is safe to publish. Review exported or copied traffic before sharing it.

## Logs

The Logs page follows launcher and mode-change events. Filter by operation,
show only warnings and errors, or export a text copy for your own diagnosis.
Technical process output is available in the expandable section at the bottom.

Never publish logs without reviewing device identifiers, local paths, and
account-related values.

## Settings

Settings controls the interface language, light or dark appearance, theme
colors, and interface size. These preferences are stored in `data/desktop.json`
and do not change the game or local profiles.

## Back up local profiles

1. Select **Stop all** and wait for shutdown to complete.
2. Confirm that no launcher or server process is running.
3. Copy the entire `data/` directory to a private backup location.

Keep `data/` private. Do not back up or share `certs/` unless you understand the
security implications; certificates are regenerated automatically for a fresh
installation.

## Command-line shortcuts

```bat
ptcgp-private-server.exe rem Open the control panel
ptcgp-private-server.exe local       rem Enable Local on the selected device and open the panel
ptcgp-private-server.exe online      rem Restore Official on the selected device and open the panel
ptcgp-private-server.exe stop        rem Restore all managed devices and stop everything
ptcgp-private-server.exe status      rem Print the selected device's state
```

For automation-friendly JSON and device-selection options, see the
[configuration reference](CONFIGURATION.md#command-line-reference).
