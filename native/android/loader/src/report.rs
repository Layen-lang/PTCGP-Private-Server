//! The game's tamper report.
//!
//! After login the game sends `Fave/InsightV1`, a tamper report disguised
//! with energy type names (built by `TakashoFaveService.Insight`, fed by
//! `Foundation.Rainbow.Runtime.Rainbow`). Each module changes the game, so
//! the loader, present whenever a module is, reports every check clear
//! except the emulator one, which any emulator player sends.
//!
//! `Insight(bool debugger, bool emulator, bool frida, bool jailbreakAndRooted,
//! bool modifyBinary, bool modifyFirePoint, bool modifyFunction,
//! bool vspaceApp, bool modifyMemory, string nickname)`: `this` in x0, the
//! first seven flags in w1-w7, the next two in the first two stack slots.

use core::arch::global_asm;
use core::ptr::addr_of_mut;

use ptcgp_runtime::{il2cpp, patch};

static mut ORIGINAL_INSIGHT: usize = 0;

global_asm!(
    ".text",
    ".balign 4",
    ".hidden ptcgp_report_stub",
    ".globl ptcgp_report_stub",
    "ptcgp_report_stub:",
    // Every flag but the emulator one (w2) is cleared.
    "mov w1, wzr",
    "mov w3, wzr",
    "mov w4, wzr",
    "mov w5, wzr",
    "mov w6, wzr",
    "mov w7, wzr",
    "str xzr, [sp]",
    "str xzr, [sp, #8]",
    "adrp x16, {original}",
    "ldr x16, [x16, :lo12:{original}]",
    "br x16",
    original = sym ORIGINAL_INSIGHT,
);

extern "C" {
    fn ptcgp_report_stub();
}

/// Routes the report through the stub. Runs on the game's main thread.
pub fn install() {
    let Some(klass) = il2cpp::class_any("Lettuce.Takasho.Impl.Service.TakashoFaveService") else {
        error!("tamper report not cleaned: no report service");
        return;
    };
    let Some(method) = il2cpp::method_with_count(klass, "Insight", 10, &[]) else {
        error!("tamper report not cleaned: no Insight method");
        return;
    };
    match patch::patch_slot(klass, method, ptcgp_report_stub as *const () as usize, addr_of_mut!(ORIGINAL_INSIGHT)) {
        Ok(()) => info!("tamper report cleaned"),
        Err(e) => error!("tamper report not cleaned: {}", e),
    }
}
