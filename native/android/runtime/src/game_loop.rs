//! The game's main thread, reached through UniTask's player loop: a
//! `System.Action` whose code is a native function is queued with
//! `PlayerLoopHelper.AddContinuation`, and the game runs it on its next
//! Update.

use core::ffi::c_void;
use core::ptr::{addr_of, addr_of_mut, null_mut};

use crate::il2cpp::{self, Method, Ptr};
use crate::sys;

/// UniTask's PlayerLoopTiming.Update.
const UPDATE_TIMING: i32 = 8;

struct Queue {
    add_continuation: Method,
    once: Ptr,
    frame: Ptr,
}

static mut QUEUE: Option<Queue> = None;
static mut READY: Option<fn()> = None;
static mut FRAME: Option<fn()> = None;

/// Waits on a thread of its own for IL2CPP and UniTask, then runs `ready`
/// once on the game's main thread. Called when a module loads.
pub fn when_ready(ready: fn()) {
    unsafe { *addr_of_mut!(READY) = Some(ready) };
    let mut thread = 0usize;
    unsafe {
        if sys::pthread_create(&mut thread, core::ptr::null(), wait, null_mut()) == 0 {
            sys::pthread_detach(thread);
        }
    }
}

/// Runs `frame` on the game's main thread at every frame from the next
/// one on. Call it from the main thread, `ready` for instance.
pub fn every_frame(frame: fn()) -> bool {
    unsafe {
        *addr_of_mut!(FRAME) = Some(frame);
        match (*addr_of!(QUEUE)).as_ref() {
            Some(queue) => post(queue.frame),
            None => false,
        }
    }
}

extern "C" fn wait(_: *mut c_void) -> *mut c_void {
    for attempt in 0.. {
        unsafe { sys::usleep(if attempt == 0 { 500_000 } else { 1_000_000 }) };
        if !il2cpp::load() {
            continue;
        }
        il2cpp::attach_current_thread();
        let Some(helper) = il2cpp::class("UniTask", "Cysharp.Threading.Tasks.PlayerLoopHelper") else { continue };
        // The loop is ready once its continuation queues exist.
        match il2cpp::static_field(helper, "yielders") {
            Some(queues) if !queues.is_null() => {}
            _ => continue,
        }
        match queue(helper) {
            Some(q) => unsafe {
                *addr_of_mut!(QUEUE) = Some(q);
                if let Some(q) = (*addr_of!(QUEUE)).as_ref() {
                    if !post(q.once) {
                        error!("cannot reach the game's main thread");
                    }
                }
            },
            None => error!("cannot reach the game's main thread"),
        }
        break;
    }
    null_mut()
}

fn queue(helper: Ptr) -> Option<Queue> {
    let add_continuation = il2cpp::method(helper, "AddContinuation", &["", "System.Action"])?;
    let once = action(run_once)?;
    let frame = action(run_frame)?;
    Some(Queue { add_continuation, once, frame })
}

/// A `System.Action` whose Invoke calls `code`.
fn action(code: extern "C" fn(Ptr, Ptr)) -> Option<Ptr> {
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
        il2cpp::write::<Ptr>(action, invoke_impl, code as Ptr);
        il2cpp::write::<Ptr>(action, method_code, null_mut());
    }
    Some(action)
}

fn post(action: Ptr) -> bool {
    unsafe {
        let Some(queue) = (*addr_of!(QUEUE)).as_ref() else { return false };
        crate::call!(queue.add_continuation, fn(i32, Ptr) -> (), UPDATE_TIMING, action);
        true
    }
}

extern "C" fn run_once(_target: Ptr, _method: Ptr) {
    if let Some(ready) = unsafe { *addr_of!(READY) } {
        ready();
    }
}

extern "C" fn run_frame(_target: Ptr, _method: Ptr) {
    if let Some(frame) = unsafe { *addr_of!(FRAME) } {
        frame();
    }
    unsafe {
        if let Some(queue) = (*addr_of!(QUEUE)).as_ref() {
            post(queue.frame);
        }
    }
}
