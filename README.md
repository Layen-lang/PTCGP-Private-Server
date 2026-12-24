<div align="center">

# PTCGP Private Server

**Pokémon TCG Pocket on your own PC: your profiles, your collection, your packs.**

[![Latest release](https://img.shields.io/github/v/release/Layen-lang/PTCGP-Private-Server?display_name=tag&label=release)](https://github.com/Layen-lang/PTCGP-Private-Server/releases/latest)
![Game version 1.8.1](https://img.shields.io/badge/game-1.8.1-00BEE6)
![Windows 10 or later](https://img.shields.io/badge/Windows-10%2B-0078D4)
[![MIT License](https://img.shields.io/badge/license-MIT-green)](LICENSE)

[**Download**](https://github.com/Layen-lang/PTCGP-Private-Server/releases/latest)
· [Installation](docs/INSTALLATION.md)
· [User guide](docs/USAGE.md)
· [Troubleshooting](docs/TROUBLESHOOTING.md)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/pack-studio-dark.png">
  <img src="docs/assets/screenshots/pack-studio-light.png" alt="The Pack Studio page of PTCGP Private Server, with an example of the cards a pack would give">
</picture>

</div>

PTCGP Private Server is a Windows app that runs the game against a server on
your computer. Local profiles are separate from your official account, and you
can switch back to the official servers at any time.

> [!IMPORTANT]
> This is an unofficial project for advanced users: it needs a **rooted**
> Android emulator or phone. It is not affiliated with Nintendo, The Pokémon
> Company, Creatures Inc., or DeNA.

## What you can do

| Page | What it is for |
| --- | --- |
| **Accounts** | Create as many local profiles as you like and edit their level, resources, cards, emblems and cosmetics. |
| **Pack Studio** | Keep the game's odds, or decide what packs give: five chosen cards, a kind of pack, a rarity, or your own mix. |
| **Wonder Pick** | Pick from your other accounts, friends and simulated players. Choose the card you win or compose your own picks. |
| **Versus** | Battle between your devices in random, private, ranked and event matches, or alone against bots in ranked. |
| **Game Mods** | Open more than 10 packs at once, turn on a dark mode, let the game play versus battles, or replace its battle AI. |
| **Traffic** and **Logs** | Follow the sanitized exchanges between the game and the server, and what the app does. |

You can also play on several devices at the same time, each with its own
profile, over USB or Wi-Fi.

## Requirements

- Windows 10 or later.
- Pokémon TCG Pocket **1.8.1**, installed by you. Game data updates are
  followed automatically.
- A 64-bit Android emulator or ARM64 phone with **root**, ADB, `adb reverse`
  and writable system mounts. Developer options alone are not enough.
- `adb.exe` in your `PATH`.

The [installation guide](docs/INSTALLATION.md) explains how to check each point
and how to [connect a phone](docs/INSTALLATION.md#physical-android-phone-usb-or-wi-fi).

## Get started

1. Download and run `PTCGPPrivateServer-win-Setup.exe` from the
   [latest release](https://github.com/Layen-lang/PTCGP-Private-Server/releases/latest).
   It does not need administrator rights.
2. Start your emulator or connect your phone, and check that `adb devices`
   lists it as `device`.
3. Open **PTCGP Private Server** and let it import the data of your installed
   game. This happens once.
4. Select **Local** and wait for **Private server active**.
5. In **Accounts**, create a profile and select **Open account**. The game
   starts on it.
6. When you finish, select **Official** to go back to the official servers, or
   **Stop all** to restore every device and close the local tools.

<p align="center">
  <img src="docs/assets/screenshots/game-local-collection.png" alt="The card collection of a local profile in the game" width="280">
</p>

The app updates itself: when a new version is ready, select **Update and
restart** at the bottom of the sidebar. Your profiles and settings are kept.

## Stay safe

> [!CAUTION]
> Local mode temporarily changes Android routing, installs a local certificate
> authority, and patches one game library after checking it. Always select
> **Official** before you sign in to an official account.

- Never expose ports `443`, `8080`, `8081`, or those of additional devices to
  your network or the Internet.
- Local battles only pair your own devices. They never reach official players.
- Profiles, certificates and imported game data stay on your computer, in
  `data/` and `certs/`. Git ignores both folders: keep them private.

## Documentation

| Guide | Contents |
| --- | --- |
| [Installation](docs/INSTALLATION.md) | Releases, phones, emulators and several devices |
| [User guide](docs/USAGE.md) | Every page of the app, daily use and backups |
| [Troubleshooting](docs/TROUBLESHOOTING.md) | Startup, ADB, root, ports and recovery |
| [Preparation and updates](docs/LOCAL-DATA-UPDATES.md) | First launch, game data and app updates |
| [Configuration](docs/CONFIGURATION.md) | Settings, environment variables and command line |
| [Architecture](docs/ARCHITECTURE.md) | Components, ports and data flow |
| [Development](docs/DEVELOPMENT.md) | Build from source, test and release |

See also the [full index](docs/README.md), the [changelog](CHANGELOG.md),
[Contributing](CONTRIBUTING.md) and [Security](SECURITY.md).

## License

The project's own code is under the [MIT License](LICENSE). Pokémon names,
artwork and game data belong to their respective owners and are not covered by
it; see [NOTICE.md](NOTICE.md).
