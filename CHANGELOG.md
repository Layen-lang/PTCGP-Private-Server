# Changelog

All notable project changes are documented here. The first three version
components identify the compatible game version; the fourth is the project
revision for that game version.

## [1.8.1.9] - 2026-12-25

### Added

- **Game speed** mod: the whole game plays x2 to x30 faster (battles,
  openings, animations). The speed changes at once, even while the game is
  open. It is on in local mode only.

### Fixed

- Versus auto battle and the other modifications with game code install in
  official mode on devices that keep the game's libraries inside its APK,
  such as MuMu Player. The Auto button was missing there, with a "No such
  file or directory" warning, until Local or Official had been selected once.
- Applying game mods reports an error when the game code could not be
  installed, instead of a success after a warning.
- The local server answers faster with large collections. It read every card,
  language, Flair and frame of the account again for most requests, such as
  the deck list, missions, the profile and versus.
- The battle menu tutorial is no longer completed again the first time the
  menu opens after each launch.

## [1.8.1.8] - 2026-12-24

### Added

- Wonder Pick in local mode, with its own **Wonder Pick** page. The list fills
  like the official one: 12 picks renewed every 30 minutes and the last 4
  expired ones, from your other accounts, the account's friends and simulated
  players who open packs with the game's odds, plus Chansey and bonus picks.
  The page looks like the game's screen, three picks to a row, with its icons,
  banners, expansion logos and fonts. It decides the card that will be won,
  composes a pick from 5 cards, removes or renews picks, and sets the chances
  and free picks. The new pictures come from your installed game: the
  application reads them once, the next time it prepares the game data.
- Expired Wonder Picks stay in the game's list and can be restored.
- **Custom battle AI** mod: a battle AI model imported on the Game Mods page
  replaces the game's own, for solo opponents and the versus Auto button. It
  is on in local mode only.

### Changed

- **Pack Studio** is a single page drawn like the game's screens instead of a
  step-by-step assistant: a tile for each kind of draw, an example of what the
  chosen pack would give, drawn again at each change, and the game's own names,
  logos and rarity icons. Five chosen cards are picked on their own page and
  can come from any expansion. The numbers of packs and cards can be typed,
  and a link leads to the Giant openings mod, which scrolls into view and
  lights up.
- **Versus** shows the battle being played like an arena, with both players,
  their rank and a clock, above the devices and the game's modes. The last
  battles crown their winner, and the bots' settings sit on the ranked tile.
- **Game Mods**: each mod is off, on in local mode or on everywhere, and the
  numbers of packs of giant openings are added one by one.
- Versus auto battle is played by the game's own Auto loop, as in solo
  battles: no more forced moves, and hidden cards are only guessed from what
  was seen during the battle.
- The README is shorter and shows the current application.

### Fixed

- Versus auto battle works on real phones. The game used to close about ten
  seconds after it started.
- Game Mods install on real phones over Wi-Fi: missing files are copied in one
  transfer, tried again after a short disconnection, instead of thousands of
  separate commands.
- A Wonder Pick costs stamina for its rarest card, not for the card won, and
  its experience follows that cost.
- Wonder stamina that had been full for a while no longer refills at once
  after a pick.
- Small card pictures are smoother in the application.

## [1.8.1.7] - 2026-12-17

### Changed

- Dark mode is more consistent across screens: texts and pictograms keep
  their contrast (white labels stay white, gray labels turn lighter), item
  and expansion icons and tinted pictures keep their colors, navy shadows no
  longer glow blue, and light gradients darken as a whole instead of half.
  Apply the mods again to rebuild it.
- Dark mode now also darkens battles: the default battle field turns dark,
  keeping its blue and red turn colors. The publishers' logos at start-up are
  light on the dark splash, and the light headers of the battle results
  (experience, rewards, statistics) turn dark too.
- Dark mode now also darkens the white transition between screens and the
  light background under the collection. Those are not in the game's
  modifiable files: dark mode installs a game module for them, like versus
  auto battle. The start-up screen stays light for now, as it is over before
  game modules load.

### Fixed

- Preparation reads the installed game correctly on emulators whose root
  shell alters binary output (LDPlayer 9 and 14): the game library was read
  with extra bytes and refused as invalid. A read that does not match the
  file's size on the device is now reported as such.
- Game Mods no longer fail for good with "original asset index is damaged".
  A copy of the game's index kept on the PC that does not match its name (read
  while a modified copy stood on the emulator) is read again, and an emulator
  holding only a modified copy is reported as such.
- Applying Game Mods waits for a pending game update, like Local mode: mods
  are built for the prepared game data, which another emulator may not run.

