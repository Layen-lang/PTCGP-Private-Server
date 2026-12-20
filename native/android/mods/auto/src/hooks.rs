//! Where the module joins the game.
//!
//! - The battle services' `PresentationSpecification` getters give versus
//!   battles `AutoBattleAvailability.Available`, as solo battles have (the
//!   game builds versus ones with `Unavailable`).
//! - The activity system's `SendMessageToChildrenRecursively` gives the Auto
//!   loop's two messages of a versus battle (a move asked, the AI reset) to
//!   this module, as it gives them to `BattleAutoBattleActivity` in solo
//!   battles; every other message goes on unchanged. The game's own
//!   `BattleActivity.DetermineActionAsync` and Auto loop run as they are.
//! - Every frame, the running decision is followed (`game::Auto::frame`).
//!
//! Every hook is a method table entry: the game's code is never changed (on a
//! real phone, a changed code page makes the game crash a few seconds later,
//! whatever the change).
//!
//! The stubs leave no frame of their own when they hand over to the game's
//! original code (they branch, they do not call), so a managed exception
//! thrown there never unwinds through this library.

use core::arch::global_asm;
use core::ptr::{addr_of_mut, null_mut};

use crate::game::{self, Api, Auto};
use crate::il2cpp::{self, Ptr};
use crate::sys;
use ptcgp_runtime::{game_loop, patch};

// Read by the stubs.
static mut ORIGINAL_MESSAGE: usize = 0;
static mut SPEC_MODES: [i32; 3] = [-1, -1, -1];
static mut SPEC_AVAILABLE: i32 = 0;
/// Field offsets: each service's specification, then the specification's
/// mode and availability.
static mut SPEC_FIELDS: [usize; 4] = [0; 4];

struct State {
    auto: Option<Auto>,
    /// The classes of the Auto loop's messages, compared first: every
    /// message of the game goes through the hook.
    determine_message: Ptr,
    reset_message: Ptr,
    battle_activity: Ptr,
    pvp_client: Ptr,
    client_presenter: usize,
    presenter_client: usize,
}

static mut STATE: State = State {
    auto: None,
    determine_message: null_mut(),
    reset_message: null_mut(),
    battle_activity: null_mut(),
    pvp_client: null_mut(),
    client_presenter: 0,
    presenter_client: 0,
};

fn state() -> &'static mut State {
    unsafe { &mut *addr_of_mut!(STATE) }
}

extern "C" {
    fn ptcgp_auto_message_stub();
}

global_asm!(
    ".text",
    ".balign 4",
    // bool SendMessageToChildrenRecursively(this, sender, message, activity,
    // passThrough, method): `on_message` (sender, message) says whether the
    // message is the module's (1: handled, 2: not handled) or goes on (0).
    ".hidden ptcgp_auto_message_stub",
    ".globl ptcgp_auto_message_stub",
    "ptcgp_auto_message_stub:",
    "stp x29, x30, [sp, #-64]!",
    "mov x29, sp",
    "stp x0, x1, [sp, #16]",
    "stp x2, x3, [sp, #32]",
    "stp x4, x5, [sp, #48]",
    "mov x0, x1",
    "mov x1, x2",
    "bl {on_message}",
    "mov w16, w0",
    "ldp x0, x1, [sp, #16]",
    "ldp x2, x3, [sp, #32]",
    "ldp x4, x5, [sp, #48]",
    "ldp x29, x30, [sp], #64",
    "cbz w16, 60f",
    "cmp w16, #1",
    "cset w0, eq",
    "ret",
    "60:",
    "adrp x16, {original_message}",
    "ldr x16, [x16, :lo12:{original_message}]",
    "br x16",
    on_message = sym on_message,
    original_message = sym ORIGINAL_MESSAGE,
);

/// A versus battle's specification, with the Auto button available. The
/// specification is shared by everything in the battle that reads it, and
/// the battle reads it through this getter once set up: changing it there
/// is enough. Reads and writes memory only: no managed call.
unsafe fn available_spec(service: Ptr, field: usize) -> Ptr {
    let spec: Ptr = il2cpp::read(service, field);
    if spec.is_null() {
        return spec;
    }
    let [_, _, mode, availability] = *addr_of_mut!(SPEC_FIELDS);
    let mode: i32 = il2cpp::read(spec, mode);
    if (*addr_of_mut!(SPEC_MODES)).contains(&mode) {
        *((spec as usize + availability) as *mut i32) = *addr_of_mut!(SPEC_AVAILABLE);
    }
    spec
}

