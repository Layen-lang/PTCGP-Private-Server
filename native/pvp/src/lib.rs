//! Local PvP engine host.
//!
//! The local server installs this library in place of the game's Yaha HTTP
//! library and keeps the real (patched) Yaha library as its dependency, so
//! the game still resolves every `yaha_*` export through it. When loaded, the
//! library waits for the IL2CPP runtime, then schedules a native-backed
//! `System.Action` on UniTask's Update loop. Every frame, on the game's main
//! thread, it exchanges frames with the local server and drives the game's
//! own `LocalBattleServer` for the battles assigned to this device.

#![no_std]

extern crate alloc;

#[macro_use]
pub mod sys;
pub mod il2cpp;
pub mod engine;
pub mod net;
pub mod wire;

use core::ffi::c_void;
use core::ptr::null_mut;

use il2cpp::{Method, Ptr};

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

/// UniTask's PlayerLoopTiming.Update.
const UPDATE_TIMING: i32 = 8;

struct Pump {
    action: Ptr,
    add_continuation: Method,
}

static mut PUMP: Option<Pump> = None;
static mut HOST: Option<engine::Host> = None;

#[used]
#[link_section = ".init_array"]
static INIT: extern "C" fn() = init;

extern "C" fn init() {
    let mut thread = 0usize;
    unsafe {
        if sys::pthread_create(&mut thread, core::ptr::null(), bootstrap, null_mut()) == 0 {
            sys::pthread_detach(thread);
        }
    }
}

/// Waits for IL2CPP and UniTask, then hands control to the main thread.
extern "C" fn bootstrap(_: *mut c_void) -> *mut c_void {
    for attempt in 0.. {
        unsafe { sys::usleep(if attempt == 0 { 500_000 } else { 1_000_000 }) };
        if !il2cpp::load() {
            continue;
        }
        il2cpp::attach_current_thread();
        let Some(helper) = il2cpp::class("UniTask", "Cysharp.Threading.Tasks.PlayerLoopHelper") else { continue };
        // The UniTask loop is ready once its continuation queues exist.
        match il2cpp::static_field(helper, "yielders") {
            Some(queues) if !queues.is_null() => {}
            _ => continue,
        }
        match start_pump(helper) {
            Some(pump) => {
                info!("engine host ready after {} attempt(s)", attempt + 1);
                unsafe {
                    PUMP = Some(pump);
                    post();
                }
                return null_mut();
            }
            None => {
                error!("cannot schedule the engine host on the game loop");
                return null_mut();
            }
        }
    }
    null_mut()
}

fn start_pump(helper: Ptr) -> Option<Pump> {
    let add_continuation = il2cpp::method(helper, "AddContinuation", &["", "System.Action"])?;
    let action_class = il2cpp::class("mscorlib", "System.Action")?;
    let delegate_class = il2cpp::class("mscorlib", "System.Delegate")?;
    let invoke_impl = il2cpp::field_offset(delegate_class, "invoke_impl")?;
    let method_code = il2cpp::field_offset(delegate_class, "method_code")?;
    let action = il2cpp::new_object(action_class);
    if action.is_null() {
        return None;
    }
    il2cpp::pin(action);
    // System.Action.Invoke jumps to invoke_impl(method_code, method).
    unsafe {
        il2cpp::write::<Ptr>(action, invoke_impl, tick as Ptr);
        il2cpp::write::<Ptr>(action, method_code, null_mut());
    }
    Some(Pump { action, add_continuation })
}

unsafe fn post() {
    if let Some(pump) = (*core::ptr::addr_of!(PUMP)).as_ref() {
        call!(pump.add_continuation, fn(i32, Ptr) -> (), UPDATE_TIMING, pump.action);
    }
}

/// Runs once per frame on the game's main thread.
extern "C" fn tick(_target: Ptr, _method: Ptr) {
    unsafe {
        let host = &mut *core::ptr::addr_of_mut!(HOST);
        if host.is_none() {
            *host = engine::Host::new();
        }
        if let Some(host) = host.as_mut() {
            host.tick();
        }
        post();
    }
}
