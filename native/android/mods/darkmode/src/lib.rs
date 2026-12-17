//! Dark mode for what the modified game files cannot reach (game
//! modification "darkMode", whose other part is built on the PC by
//! native/importer/src/gamemods/darkmode.rs). Its light graphics take the
//! colors of the dark theme here, in memory:
//!
//! - the white transition window shown between screens (scene level5 of the
//!   game package, `CommonUIWipeWhiteWindow`): its light gradient turns into
//!   the dark background, its light panel into a raised dark surface, its
//!   navy shadow black;
//! - the light backdrops left visible behind screens (under the collection):
//!   the plain light image covering the screen (`Canvas/bg`, from a
//!   downloaded scene) and the light screen vignette;
//! - the start-up screen (scene level4, `AppSplashScene`), whose light
//!   picture is tinted into the dark background. The module only loads with
//!   the game's Yaha library, when the game first goes online: by then the
//!   start-up screen is over, so it keeps its colors for now.
//!
//! The colors are those of darkmode.rs (see `color`). The windows'
//! animations only change their opacity, so a color set once stays. Each
//! window is looked for every few frames until it exists, then kept until
//! the game destroys it; so are backdrops, looked for every second.

#![no_std]

extern crate alloc;
#[macro_use]
extern crate ptcgp_runtime;

mod color;

use alloc::vec::Vec;
use core::ptr::{addr_of_mut, null_mut};

use color::Color;
use ptcgp_runtime::game_loop;
use ptcgp_runtime::il2cpp::{self, GcHandle, Method, Ptr};

ptcgp_runtime::game_module!(b"PtcgpDarkMode\0", ready);

/// Frames between two looks for a window not found yet.
const LOOK_EVERY: u32 = 10;
/// Frames between two looks for a light backdrop not found yet (a look
/// lists the game's images: 1 to 3 ms on an emulator, more when it is busy).
const BACKDROPS_EVERY: u32 = 60;
/// The start-up screen is only looked for during the first frames (about
/// two minutes): it exists once, at start-up.
const SPLASH_FRAMES: u32 = 7200;

#[derive(Clone, Copy, PartialEq)]
enum Kind {
    Splash,
    Wipe,
}

struct Window {
    kind: Kind,
    name: &'static str,
    class: Ptr,
    /// The recolored window, kept alive while the game uses it.
    handle: GcHandle,
    object: Ptr,
    done: bool,
}

/// A light backdrop, kept once recolored until the game destroys it: the
/// look for it stops meanwhile.
struct Backdrop {
    class: Ptr,
    /// Plain images only (no sprite).
    plain: bool,
    handle: GcHandle,
    object: Ptr,
}

struct Game {
    find_objects: Method,
    in_children: Method,
    game_object: Method,
    get_color: Method,
    set_color: Method,
    vertices_dirty: Method,
    native: usize,
    graphic: Ptr,
    gradient: Ptr,
    gradient_colors: [usize; 7],
    gradient_used: usize,
    windows: [Window; 2],
    backdrops: [Backdrop; 2],
    sprite: Method,
    rect_transform: Method,
    rect: Method,
    frame: u32,
}

static mut GAME: Option<Game> = None;

fn ready() {
    match resolve() {
        Some(game) => {
            unsafe { *addr_of_mut!(GAME) = Some(game) };
            info!("dark mode ready");
            look();
            if !game_loop::every_frame(frame) {
                error!("cannot follow the game's frames");
            }
        }
        None => error!("this game version is not supported by the dark mode game module"),
    }
}

/// Logs what the game lacks, for the error of `ready`.
fn need<T>(value: Option<T>, what: &str) -> Option<T> {
    if value.is_none() {
        error!("missing in the game: {}", what);
    }
    value
}

