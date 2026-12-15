//! What every game module shares: bionic bindings (`sys`), IL2CPP access
//! (`il2cpp`), the game's main loop (`game_loop`), code and method table
//! patches (`patch`) and a protobuf wire codec (`pb`).
//!
//! A module is a `cdylib` that calls `game_module!` once with its log tag
//! and the function to run on the game's main thread once the game is up.
//! The runtime also provides each module's allocator and panic handler.

#![no_std]
// Its functions take the game's object pointers by design: they are only
// valid inside the game, which owns them.
#![allow(clippy::not_unsafe_ptr_arg_deref)]

#[doc(hidden)]
pub extern crate alloc;

#[macro_use]
pub mod sys;
pub mod game_loop;
pub mod il2cpp;
pub mod patch;
pub mod pb;

#[global_allocator]
static ALLOCATOR: sys::Malloc = sys::Malloc;

#[panic_handler]
fn panic(info: &core::panic::PanicInfo) -> ! {
    sys::log(sys::ANDROID_LOG_ERROR, &alloc::format!("panic: {}", info));
    unsafe { sys::abort() }
}

// The prebuilt `core` keeps unwinding references even with panic=abort.
// Bionic exports neither symbol, so they are defined here; neither is ever
// reached because panics abort.
#[no_mangle]
pub extern "C" fn rust_eh_personality() {}

#[no_mangle]
pub extern "C" fn _Unwind_Resume() -> ! {
    unsafe { sys::abort() }
}

/// Declares a game module: when the game loads its library, `$tag` (a
/// NUL-terminated byte string) becomes its Android log tag and `$ready`
/// runs once on the game's main thread, as soon as IL2CPP and the game loop
/// are up (see `game_loop::when_ready`).
#[macro_export]
macro_rules! game_module {
    ($tag:expr, $ready:path) => {
        #[used]
        #[link_section = ".init_array"]
        static __PTCGP_MODULE_INIT: extern "C" fn() = {
            extern "C" fn init() {
                $crate::sys::set_log_tag($tag);
                $crate::game_loop::when_ready($ready);
            }
            init
        };
    };
}
