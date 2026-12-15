# Game code libraries

`native/android/build.ps1` writes the Android libraries the game loads here:
`libptcgp_loader.so` and one `libptcgp_mod_<name>.so` per module under
`native/android/mods`. The server embeds them (package `nativemods`) and
installs them on devices. They are build products and are not committed.
Without them, local mode works without local PvP and code modifications
such as the versus auto-battle have no effect.