fn resolve() -> Option<Game> {
    let object = need(il2cpp::class("UnityEngine.CoreModule", "UnityEngine.Object"), "UnityEngine.Object")?;
    let component = need(il2cpp::class("UnityEngine.CoreModule", "UnityEngine.Component"), "UnityEngine.Component")?;
    let game_object = need(il2cpp::class("UnityEngine.CoreModule", "UnityEngine.GameObject"), "UnityEngine.GameObject")?;
    let graphic = need(il2cpp::class("UnityEngine.UI", "UnityEngine.UI.Graphic"), "UnityEngine.UI.Graphic")?;
    let gradient = need(il2cpp::class_any("MtUISystem.MtUIGradientEffect"), "MtUIGradientEffect")?;
    let image = need(il2cpp::class("UnityEngine.UI", "UnityEngine.UI.Image"), "UnityEngine.UI.Image")?;
    let vignette = need(il2cpp::class_any("Lettuce.Infrastructure.UI.LtUIVignette"), "LtUIVignette")?;
    let rect_transform = need(il2cpp::class("UnityEngine.CoreModule", "UnityEngine.RectTransform"), "RectTransform")?;
    let splash = need(il2cpp::class_any("Lettuce.Application.AppSplashScene"), "AppSplashScene")?;
    let wipe = need(il2cpp::class_any("Lettuce.Infrastructure.Wipe.CommonUIWipeWhiteWindow"), "CommonUIWipeWhiteWindow")?;
    let mut gradient_colors = [0usize; 7];
    for (index, offset) in gradient_colors.iter_mut().enumerate() {
        let name = ["color1", "color2", "color3", "color4", "color5", "color6", "color7"][index];
        *offset = need(il2cpp::field_offset(gradient, name), name)?;
    }
    let window = |kind, name, class| Window { kind, name, class, handle: 0, object: null_mut(), done: false };
    Some(Game {
        find_objects: need(il2cpp::method(object, "FindObjectsOfType", &["System.Type", "System.Boolean"]), "Object.FindObjectsOfType")?,
        // Component's own overload is stripped from the game.
        in_children: need(
            il2cpp::method(game_object, "GetComponentsInChildren", &["System.Type", "System.Boolean"]),
            "GameObject.GetComponentsInChildren",
        )?,
        game_object: need(il2cpp::method(component, "get_gameObject", &[]), "Component.gameObject")?,
        get_color: need(il2cpp::method(graphic, "get_color", &[]), "Graphic.color")?,
        set_color: need(il2cpp::method(graphic, "set_color", &["UnityEngine.Color"]), "Graphic.color setter")?,
        vertices_dirty: need(il2cpp::method(graphic, "SetVerticesDirty", &[]), "Graphic.SetVerticesDirty")?,
        native: need(il2cpp::field_offset(object, "m_CachedPtr"), "Object.m_CachedPtr")?,
        graphic,
        gradient,
        gradient_colors,
        gradient_used: need(il2cpp::field_offset(gradient, "offsetOption"), "offsetOption")?,
        windows: [window(Kind::Splash, "start-up screen", splash), window(Kind::Wipe, "transition window", wipe)],
        backdrops: [
            Backdrop { class: image, plain: true, handle: 0, object: null_mut() },
            Backdrop { class: vignette, plain: false, handle: 0, object: null_mut() },
        ],
        sprite: need(il2cpp::method(image, "get_sprite", &[]), "Image.sprite")?,
        rect_transform: need(il2cpp::method(graphic, "get_rectTransform", &[]), "Graphic.rectTransform")?,
        rect: need(il2cpp::method(rect_transform, "get_rect", &[]), "RectTransform.rect")?,
        frame: 0,
    })
}

fn game() -> &'static mut Game {
    unsafe { (*addr_of_mut!(GAME)).as_mut().expect("dark mode not ready") }
}

fn frame() {
    let game = game();
    game.frame = game.frame.wrapping_add(1);
    if game.frame % LOOK_EVERY == 0 {
        look();
    }
    if game.frame % BACKDROPS_EVERY == 0 {
        backdrops();
    }
}

/// Looks for the windows that are not recolored yet, and lets go of the
/// ones the game destroyed.
fn look() {
    let game = game();
    for index in 0..game.windows.len() {
        let window = &mut game.windows[index];
        if window.handle != 0 {
            if alive(window.object) {
                continue;
            }
            il2cpp::unpin(window.handle);
            window.handle = 0;
            window.object = null_mut();
        }
        if window.kind == Kind::Splash && (window.done || game.frame > SPLASH_FRAMES) {
            continue;
        }
        let found = find(window.class);
        let Some(&first) = found.first() else { continue };
        let changed: usize = found.iter().map(|&object| recolor(object, window.kind)).sum();
        let window = &mut game_windows()[index];
        window.handle = il2cpp::pin(first);
        window.object = first;
        window.done = true;
        info!("{} recolored ({} graphics, frame {})", window.name, changed, game.frame);
    }
}

fn game_windows() -> &'static mut [Window; 2] {
    &mut game().windows
}

fn alive(object: Ptr) -> bool {
    !object.is_null() && unsafe { il2cpp::read::<Ptr>(object, game().native) }.is_null() == false
}

/// The live objects of a class, inactive ones included.
fn find(class: Ptr) -> Vec<Ptr> {
    let game = game();
    let array = unsafe { call!(game.find_objects, fn(Ptr, bool) -> Ptr, il2cpp::type_object(class), true) };
    objects(array)
}

fn find_active(class: Ptr) -> Vec<Ptr> {
    let game = game();
    let array = unsafe { call!(game.find_objects, fn(Ptr, bool) -> Ptr, il2cpp::type_object(class), false) };
    objects(array)
}

fn objects(array: Ptr) -> Vec<Ptr> {
    if array.is_null() {
        return Vec::new();
    }
    (0..il2cpp::array_length(array)).map(|index| il2cpp::array_object(array, index)).filter(|o| !o.is_null()).collect()
}

