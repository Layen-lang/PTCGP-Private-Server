//! Changes to the game's code and method tables.
//!
//! - `patch_slot` replaces a method in a class's method table, which is data.
//! - `patch_entry` detours a method's entry: its first four instructions are
//!   moved to a trampoline, after checking that none depends on its address.
//!
//! Stubs should branch to the game's original code rather than call it, so a
//! managed exception thrown there never unwinds through a module.

use alloc::string::String;
use alloc::vec::Vec;
use core::arch::asm;
use core::ffi::c_void;
use core::ptr::null_mut;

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

fn pc_relative(ins: u32) -> bool {
    (ins & 0x1f00_0000) == 0x1000_0000 // adr, adrp
        || (ins & 0x7c00_0000) == 0x1400_0000 // b, bl
        || (ins & 0xff00_0010) == 0x5400_0000 // b.cond
        || (ins & 0x7e00_0000) == 0x3400_0000 // cbz, cbnz
        || (ins & 0x7e00_0000) == 0x3600_0000 // tbz, tbnz
        || (ins & 0x3b00_0000) == 0x1800_0000 // ldr literal
}

/// `ldr x16, #8; br x16; .quad target`
fn jump(target: usize) -> [u32; 4] {
    [0x5800_0050, 0xd61f_0200, target as u32, (target >> 32) as u32]
}

fn flush(start: usize, len: usize) {
    unsafe {
        let ctr: u64;
        asm!("mrs {}, ctr_el0", out(reg) ctr);
        let dline = 4usize << ((ctr >> 16) & 0xf);
        let iline = 4usize << (ctr & 0xf);
        let end = start + len;
        let mut a = start & !(dline - 1);
        while a < end {
            asm!("dc cvau, {}", in(reg) a);
            a += dline;
        }
        asm!("dsb ish");
        let mut a = start & !(iline - 1);
        while a < end {
            asm!("ic ivau, {}", in(reg) a);
            a += iline;
        }
        asm!("dsb ish", "isb");
    }
}

/// Detours the entry of `ctor` to `stub`, which ends by jumping to the
/// trampoline stored in `trampoline` before the detour goes live: it runs
/// the moved instructions and continues after them.
pub fn patch_entry(ctor: Method, stub: usize, trampoline: *mut usize) -> Result<()> {
    let entry = ctor.code() as usize;
    let original: [u32; 4] = unsafe { core::ptr::read(entry as *const [u32; 4]) };
    if original == jump(stub) {
        return Err(String::from("already installed"));
    }
    if let Some(ins) = original.iter().find(|i| pc_relative(**i)) {
        return Err(alloc::format!("unsupported constructor start ({:08x})", ins));
    }
    unsafe {
        let page = sys::mmap(null_mut(), 4096, sys::PROT_READ | sys::PROT_WRITE, sys::MAP_PRIVATE | sys::MAP_ANONYMOUS, -1, 0);
        if page.is_null() || page as isize == -1 {
            return Err(String::from("no memory for the trampoline"));
        }
        let code = page as *mut u32;
        core::ptr::copy_nonoverlapping(original.as_ptr(), code, 4);
        core::ptr::copy_nonoverlapping(jump(entry + 16).as_ptr(), code.add(4), 4);
        if sys::mprotect(page, 4096, sys::PROT_READ | sys::PROT_EXEC) != 0 {
            return Err(alloc::format!("trampoline protection failed ({})", sys::errno()));
        }
        flush(page as usize, 32);
        *trampoline = page as usize;

        let start = entry & !0xfff;
        let len = ((entry + 16 + 0xfff) & !0xfff) - start;
        if sys::mprotect(start as *mut c_void, len, sys::PROT_READ | sys::PROT_WRITE | sys::PROT_EXEC) != 0 {
            return Err(alloc::format!("code protection failed ({})", sys::errno()));
        }
        core::ptr::copy_nonoverlapping(jump(stub).as_ptr(), entry as *mut u32, 4);
        sys::mprotect(start as *mut c_void, len, sys::PROT_READ | sys::PROT_EXEC);
        flush(entry, 16);
    }
    Ok(())
}
