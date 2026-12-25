//! Game speed (game modification "gameSpeed"), in local mode only.
//!
//! The game follows Unity's time scale and sets it itself in places: battles
//! with their own speed button, pack openings when fast-forwarded, slow
//! motion in some scenes. Its two engine calls, `Time.get_timeScale` and
//! `Time.set_timeScale`, go through this module: the engine gets the game's
//! value multiplied by the chosen speed, and the game reads back the value
//! it set. What does not follow the time scale (sound, network, loading,
//! scrolling, the real time limits of a battle) keeps its pace.
//!
//! The speed is the Android system property `debug.ptcgp.speed`, which the
//! server sets. It is read several times a second, so a change applies to
//! the running game at once.

#![no_std]

extern crate alloc;
#[macro_use]
extern crate ptcgp_runtime;

use core::ptr::addr_of_mut;

use ptcgp_runtime::{game_loop, il2cpp, patch, sys};

ptcgp_runtime::game_module!(b"PtcgpSpeed\0", ready);

const PROPERTY: &[u8] = b"debug.ptcgp.speed\0";
/// Frames between two reads of the property.
const READ_EVERY: u32 = 15;
/// The engine refuses a larger time scale.
const MAX_SCALE: f32 = 100.0;

struct State {
    /// The engine's own functions.
    get: usize,
    set: usize,
    /// The time scale as the game set it.
    scale: f32,
    /// What it is multiplied by.
    speed: f32,
    frame: u32,
}

// Only used on the game's main thread, as the engine's time is.
static mut STATE: State = State { get: 0, set: 0, scale: 1.0, speed: 1.0, frame: 0 };

fn state() -> &'static mut State {
    unsafe { &mut *addr_of_mut!(STATE) }
}

/// Gives the engine the game's time scale at the chosen speed.
fn update_engine() {
    let s = state();
    if s.set != 0 {
        let set: extern "C" fn(f32) = unsafe { core::mem::transmute(s.set) };
        set((s.scale * s.speed).min(MAX_SCALE));
    }
}

/// The game reads the time scale.
extern "C" fn get_time_scale() -> f32 {
    state().scale
}

/// The game sets the time scale.
extern "C" fn set_time_scale(scale: f32) {
    state().scale = scale;
    update_engine();
}

/// The speed chosen on the panel; anything unreadable is the normal speed.
fn chosen_speed() -> f32 {
    match sys::property(PROPERTY).trim().parse::<f32>() {
        Ok(speed) if speed.is_finite() && speed >= 1.0 => speed.min(MAX_SCALE),
        _ => 1.0,
    }
}

fn frame() {
    let s = state();
    s.frame = s.frame.wrapping_add(1);
    if s.frame % READ_EVERY != 0 {
        return;
    }
    let speed = chosen_speed();
    if speed != s.speed {
        s.speed = speed;
        update_engine();
        info!("game speed x{}", speed);
    }
}

fn install() -> Result<(), alloc::string::String> {
    let time = il2cpp::class("UnityEngine.CoreModule", "UnityEngine.Time").ok_or("UnityEngine.Time not found")?;
    let get = il2cpp::method(time, "get_timeScale", &[]).ok_or("Time.get_timeScale not found")?;
    let set = il2cpp::method(time, "set_timeScale", &["System.Single"]).ok_or("Time.set_timeScale not found")?;
    let s = state();
    // Both methods look the engine's function up at their first call.
    unsafe {
        s.scale = ptcgp_runtime::call!(get, fn() -> f32,);
        ptcgp_runtime::call!(set, fn(f32) -> (), s.scale);
    }
    // The setter first: until the getter follows, the game still reads its
    // own value, the speed being 1.
    patch::patch_engine_call(set, b"UnityEngine.Time::set_timeScale(System.Single)\0", set_time_scale as *const () as usize, &mut s.set)?;
    patch::patch_engine_call(get, b"UnityEngine.Time::get_timeScale()\0", get_time_scale as *const () as usize, &mut s.get)?;
    if !game_loop::every_frame(frame) {
        return Err("no access to the game's frames".into());
    }
    Ok(())
}

fn ready() {
    match install() {
        Ok(()) => info!("game speed ready (the game's own scale is {})", state().scale),
        Err(e) => error!("game speed unavailable with this game version: {}", e),
    }
}