/// The components of a class on the object of `component` and below it,
/// inactive ones included.
fn in_children(component: Ptr, class: Ptr) -> Vec<Ptr> {
    let game = game();
    let owner = game_object(component);
    if owner.is_null() {
        return Vec::new();
    }
    objects(unsafe { call!(game.in_children, fn(Ptr, Ptr, bool) -> Ptr, owner, il2cpp::type_object(class), true) })
}

fn game_object(component: Ptr) -> Ptr {
    unsafe { call!(game().game_object, fn(Ptr) -> Ptr, component) }
}

fn virtual_of(object: Ptr, method: Method) -> Method {
    il2cpp::virtual_method(object, method).unwrap_or(method)
}

/// Recolors the graphics of a window; returns how many changed.
fn recolor(window: Ptr, kind: Kind) -> usize {
    let game = game();
    let mut changed = 0;
    // Gradients first: their graphic keeps its own (white) color.
    let mut gradient_objects = Vec::new();
    for effect in in_children(window, game.gradient) {
        gradient_objects.push(game_object(effect));
        if darken_gradient(effect) {
            changed += 1;
        }
    }
    for graphic in in_children(window, game.graphic) {
        let owner = game_object(graphic);
        let current = unsafe { call!(virtual_of(graphic, game.get_color), fn(Ptr) -> Color, graphic) };
        let dark = if gradient_objects.contains(&owner) {
            None
        } else {
            match kind {
                Kind::Splash => color::splash_tint(current),
                Kind::Wipe => color::surface(current),
            }
        };
        if let Some(dark) = dark {
            unsafe { call!(virtual_of(graphic, game.set_color), fn(Ptr, Color) -> (), graphic, dark) };
            changed += 1;
        }
        unsafe { call!(virtual_of(graphic, game.vertices_dirty), fn(Ptr) -> (), graphic) };
    }
    changed
}

#[repr(C)]
#[derive(Clone, Copy)]
struct Rect {
    x: f32,
    y: f32,
    width: f32,
    height: f32,
}

/// Screens leave parts of the light backdrops behind them visible (under
/// the collection): plain light images covering the whole screen, and the
/// light screen vignette. Those turn into the dark background. Pure white
/// ones are flashes of effects, and keep their color.
fn backdrops() {
    let game = game();
    for index in 0..game.backdrops.len() {
        let backdrop = &mut game.backdrops[index];
        if backdrop.handle != 0 {
            if alive(backdrop.object) {
                continue;
            }
            il2cpp::unpin(backdrop.handle);
            backdrop.handle = 0;
            backdrop.object = null_mut();
        }
        let (class, plain) = (backdrop.class, backdrop.plain);
        for graphic in find_active(class) {
            if !is_backdrop(graphic, plain) {
                continue;
            }
            let current = unsafe { call!(virtual_of(graphic, game.get_color), fn(Ptr) -> Color, graphic) };
            let Some(dark) = color::backdrop(current) else { continue };
            unsafe { call!(virtual_of(graphic, game.set_color), fn(Ptr, Color) -> (), graphic, dark) };
            info!("backdrop recolored ({}, frame {})", il2cpp::class_name(il2cpp::object_class(graphic)), game.frame);
            let backdrop = &mut game.backdrops[index];
            if backdrop.handle == 0 {
                backdrop.handle = il2cpp::pin(graphic);
                backdrop.object = graphic;
            }
        }
    }
}

/// Whether a graphic covers the whole screen, plain when asked.
fn is_backdrop(graphic: Ptr, plain: bool) -> bool {
    let game = game();
    if plain && !unsafe { call!(game.sprite, fn(Ptr) -> Ptr, graphic) }.is_null() {
        return false;
    }
    let transform = unsafe { call!(game.rect_transform, fn(Ptr) -> Ptr, graphic) };
    if transform.is_null() {
        return false;
    }
    let rect = unsafe { call!(game.rect, fn(Ptr) -> Rect, transform) };
    rect.width >= 700.0 && rect.height >= 1200.0
}

/// Darkens a light gradient (all its visible colors pale), as the dark mode
/// does with the background gradients of the interface.
fn darken_gradient(effect: Ptr) -> bool {
    let game = game();
    // MtUIGradientEffect draws two colors plus those of its offset option
    // (Mid1Points..Mid5Points); the others are unused defaults.
    let option = unsafe { il2cpp::read::<i32>(effect, game.gradient_used) }.clamp(0, 5) as usize;
    let used = 2 + option;
    let colors: Vec<Color> = game.gradient_colors[..used].iter().map(|&offset| unsafe { il2cpp::read::<Color>(effect, offset) }).collect();
    let Some(dark) = color::background_gradient(&colors) else { return false };
    for (offset, color) in game.gradient_colors[..used].iter().zip(dark) {
        unsafe { il2cpp::write::<Color>(effect, *offset, color) };
    }
    true
}
