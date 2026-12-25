//! Changes to the game's method tables and engine calls.
//!
//! `patch_slot` replaces a method in a class's method table, and
//! `patch_engine_call` a function of the Unity engine the game calls; both
//! are data. The game's code itself is never changed: on a real phone, a
//! changed code page makes the game crash a few seconds later, whatever the
//! change (emulators, which translate the code, do not show it).
//!
//! Stubs should branch to the game's original code rather than call it, so a
//! managed exception thrown there never unwinds through a module.

use alloc::string::String;
use alloc::vec::Vec;
use core::ffi::c_char;

use crate::il2cpp::{self, Method, Ptr};
use crate::sys;

type Result<T> = core::result::Result<T, String>;

/// Points the class's method table entry for `method` at `stub`, after
/// storing the code the entry held in `original` (the entry may be used as
/// soon as it changes).
pub fn patch_slot(klass: Ptr, method: Method, stub: usize, original: *mut usize) -> Result<()> {
    // The table is filled when the class is set up, at its first use: the
    // battle classes are not used before the first battle.
    il2cpp::setup_class(klass);
    let info = method.info as usize;
    // Method tables follow the class header; 16 KiB covers far more entries
    // than these classes have.
    for offset in (0..0x4000usize).step_by(8) {
        let entry = (klass as usize + offset) as *mut usize;
        unsafe {
            if *entry.add(1) != info || *entry == 0 {
                continue;
            }
            if *entry == stub {
                return Err(String::from("already installed"));
            }
            *original = *entry;
            *entry = stub;
            return Ok(());
        }
    }
    // Diagnostics: where the method's code and description appear.
    let code = method.code() as usize;
    let (mut codes, mut infos) = (Vec::new(), Vec::new());
    for offset in (0..0x4000usize).step_by(8) {
        let value = unsafe { *((klass as usize + offset) as *const usize) };
        if value == code && codes.len() < 4 {
            codes.push(offset);
        }
        if value == info && infos.len() < 4 {
            infos.push(offset);
        }
    }
    Err(alloc::format!("no method table entry for {} (code at {:x?}, method at {:x?})", il2cpp::class_name(klass), codes, infos))
}

/// Points an engine call of the game at `stub`, after storing the engine's
/// function in `original`. `method` is the managed method that makes the
/// call (such as `Time.get_timeScale`) and `name` the call's full name,
/// ending with a NUL byte.
///
/// Such a method looks the engine's function up at its first call and keeps
/// it in a variable of its own: that variable is changed. Call the method
/// once before, so it is filled.
pub fn patch_engine_call(method: Method, name: &'static [u8], stub: usize, original: *mut usize) -> Result<()> {
    if name.last() != Some(&0) {
        return Err(String::from("invalid engine call name"));
    }
    let resolve = unsafe {
        let library = sys::dlopen(b"libil2cpp.so\0".as_ptr() as *const c_char, sys::RTLD_NOW | sys::RTLD_NOLOAD);
        if library.is_null() {
            return Err(String::from("libil2cpp.so is not loaded"));
        }
        sys::dlsym(library, b"il2cpp_resolve_icall\0".as_ptr() as *const c_char)
    };
    if resolve.is_null() {
        return Err(String::from("missing IL2CPP export il2cpp_resolve_icall"));
    }
    let resolve: unsafe extern "C" fn(*const c_char) -> usize = unsafe { core::mem::transmute(resolve) };
    let engine = unsafe { resolve(name.as_ptr() as *const c_char) };
    if engine == 0 {
        return Err(String::from("the engine does not have this call"));
    }
    let code = method.code() as usize;
    if code == 0 || code % 4 != 0 {
        return Err(String::from("the method has no code"));
    }
    let instructions: Vec<u32> = (0..ENGINE_CALL_CODE).map(|i| unsafe { *((code + i * 4) as *const u32) }).collect();
    for variable in loaded_variables(&instructions, code) {
        let variable = variable as *mut usize;
        unsafe {
            if *variable == stub {
                return Err(String::from("already installed"));
            }
            if *variable == engine {
                *original = engine;
                *variable = stub;
                return Ok(());
            }
        }
    }
    Err(String::from("the method does not keep the engine's function"))
}

/// Instructions read of a method that makes an engine call: the function is
/// loaded in the first ones, and the shortest of these methods has ten.
const ENGINE_CALL_CODE: usize = 10;

/// The addresses of the 8-byte variables that `code`, placed at `address`,
/// loads with an ADRP and an LDR of the same register.
fn loaded_variables(code: &[u32], address: usize) -> Vec<usize> {
    let mut pages = [None; 32];
    let mut found = Vec::new();
    for (index, &word) in code.iter().enumerate() {
        let target = (word & 31) as usize;
        if word & 0x9f00_0000 == 0x9000_0000 {
            // ADRP Xd, page: a signed 21-bit count of 4 KiB pages.
            let pages_away = ((word >> 5 & 0x7ffff) << 2 | word >> 29 & 3) as i32;
            let pages_away = ((pages_away << 11) >> 11) as isize;
            let here = (address + index * 4) & !0xfff;
            pages[target] = Some(here.wrapping_add_signed(pages_away << 12));
        } else if word & 0xffc0_0000 == 0xf940_0000 {
            // LDR Xt, [Xn, #offset]: an unsigned 12-bit count of 8 bytes.
            if let Some(page) = pages[(word >> 5 & 31) as usize] {
                found.push(page + ((word >> 10 & 0xfff) as usize) * 8);
            }
            pages[target] = None;
        }
    }
    found
}
