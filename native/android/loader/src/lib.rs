//! Module loader.
//!
//! The server installs this library in place of the game's Yaha HTTP
//! library and keeps the real Yaha library next to it as
//! `libptcgp_yaha.so`, its dependency: the game still finds every `yaha_*`
//! export through it. When the game loads it, it loads every game module
//! the server put next to it (`libptcgp_mod_<name>.so`), on a thread of its
//! own so the game's loading is not held up. It also clears the game's
//! tamper report (see `report`).

#![no_std]

extern crate alloc;
#[macro_use]
extern crate ptcgp_runtime;

use alloc::string::String;
use alloc::vec::Vec;
use core::ffi::{c_char, c_void, CStr};
use core::ptr::null_mut;

use ptcgp_runtime::{game_loop, sys};

mod report;

const PREFIX: &str = "libptcgp_mod_";
const SUFFIX: &str = ".so";

#[used]
#[link_section = ".init_array"]
static INIT: extern "C" fn() = init;

extern "C" fn init() {
    sys::set_log_tag(b"PtcgpLoader\0");
    game_loop::when_ready(report::install);
    let mut thread = 0usize;
    unsafe {
        if sys::pthread_create(&mut thread, core::ptr::null(), load_modules, null_mut()) == 0 {
            sys::pthread_detach(thread);
        }
    }
}

extern "C" fn load_modules(_: *mut c_void) -> *mut c_void {
    let Some(folder) = own_folder() else {
        error!("cannot find the game library folder");
        return null_mut();
    };
    let mut names = modules_in(&folder);
    names.sort();
    for name in names {
        let path = alloc::format!("{}/{}\0", folder, name);
        let handle = unsafe { sys::dlopen(path.as_ptr() as *const c_char, sys::RTLD_NOW) };
        if handle.is_null() {
            let reason = unsafe { sys::dlerror() };
            let reason = if reason.is_null() { String::new() } else { unsafe { CStr::from_ptr(reason) }.to_string_lossy().into() };
            error!("{} not loaded: {}", name, reason);
        } else {
            info!("{} loaded", name);
        }
    }
    null_mut()
}

/// The folder this library was loaded from: the game's library folder.
fn own_folder() -> Option<String> {
    let mut info = sys::DlInfo { fname: null_mut::<c_char>(), fbase: null_mut(), sname: null_mut::<c_char>(), saddr: null_mut() };
    if unsafe { sys::dladdr(init as *const c_void, &mut info) } == 0 || info.fname.is_null() {
        return None;
    }
    let path = unsafe { CStr::from_ptr(info.fname) }.to_str().ok()?;
    let (folder, _) = path.rsplit_once('/')?;
    Some(String::from(folder))
}

/// The module files in `folder`.
fn modules_in(folder: &str) -> Vec<String> {
    let mut names = Vec::new();
    let path = alloc::format!("{}\0", folder);
    let dir = unsafe { sys::opendir(path.as_ptr() as *const c_char) };
    if dir.is_null() {
        error!("cannot list {}", folder);
        return names;
    }
    loop {
        let entry = unsafe { sys::readdir(dir) };
        if entry.is_null() {
            break;
        }
        let name = unsafe { CStr::from_ptr((*entry).name.as_ptr()) }.to_string_lossy();
        if name.starts_with(PREFIX) && name.ends_with(SUFFIX) {
            names.push(name.into());
        }
    }
    unsafe { sys::closedir(dir) };
    names
}