unsafe extern "C" fn versus_spec(service: Ptr, _method: Ptr) -> Ptr {
    available_spec(service, (*addr_of_mut!(SPEC_FIELDS))[0])
}

unsafe extern "C" fn shared_spec(service: Ptr, _method: Ptr) -> Ptr {
    available_spec(service, (*addr_of_mut!(SPEC_FIELDS))[1])
}

/// Whether an activity is the `BattleActivity` of a versus battle (solo
/// battles have their own answer). Reads memory only: no managed call.
unsafe fn is_versus_battle(activity: Ptr) -> bool {
    let s = state();
    if activity.is_null() || s.auto.is_none() || il2cpp::read::<Ptr>(activity, 0) != s.battle_activity {
        return false;
    }
    let presenter: Ptr = il2cpp::read(activity, s.client_presenter);
    if presenter.is_null() {
        return false;
    }
    let client: Ptr = il2cpp::read(presenter, s.presenter_client);
    !client.is_null() && il2cpp::object_class(client) == s.pvp_client
}

/// Every message an activity sends to its children: the Auto loop's two
/// messages of a versus battle are answered here, as the solo activity
/// answers them; any other goes on. Runs on the game's main thread.
unsafe extern "C" fn on_message(sender: Ptr, message: Ptr) -> u32 {
    let s = state();
    if message.is_null() {
        return game::NOT_OURS;
    }
    let class: Ptr = il2cpp::read(message, 0);
    if class != s.determine_message && class != s.reset_message {
        return game::NOT_OURS;
    }
    if !is_versus_battle(sender) {
        return game::NOT_OURS;
    }
    let Some(auto) = s.auto.as_mut() else { return game::NOT_OURS };
    if class == s.determine_message {
        auto.on_determine(sender, message)
    } else {
        auto.on_reset(sender)
    }
}

fn frame() {
    if let Some(auto) = state().auto.as_mut() {
        auto.frame();
    }
}

/// Finds what the module needs and joins the game. Runs once, on the main
/// thread. Anything missing leaves the game untouched.
pub fn install() {
    let started = sys::now_ms();
    let api = match Api::resolve() {
        Ok(api) => api,
        Err(e) => {
            error!("versus auto-battle unavailable with this game version: {}", e);
            return;
        }
    };
    let schema = match game::load_schema() {
        Ok(schema) => schema,
        Err(e) => {
            error!("versus auto-battle unavailable: battle messages not readable: {}", e);
            return;
        }
    };
    let s = state();
    s.determine_message = api.determine_message;
    s.reset_message = api.reset_message;
    s.battle_activity = api.activity;
    s.pvp_client = api.pvp_client;
    s.client_presenter = api.activity_client_presenter;
    s.presenter_client = api.presenter_client;
    unsafe {
        *addr_of_mut!(SPEC_MODES) = api.versus_modes;
        *addr_of_mut!(SPEC_AVAILABLE) = api.available;
        *addr_of_mut!(SPEC_FIELDS) = [api.spec_getters[0].2, api.spec_getters[1].2, api.spec_mode, api.spec_availability];
    }
    let types = schema.len();
    let mut auto = Auto::new(api, schema);
    auto.preload();
    let api = &auto.api;
    let (activity_system, send_to_children, spec_getters) = (api.activity_system, api.send_to_children, api.spec_getters);
    s.auto = Some(auto);
    if !game_loop::every_frame(frame) {
        s.auto = None;
        error!("versus auto-battle unavailable: no access to the game's frames");
        return;
    }
    // The Auto loop's question gets its answer from here on.
    if let Err(e) = patch::patch_slot(activity_system, send_to_children, ptcgp_auto_message_stub as *const () as usize, addr_of_mut!(ORIGINAL_MESSAGE)) {
        s.auto = None;
        error!("versus auto-battle unavailable: {}", e);
        return;
    }
    // Last, so the button appears only once it gets answers. The getters'
    // original code is not needed: they only read the field.
    let mut unused = [0usize; 2];
    for (index, (klass, method, _)) in spec_getters.into_iter().enumerate() {
        let stub = if index == 0 { versus_spec as *const () as usize } else { shared_spec as *const () as usize };
        if let Err(e) = patch::patch_slot(klass, method, stub, &mut unused[index]) {
            error!("versus auto-battle unavailable: {}", e);
            return;
        }
    }
    info!("versus auto-battle ready in {} ms ({} battle messages)", sys::now_ms() - started, types);
}
