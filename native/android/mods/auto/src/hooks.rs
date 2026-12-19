//! Where the module joins the game.
//!
//! - The battle services' `PresentationSpecification` getters give versus
//!   battles `AutoBattleAvailability.Available`, as solo battles have (the
//!   game builds versus ones with `Unavailable`).
//! - `BattleActivity`'s `IAutoBattleActionRequester.DetermineActionAsync`
//!   (the Auto button asking for a move) and `GameProcessFacade`'s
//!   `IActionDispatcher` methods are replaced in their classes' method
//!   tables, which are data.
//!
//! Every hook is a method table entry: the game's code is never changed (on a
//! real phone, a changed code page makes the game crash a few seconds later,
//! whatever the change).
//!
//! The stubs leave no frame of their own when they hand over to the game's
//! original code (they branch, they do not call), so a managed exception
//! thrown there never unwinds through this library.

use alloc::string::String;
use alloc::vec::Vec;
use core::arch::global_asm;
use core::ptr::{addr_of_mut, null_mut};

use crate::game::{self, Api, Auto, Override};
use crate::il2cpp::{self, Ptr};
use crate::sys;
use ptcgp_runtime::patch;

type Result<T> = core::result::Result<T, String>;

// Read by the stubs.
static mut OVERRIDE_ON: u8 = 0;
static mut ORIGINAL_EXPECTED: usize = 0;
static mut ORIGINAL_HINT: usize = 0;
static mut ORIGINAL_VALIDATE: usize = 0;
/// `ActionValidationResult.Playable()`, made once.
static mut PLAYABLE: usize = 0;
static mut ORIGINAL_DETERMINE: usize = 0;
static mut SPEC_MODES: [i32; 3] = [-1, -1, -1];
static mut SPEC_AVAILABLE: i32 = 0;
/// Field offsets: each service's specification, then the specification's
/// mode and availability.
static mut SPEC_FIELDS: [usize; 4] = [0; 4];

const EXPECTED_CAPACITY: usize = 1024;

struct State {
    auto: Option<Auto>,
    busy: bool,
    last_request: i64,
    pvp_client: Ptr,
    client_presenter: usize,
    presenter_client: usize,
    unitask_size: usize,
    expected: [u8; EXPECTED_CAPACITY],
    expected_len: usize,
    hint_viewer: i32,
    hints: Vec<(i32, Ptr)>,
}

static mut STATE: State = State {
    auto: None,
    busy: false,
    last_request: 0,
    pvp_client: null_mut(),
    client_presenter: 0,
    presenter_client: 0,
    unitask_size: 0,
    expected: [0; EXPECTED_CAPACITY],
    expected_len: 0,
    hint_viewer: -1,
    hints: Vec::new(),
};

fn state() -> &'static mut State {
    unsafe { &mut *addr_of_mut!(STATE) }
}

extern "C" {
    fn ptcgp_auto_expected_stub();
    fn ptcgp_auto_hint_stub();
    fn ptcgp_auto_validate_stub();
    fn ptcgp_auto_determine_stub();
}

