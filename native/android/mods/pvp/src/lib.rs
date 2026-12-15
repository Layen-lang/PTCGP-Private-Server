//! Local PvP engine host.
//!
//! Loaded in local mode (see ../../README.md). Every frame, on the game's
//! main thread, it exchanges frames with the local server and drives the
//! game's own `LocalBattleServer` for the battles assigned to this device.

#![no_std]

extern crate alloc;
#[macro_use]
extern crate ptcgp_runtime;

pub use ptcgp_runtime::{call, il2cpp, sys};

pub mod engine;
pub mod net;
pub mod wire;

use core::ptr::addr_of_mut;

ptcgp_runtime::game_module!(b"PtcgpPvp\0", start);

static mut HOST: Option<engine::Host> = None;

fn start() {
    if ptcgp_runtime::game_loop::every_frame(tick) {
        info!("engine host ready");
    } else {
        error!("cannot schedule the engine host on the game loop");
    }
}

/// Runs once per frame on the game's main thread.
fn tick() {
    let host = unsafe { &mut *addr_of_mut!(HOST) };
    if host.is_none() {
        *host = engine::Host::new();
    }
    if let Some(host) = host.as_mut() {
        host.tick();
    }
}
