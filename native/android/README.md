# Game code

ARM64 libraries that run inside the game on the emulator. They change how
the game behaves; modifications of the game's files (themes, boosters,
cards) are built on the PC instead, by `native/importer/src/gamemods`.

```
android/
  Cargo.toml    workspace
  build.ps1     builds everything below into internal/nativemods/lib
  stub.rs       link-time stand-in for the device's libraries
  runtime/      shared by all: bionic, IL2CPP, game loop, patches, protobuf
  loader/       stands in place of the game's Yaha library, loads the modules
  mods/
    pvp/        local PvP engine host (local mode)
    auto/       versus auto-battle (game modification "autoBattle")
    darkmode/   screens of game modification "darkMode" out of reach of
                its game files (transition window, backdrops)
    speed/      the game's time scale (game modification "gameSpeed")
```

## How it reaches the game

The game loads its Yaha HTTP library when it first goes online, once the
start-up screen is over (about six seconds after it appears). When a device
needs any module, the server (`internal/control/game_code.go`) puts the
loader under that library's name and keeps the real library next to it as
`libptcgp_yaha.so`, which the loader depends on: the game still finds every
Yaha export. Each module sits beside them as `libptcgp_mod_<name>.so`, and
the loader loads all of them. Without any module, the real library keeps
its own name and nothing else is installed.

The loader also clears the game's tamper report (`Fave/InsightV1`, sent
after login with its checks disguised as energy type names): every check
reads clear except the emulator one, which any emulator player sends.

A device needs:

- `pvp` in local mode;
- the module of every applied modification that has one (code
  modifications, and dark mode), in local and official mode alike.

Files are replaced by renaming, so a running game keeps what it loaded; a
change applies when the game starts again.

## Building

```powershell
rustup target add aarch64-linux-android
./native/android/build.ps1
```

No Android NDK is needed. Every folder under `mods/` is built and embedded
in `ptcgp-server.exe`, so removing a folder removes its module.

## Adding a module

1. Create `mods/<name>/Cargo.toml`:

   ```toml
   [package]
   name = "ptcgp-mod-<name>"
   version.workspace = true
   edition.workspace = true

   [lib]
   name = "ptcgp_mod_<name>"
   crate-type = ["cdylib"]
   path = "src/lib.rs"

   [dependencies]
   ptcgp-runtime.workspace = true
   ```

   and add `"mods/<name>"` to the workspace members in `Cargo.toml`.

2. Write `mods/<name>/src/lib.rs`. `game_module!` names the module's lines
   in the Android log and runs a function once on the game's main thread,
   when IL2CPP and the game loop are up:

   ```rust
   #![no_std]

   extern crate alloc;
   #[macro_use]
   extern crate ptcgp_runtime;

   use ptcgp_runtime::il2cpp;

   ptcgp_runtime::game_module!(b"PtcgpExample\0", start);

   fn start() {
       match il2cpp::class("Assembly-CSharp", "Takasho.SomeClass") {
           Some(_) => info!("found the class"),
           None => warn!("class not found"),
       }
       // To run code at every frame:
       // ptcgp_runtime::game_loop::every_frame(frame);
   }
   ```

   The runtime also provides `patch::patch_slot` (replace a method in a
   class's method table, see `mods/auto/src/hooks.rs`) and
   `patch::patch_engine_call` (replace a function of the Unity engine the
   game calls, see `mods/speed/src/lib.rs`). The game's code itself is never
   changed: a real phone does not allow it.

3. Register it on the server:

   - a name in `internal/nativemods/nativemods.go`;
   - for a game modification the user turns on: an entry in
     `internal/gamemods.Catalog` with `Native: true` and `Module: <name>`,
     then its card and texts in `desktop/src/ui/pages/game_mods.rs` and
     `desktop/locales`;
   - for a module tied to a mode instead, like `pvp`: a case in
     `gameModules` in `internal/control/game_code.go`.

4. Build, start the app, apply the modification, launch the game through the
   app, and read the module's lines with
   `adb logcat -s PtcgpLoader PtcgpExample`.
