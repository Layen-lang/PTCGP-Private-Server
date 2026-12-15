//! Versus auto-battle (game modification "autoBattle").
//!
//! Loaded in local and official mode alike when the modification is on (see
//! ../../README.md). Once the game is up, it joins the game on the main
//! thread (see `hooks`); the Auto button of versus battles then plays with
//! the game's own battle AI (see `game`).

#![no_std]

extern crate alloc;
#[macro_use]
extern crate ptcgp_runtime;

pub use ptcgp_runtime::{il2cpp, pb, sys};

mod game;
mod hidden;
mod hooks;
mod schema;

ptcgp_runtime::game_module!(b"PtcgpAuto\0", hooks::install);