## [1.8.1.6] - 2026-12-16

### Added

- The server follows game updates by itself. It reads the revision the game
  downloaded from the game's own records, and when the game installed new data
  or a new build, the app asks to update; Local mode waits until then. The
  update imports only what changed, keeping every unchanged image and the
  master data when they did not change. **Later** postpones it until Local mode
  is requested.
- A new game build is recognized from the installed game itself: its client
  identity is read from the game code, and the TLS patch is derived from its
  TLS library. A build using another protocol is refused with a diagnostic.
- Game Mods page, with settings for each emulator: giant openings (more than
  10 packs per opening, more cards per pack), dark mode, and versus auto
  battle (the Auto button plays versus battles with the game's own AI, from
  the player's view only). Dark mode and versus auto battle can also stay on
  with the official servers.
- Pack Studio offers the pack counts and cards per pack that giant openings
  add.

### Changed

- No more `server.json` or `profiles/`: settings have built-in values, which
  the optional `server.local.json` overrides, and the game profile (client
  identity, revisions, TLS patch, hosts) is saved with the prepared data in
  `data/generations/<key>/game.json`.
- Images are found with rules on asset addresses instead of a published list:
  new cards, coins, sleeves, playmats and packs need no project release.
- Upgrading: the first launch prepares the data again (all images are
  reused). The emulator must be connected for it.
- The game code now lives in `native/android`: one loader that takes the
  Yaha library's place and loads every module (PvP engine host, versus auto
  battle), built by `native/android/build.ps1`.

### Fixed

- The logo of pack `BP001_0040`, whose texture name contains a space, is
  imported.
- `desktop/build.ps1` builds the game code from `native/android`.
- Local mode on Android 14 emulators such as LDPlayer 14: installing and
  restoring the certificate no longer fails with
  `nsenter: /proc/0/ns/mnt: No such file or directory`, and the fallback ADB
  tunnel finds the game's UID in Android 12+ package details.

## [1.8.1.5] - 2026-11-30

### Added

- Local PvP between devices in local mode: random and private matches,
  ranked matches with season points (and the season's bots when nobody else
  is waiting), and emblem events with their emblems. Battles run on the
  game's own engine, hosted on one player's device by a small library the
  panel installs in local mode and removes when switching to Official.
- The desktop Versus page shows local matchmaking, device hosts, active
  battles and recent results. It includes ranked bot settings, a practice
  opponent for random and private matches, and a profile editor for ranked
  points and emblem event wins.
- Versus rewards from the game data: experience for won random, ranked and
  event battles (private matches give none), event drops such as the Special
  Battle pack, event step rewards, and each season's final-rank rewards and
  emblem when its results are announced.

### Fixed

- Opening Ranked during a season result announcement now returns the announced
  season's profile, including for players who did not participate.
- Thanks and reactions now give their target a Shop Ticket, up to five per
  day as in the game; later ones are received empty. Senders are no longer
  limited to five thanks a day.

## [1.8.1.4] - 2026-11-29

### Added

- The Premium Pass. A button in the Profile tab gives or removes it, and
  complete accounts hold it from their creation. The game sees an active
  monthly subscription, the premium pack stamina of `PackPower.json` (one
  more pack a day, spent before the normal stamina) and can claim the
  premium missions, which are refused without the pass.

### Fixed

- A blank account owns only the six starter profile icons and no emblem.
  In the Profile tab, the profile picture and emblem lists show every icon
  and emblem of the game, owned ones first, with a button to give or remove
  each one; only owned ones can be equipped. A removed emblem leaves the
  profile slots, and the equipped icon cannot be removed.
- The present box works. Packs won in solo battles, missions and the shop,
  shop bonuses, the tutorial gift, cards shared by friends, thanks and
  showcase likes now arrive in the present box, with their sender and
  message, and receiving a pack opens it. Buying or earning a pack no longer
  fails, and goods bought in the shop no longer break the profile.
- The free and paid Poké Gold set on a profile appear in the game instead
  of 0. The wallet reports the profile selected for the emulator, with paid
  gold in the format the Nintendo SDK reads. The spendable balance is now
  always free plus paid gold, instead of the last value edited, and spending
  uses free gold first.
- Opening packs with Poké Gold or pack hourglasses charges what the game
  asked for: the pack stamina is recharged with the Poké Gold and hourglasses
  of the purchase (2 hours per Poké Gold and 1 hour per hourglass, from
  `PackPower.json` and `PackPowerCharger.json`), and exactly those are spent.
  The server used to ignore them and took 1 Poké Gold per missing point.
  Opening a pack no longer loses the recharge progress toward the next point.