global_asm!(
    ".text",
    ".balign 4",
    ".hidden ptcgp_auto_expected_stub",
    ".globl ptcgp_auto_expected_stub",
    "ptcgp_auto_expected_stub:",
    "adrp x16, {flag}",
    "ldrb w16, [x16, :lo12:{flag}]",
    "cbz w16, 10f",
    "mov x3, x8",
    "b {expected}",
    "10:",
    "adrp x16, {original_expected}",
    "ldr x16, [x16, :lo12:{original_expected}]",
    "br x16",
    "",
    ".hidden ptcgp_auto_hint_stub",
    ".globl ptcgp_auto_hint_stub",
    "ptcgp_auto_hint_stub:",
    "adrp x16, {flag}",
    "ldrb w16, [x16, :lo12:{flag}]",
    "cbz w16, 20f",
    "b {hint}",
    "20:",
    "adrp x16, {original_hint}",
    "ldr x16, [x16, :lo12:{original_hint}]",
    "br x16",
    "",
    ".hidden ptcgp_auto_validate_stub",
    ".globl ptcgp_auto_validate_stub",
    "ptcgp_auto_validate_stub:",
    "adrp x16, {flag}",
    "ldrb w16, [x16, :lo12:{flag}]",
    "cbz w16, 50f",
    "adrp x16, {playable}",
    "ldr x0, [x16, :lo12:{playable}]",
    "ret",
    "50:",
    "adrp x16, {original_validate}",
    "ldr x16, [x16, :lo12:{original_validate}]",
    "br x16",
    "",
    ".hidden ptcgp_auto_determine_stub",
    ".globl ptcgp_auto_determine_stub",
    "ptcgp_auto_determine_stub:",
    "stp x29, x30, [sp, #-48]!",
    "mov x29, sp",
    "stp x0, x1, [sp, #16]",
    "stp x2, x8, [sp, #32]",
    "bl {should_handle}",
    "mov w16, w0",
    "ldp x0, x1, [sp, #16]",
    "ldp x2, x8, [sp, #32]",
    "ldp x29, x30, [sp], #48",
    "cbz w16, 30f",
    "mov x3, x8",
    "b {determine}",
    "30:",
    "adrp x16, {original_determine}",
    "ldr x16, [x16, :lo12:{original_determine}]",
    "br x16",
    flag = sym OVERRIDE_ON,
    expected = sym expected_handler,
    original_expected = sym ORIGINAL_EXPECTED,
    hint = sym hint_handler,
    original_hint = sym ORIGINAL_HINT,
    original_validate = sym ORIGINAL_VALIDATE,
    playable = sym PLAYABLE,
    should_handle = sym should_handle,
    determine = sym determine_handler,
    original_determine = sym ORIGINAL_DETERMINE,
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

/// `GetExpectedAction` during an override: the expected action built from
/// what the server sent (returned through x8, moved to `out`).
unsafe extern "C" fn expected_handler(_this: Ptr, _game: Ptr, _method: Ptr, out: *mut u8) {
    let s = state();
    core::ptr::copy_nonoverlapping(s.expected.as_ptr(), out, s.expected_len);
}

/// `CreateHint` during an override: the options the server sent.
unsafe extern "C" fn hint_handler(_this: Ptr, _game: Ptr, player: i32, kind: i32, _method: Ptr) -> Ptr {
    let s = state();
    if player != s.hint_viewer {
        return null_mut();
    }
    s.hints.iter().find(|(t, _)| *t == kind).map_or(null_mut(), |(_, h)| *h)
}

/// Whether the Auto button of this battle is a versus one (solo battles keep
/// the game's own answer). Reads memory only: no managed call.
unsafe extern "C" fn should_handle(activity: Ptr) -> u32 {
    let s = state();
    if activity.is_null() || s.auto.is_none() {
        return 0;
    }
    let presenter: Ptr = il2cpp::read(activity, s.client_presenter);
    if presenter.is_null() {
        return 0;
    }
    let client: Ptr = il2cpp::read(presenter, s.presenter_client);
    (!client.is_null() && il2cpp::object_class(client) == s.pvp_client) as u32
}

/// The Auto button asks for a move: the move is decided and played here,
/// and the answer is "nothing more" (a completed task without value).
unsafe extern "C" fn determine_handler(activity: Ptr, _token: Ptr, _method: Ptr, out: *mut u8) {
    let s = state();
    let now = sys::now_ms();
    if !s.busy && now - s.last_request >= 250 {
        s.busy = true;
        s.last_request = now;
        if let Some(auto) = s.auto.as_mut() {
            if let Err(e) = auto.request(activity) {
                warn!("auto-battle move not played: {}", e);
            }
        }
        s.busy = false;
    } else {
        info!("Auto asked again {} ms after the last move{}", now - s.last_request, if s.busy { ", while busy" } else { "" });
    }
    core::ptr::write_bytes(out, 0, s.unitask_size);
}

/// Runs `f` with the engine answering from `ov`.
pub fn with_override<T>(ov: Override, f: impl FnOnce() -> Result<T>) -> Result<T> {
    let s = state();
    if ov.expected.len() > EXPECTED_CAPACITY {
        return Err(String::from("expected action too large"));
    }
    s.expected[..ov.expected.len()].copy_from_slice(&ov.expected);
    s.expected_len = ov.expected.len();
    s.hint_viewer = ov.viewer;
    s.hints = ov.hints;
    unsafe { *addr_of_mut!(OVERRIDE_ON) = 1 };
    let result = f();
    unsafe { *addr_of_mut!(OVERRIDE_ON) = 0 };
    s.hints = Vec::new();
    result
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
    let unitask_size = il2cpp::value_size(il2cpp::return_class(api.determine_async));
    if unitask_size <= 16 || api.expected_size <= 16 || api.expected_size > EXPECTED_CAPACITY {
        error!("versus auto-battle unavailable: unexpected value sizes {} {}", unitask_size, api.expected_size);
        return;
    }
    let s = state();
    s.pvp_client = api.pvp_client;
    s.client_presenter = api.activity_client_presenter;
    s.presenter_client = api.presenter_client;
    s.unitask_size = unitask_size;
    unsafe {
        *addr_of_mut!(SPEC_MODES) = api.versus_modes;
        *addr_of_mut!(SPEC_AVAILABLE) = api.available;
        *addr_of_mut!(SPEC_FIELDS) = [api.spec_getters[0].2, api.spec_getters[1].2, api.spec_mode, api.spec_availability];
    }
    let slots = [
        (api.activity, api.determine_async, ptcgp_auto_determine_stub as *const () as usize, addr_of_mut!(ORIGINAL_DETERMINE)),
        (api.facade, api.get_expected, ptcgp_auto_expected_stub as *const () as usize, addr_of_mut!(ORIGINAL_EXPECTED)),
        (api.facade, api.create_hint, ptcgp_auto_hint_stub as *const () as usize, addr_of_mut!(ORIGINAL_HINT)),
        (api.facade, api.validate, ptcgp_auto_validate_stub as *const () as usize, addr_of_mut!(ORIGINAL_VALIDATE)),
    ];
    // While the AI picks among the options the server sent, the engine's own
    // check of the pick reads the effect's saved values, which the player's
    // view hides: the pick is accepted instead.
    match il2cpp::invoke(api.playable, null_mut(), &mut []) {
        Ok(playable) if !playable.is_null() => {
            il2cpp::pin(playable);
            unsafe { *addr_of_mut!(PLAYABLE) = playable as usize };
        }
        _ => {
            error!("versus auto-battle unavailable: no accepted-move answer");
            return;
        }
    }
    for (index, (klass, method, stub, original)) in slots.into_iter().enumerate() {
        if let Err(e) = patch::patch_slot(klass, method, stub, original) {
            error!("versus auto-battle: {}", e);
            if index == 0 {
                // Without an answer to the button, it must not appear.
                return;
            }
        }
    }
    // Last, so the button appears only once it gets answers. The getters'
    // original code is not needed: they only read the field.
    let mut unused = [0usize; 2];
    for (index, (klass, method, _)) in api.spec_getters.into_iter().enumerate() {
        let stub = if index == 0 { versus_spec as *const () as usize } else { shared_spec as *const () as usize };
        if let Err(e) = patch::patch_slot(klass, method, stub, &mut unused[index]) {
            error!("versus auto-battle unavailable: {}", e);
            return;
        }
    }
    let types = schema.len();
    let mut auto = Auto::new(api, schema);
    auto.preload();
    s.auto = Some(auto);
    info!("versus auto-battle ready in {} ms ({} battle messages)", sys::now_ms() - started, types);
}
