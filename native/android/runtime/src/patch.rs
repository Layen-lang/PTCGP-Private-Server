//! Changes to the game's method tables.
//!
//! `patch_slot` replaces a method in a class's method table, which is data.
//! The game's code itself is never changed: on a real phone, a changed code
//! page makes the game crash a few seconds later, whatever the change
//! (emulators, which translate the code, do not show it).
//!
//! Stubs should branch to the game's original code rather than call it, so a
//! managed exception thrown there never unwinds through a module.

use alloc::string::String;
use alloc::vec::Vec;

use crate::il2cpp::{self, Method, Ptr};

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