- Solo battles grant their rewards: first-win rewards, random drops and
  objective rewards from `SoloBattleReward.json`.
- Pack Points now show their real balance on the pack selection screen and
  can be exchanged for cards (#11). The balance of every expansion is sent
  with the player's resources, a pack opening returns the new total, and an
  exchange records the card in the account's language. Exchange prices are
  read from `PackCeilPointPriceSetting.json`, and only cards that the packs of
  the chosen Pack Point group can contain are accepted. Pack guarantee points
  are now sent to the game as well.
- Reaching 10 copies of an eligible card grants its Gold Frame and Flair
  automatically, as set in `CardFrameDropSetting.json` and
  `CardSkinDropSetting.json`, and the game shows the drop notification (#13).
  Each drop is granted once per profile. Copies already spent on trades or
  card exchanges still count. All the ways of getting a card count: packs,
  special packs, Pack Point exchanges, missions, Wonder Pick, presents, shop
  purchases, level-up and tutorial rewards, trades and friends' gifts.
- Renaming a deck no longer always fails with "That deck name cannot be
  used" (#12). The word filter now answers like the official service, with
  one accepted result per submitted text, instead of an empty list that the
  game read as a rejection.
- Deck shields and play mats are no longer swapped in the player's
  resources, which crashed the game when changing a deck's accessories
  (#12).
- The cards highlighted on a deck box and the deck's visibility setting are
  kept when the deck is saved (#12).
- Rewards, battle results, trophies, presents, exchanges and Wonder Pick no
  longer send the whole collection back to the game. Their item state now
  lists only the cards, Flairs, frames and items that changed, with the
  usual totals: about 2 KB instead of more than 1 MB on a complete
  collection. Claiming missions after a battle sent such a response several
  times. The full inventory is still sent by the resource sync.
- Action sync after a battle answers in a few tens of milliseconds instead of
  several seconds. These slow syncs blocked every other request, and the
  game could crash when going through the result screens quickly (#12).

### Changed

- A tag pushed again no longer rebuilds a release that is already published;
  its date, files and download counts stay unchanged.

## [1.8.1.3] - 2026-11-15

### Changed

- The app now uses the game's own pictograms (search, delete, settings,
  arrows, profile, cards, battle, showcase, items…) wherever the game has an
  icon with the same meaning; the others keep their current icon. Like the
  cards, these pictograms are imported from the installed game, not shipped
  with the program, so an existing installation prepares its data once more
  after the update (only the new pictograms are read from the device).

### Fixed

- **Update and restart** no longer comes back offering the same update. The
  update is now installed once the window has closed, and an installation
  that Windows blocked (the program folder can stay locked for a few seconds)
  is tried again by itself at the next start, twice at most.
- The Accounts page no longer caps profiles at level 60. The highest level
  now comes from the imported game data (70 for game 1.8.1), and a complete
  account is created at that level.
- The language and theme menus in Settings open above their button when the
  window has no room below, instead of being cut off, and choosing an entry
  that hangs past the page no longer closes the menu first.

## [1.8.1.2] - 2026-11-14

### Fixed

- The app no longer mistakes another program listening on the panel port
  (Steam's debugger uses `8080`, for example) for its backend, which showed
  `HTTP error 404` on every page. It now checks that the panel itself answers,
  and otherwise moves the panel to a free port saved in `server.local.json`.
- **Update and restart** installs a downloaded update even when no backend is
  running.
- A first launch no longer stops on `preparation already running`: data
  preparation starts, or reports that no emulator is connected.
- Data preparation no longer freezes when ADB stalls one of its transfer
  streams (seen as a progress bar stuck near 4,960 / 5,621 images). A stream
  that sends nothing for 30 seconds is restarted for the images still missing.
  Files left on the device by an interrupted import are removed by the next one.

## [1.8.1.1] - 2026-11-14

### Changed

- Program updates are now handled by [Velopack](https://velopack.io). The app
  is installed with `PTCGPPrivateServer-win-Setup.exe` (or the self-updating
  portable archive), downloads new GitHub releases in the background and
  replaces the whole program folder on **Update and restart**, including the
  desktop app itself. Accounts, imported data and certificates now live beside
  the program folder. Installations from a 1.8.1.0 or older ZIP must be
  [moved once](docs/LOCAL-DATA-UPDATES.md#moving-from-1810-or-an-older-zip).
- `server.json` now always comes from the installed release. Local changes go
  in the optional `server.local.json`, which only lists the values to change.

- The control panel is now a native Windows app (`ptcgp-private-server.exe`)
  backed by a single server (`bin\ptcgp-server.exe`) that hosts every
  device's game server.
- Faster mode switches. Status checks no longer wait for disconnected
  devices that have nothing to restore (each one cost a 1.5 s ADB connection
  attempt on every poll), and a mode change interrupts a status check instead
  of waiting for it. Stop all stops devices in parallel and skips its final
  inspection. Local starts the server while Android is configured, renews
  certificates in-process, and only restores the ADB tunnel when the device is
  still set up. Official hashes the native library on the device instead of
  copying it.
- **Open account** enables Local mode first when needed.
- The control bar shows the current step of a running operation, and the
  journal records each operation's duration.
- The app always opens on **Accounts** instead of the last page shown.
- **Refresh** also reloads the visible page: the selected account's profile,
  resources and cards, the pack studio and the traffic history.
- Devices are named by what they are instead of the phone model emulators
  imitate: `LDPlayer #0`, `MuMu · Android Device #1`, or the phone's own name
  (`Test Phone 5G`) with an emulator, USB or Wi-Fi icon. The model and ADB
  address follow in grey. Emulators are recognised over ADB (x86 processor,
  services each emulator adds), which also settles which emulator owns a port
  that BlueStacks and LDPlayer both claim; the instance comes from the
  emulator's configuration, including the name given to a renamed LDPlayer
  instance. This replaces the model query and is still asked
  once per boot.

### Fixed

- MuMu Player instances are found: their ADB ports are read from MuMu's
  instance configurations.
- The device list no longer shows a stopped emulator under the name of
  another one now reachable on the same port (ADB reconnects it under the
  same transport ID); each listing checks the device's boot ID.
- **Stop all** no longer fails with `umount: /system/etc/hosts: Invalid
  argument` when two remembered serials reach the same Android: they are
  restored one after the other, and an unmount is no longer an error when
  the mount is already gone.
- Switching to Official and **Stop all** are about ten seconds faster: the
  game server no longer waits for long-lived streams (game streams, the
  traffic feed) to end before stopping, and closes them after a 2-second
  grace period.

### Added

- **Settings → Remembered devices**, to forget obsolete devices.
- **Settings → Phone over Wi-Fi**: pair and connect a phone with Android
  wireless debugging from the app, without typing `adb pair` and
  `adb connect`. After pairing, the phone is connected automatically when it
  announces its connection port on the network.

### Removed

- The browser panel, including the home Wi-Fi panel on port 8082.
- The unused `runtime.lanAddress` and `android.serverAddress` settings.

## [1.8.1.0] - 2026-10-29

### Changed

- Adopt the Pokémon TCG Pocket 1.8.0 Player API protocol: drop the removed
  `Echo/EchoV1` and `ItemShop/GetPurchaseSummariesV1` handlers.

### Added

- Share private match rules between local players by room password, list
  friends' first decks as someone decks, and answer the new versus battle
  record lists (empty locally).
- Report the weekly special pack right as available; special pack openings are
  refused until they are modelled locally.

### Fixed

- Illegal mode no longer fails when its filters select a rarity absent from
  the opened pack, such as the special-pack-only rarity of 1.8.0; those cards
  are drawn uniformly.

## [1.7.5.2] - 2026-10-14

### Added

- Document successful testing on a rooted physical Android phone, including
  Wi-Fi ADB, with USB, wireless pairing, and USB-assisted TCP connection steps.
- Keep a device selector beside Refresh, remember the selection automatically,
  and discover LDPlayer 9 alongside MuMu when their ADB ports overlap.
- Run separate game servers and accounts on multiple emulators concurrently,
  with independent routing, traffic history, and Android restoration.
- Add a separate control-panel listener for home Wi-Fi access, with private
  IPv4 client checks and the panel's existing origin and CSRF protection.

### Changed

- Apply Local and Official modes only to the selected emulator; Stop all
  restores all managed emulators and stops their servers.
- Prevent a local account from running on two emulators at once and show which
  emulator is using it in the account list.
- Reuse prepared game data when switching emulators or accounts, while checking
  each installed game before enabling Local mode.

### Fixed

- Keep automatic updates from 1.7.5.1 compatible with the new Wi-Fi panel
  setting, and let replacement launchers validate future release options.
- Restart the previous panel when update preparation fails before replacement.
- Label Android hosts overlays correctly for SELinux before mounting them, so
  rooted physical phones can resolve the game's local endpoints.
- Keep process ownership, account credentials, and session invalidation scoped
  to each device, including aliases for the same Android instance.
- Resume pending Android restoration when an unselected device reconnects.
- Offer completion of legacy update installations without hiding the action
  during automatic update discovery.
- Clean obsolete update downloads, installers, and older backups after a
  successful update while retaining the latest recovery backups and limiting
  updater log size.

## [1.7.5.1] - 2026-10-01

### Changed

- Show update availability and download progress in the sidebar and mobile
  control panel, with installation actions disabled during restart.
- Require confirmation for every program update, including compatibility-only
  updates.

### Fixed

- Detach the Windows update installer so it survives the launcher shutdown.
- Replace installed program files at the installation root while preserving
  local settings, accounts, and compatibility with legacy update selections.
- Restore program files and accounts when the updated panel fails to start,
  and retain installer diagnostics for troubleshooting.
- Wait for a different launcher process serving the expected version before
  reloading the control panel after an update.

## [1.7.5.0] - 2026-09-30

### Changed

- Update the client compatibility profile, protocol schemas, image extraction
  plans, and patch metadata for Pokémon TCG Pocket 1.7.5.
- Resolve master data and images from a validated local generation instead of
  requiring paths in the bundled configuration.
- Remove older completed data generations after a new generation is validated.
- Keep image import receipts reusable across profile JSON field-order changes.

### Fixed

- Inspect native libraries inside installed APKs when Android has not extracted
  them yet, preserving compatibility hash validation before preparation.
- Accept event booster SKUs without an expansion in the 1.7.5 master data while
  continuing to reject unknown expansion and SKU references.

## [1.7.2.2] - 2026-09-26

### Added

- Import game images and master data from the installed game on first launch,
  with progress, resumable preparation, and validated local generations.
- Download signed program updates and install them after confirmation, with
  startup validation and rollback if the new version fails.
- Package precompiled Rust extraction tools and compatibility profiles instead
  of distributing the game's artwork and tables.

### Changed

- Open the control panel before data preparation and restore validated data
  without requiring an emulator connection.
- Support compatible 64-bit x86-64 and ARM64 Android systems, with device
  selection when several emulators are connected.
- Update installation, usage, troubleshooting, configuration, and development
  guides for local preparation and integrated updates.

### Fixed

- Preserve binary data streams through root shells on LDPlayer and make
  Android setup and deferred restoration more resilient.

## [1.7.2.1] - 2026-09-21

### Added

- Master-data-driven tutorial routes, including route-specific card packs,
  decks, feed cards, rewards, and persistent route selection.

### Fixed

- Install the local certificate in the Conscrypt APEX and Android app mount
  namespaces used by Android 14 and newer, while retaining the legacy trust
  store for older emulators.
- Deduplicate multiple ADB transports that identify the same running emulator,
  including recent MuMu releases without `ro.serialno`.

## [1.7.2.0] - 2026-09-14

This is the first public release of PTCGP Private Server.

### Added

- Local Player API emulation for the 1.7.2 client profile.
- Persistent multi-profile administration, inventory editing, pack rules,
  traffic inspection, and operation logs.
- Windows control panel with system-tray actions.
- English and French control-panel translations, with English as the
  default for new installations and localized catalog names in administration.
- Emulator-independent handling for native libraries stored inside split
  APKs and root-only Android certificate destinations.
- Curated runtime master data and artwork required by the local
  server.
- Synthetic test fixtures that do not contain player or account data.
- Automated CI and Windows release packaging.

### Changed

- Reduced routine emulator monitoring to `get-state` and `pidof` every ten
  seconds, while retaining complete checks at startup and after control actions.
- Generalized the fallback ADB tunnel for rooted Android emulators whose
  `iptables` build does not support owner-scoped rules.
- Refined the appearance settings and removed the named PTCGP theme presets.
- Prefer source execution from `start-server.cmd` when a development checkout
  is present, while published installations continue to use bundled binaries.
- Install frontend dependencies automatically when a source checkout needs to
  rebuild the embedded control panel.
- Updated gRPC and its transitive dependencies to patched versions.

### Fixed

- Reuse the most recently authorized local profile when a newly observed device
  logs in instead of creating an unnecessary account.
- Preserve Android setup and rollback across emulator-specific package layouts
  and unprivileged ADB daemon configurations.
- Prevent published Windows installations from trying to rebuild the embedded
  frontend with `npm` when source files are not included.

### Security

- Services bind to the loopback interface by default.
- Runtime databases, certificates, captures, binaries, and personal data are
  excluded from version control.
- Publication checks reject private files, oversized files, personal paths,
  and paths that are not portable to default Windows Git checkouts.
