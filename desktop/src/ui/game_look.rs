//! The look of the game's screens, shared by the pages drawn like them: their
//! colors, raised and hollow surfaces, labels, headers and rarity icons.
//!
//! Sizes are in the units of the game's 720 px wide screen, which `Scale`
//! converts. The backgrounds follow the application's theme.

use crate::i18n::t;
use crate::theme::Palette;
use crate::ui::forms::{Choice, Picture};
use crate::ui::game_icons::{self, picture};
use crate::ui::kit::{self, icon};
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;

/// The most cards a pick, or an official pack, shows on its two rows.
pub const CARDS: usize = 5;
/// Center of its five cards: three above, two below.
pub const PLACES: [(f32, f32); CARDS] = [(128., 284.), (343., 284.), (558., 284.), (235., 561.), (451., 561.)];
pub const CARD: (f32, f32) = (184., 256.);

/// The rarity of the red, green and blue Mew: the game has no icon for it, the
/// symbol printed on the paper cards is drawn instead.
pub const SECRET: i64 = 1000;

/// The code of a rarity, with the game's icon and how many it shows.
pub const RARITIES: [(i64, &str, &str, usize); 12] = [
    (100, "C", "cmn_icn_rarity_01", 1), (200, "U", "cmn_icn_rarity_01", 2), (300, "R", "cmn_icn_rarity_01", 3), (400, "RR", "cmn_icn_rarity_01", 4),
    (500, "AR", "cmn_icn_rarity_02", 1), (600, "SAR", "cmn_icn_rarity_02", 2), (700, "SR", "cmn_icn_rarity_02", 2), (800, "IM", "cmn_icn_rarity_02", 3),
    (830, "S", "cmn_icn_rarity_04", 1), (860, "SSR", "cmn_icn_rarity_04", 2), (900, "UR", "cmn_icn_rarity_03", 1),
    (SECRET, "AN", "", 1),
];

pub fn rarity_choice(rarity: i64, base: &str) -> Choice {
    let Some((_, code, icon, count)) = RARITIES.iter().find(|r| r.0 == rarity) else { return Choice::new(rarity.to_string(), format!("{} {rarity}", t("accounts.rarity"))) };
    let choice = Choice::new(rarity.to_string(), *code);
    let picture = if rarity == SECRET { Some(kit::RGB_RARITY.to_owned()) } else { game_icons::small_picture(icon, base) };
    match picture { Some(url) => choice.pictured(vec![Picture(url); *count], (20., 20.)), None => choice }
}

/// The colors of the picks: the theme's surfaces and texts with the game's
/// labels, shadows and hollows.
pub struct Look {
    pub dark: bool,
    pub font: &'static str,
    pub panel: Hsla,
    pub ink: Hsla,
    pub soft: Hsla,
    pub pill: Hsla,
    pub tab: Hsla,
    pub empty_tab: Hsla,
    pub shadow: Hsla,
    /// Light and shade of the raised and hollow edges.
    pub gloss: Hsla,
    pub hollow: Hsla,
}

pub fn color(hex: u32, alpha: f32) -> Hsla { let mut c: Hsla = rgb(hex).into(); c.a = alpha; c }

impl Look {
    pub fn new(p: &Palette, font: &'static str) -> Self {
        let dark = p.dark;
        let c = |light, night| color(if dark { night } else { light }, 1.);
        Look {
            dark, font, panel: p.panel, ink: p.ink, soft: p.muted,
            pill: c(0x899AB2, 0x485363), tab: color(0x4C5C74, 1.), empty_tab: p.surface_raised,
            shadow: if dark { color(0x000000, 0.45) } else { color(0x003783, 0.16) },
            gloss: if dark { color(0xFFFFFF, 0.08) } else { color(0xFFFFFF, 0.95) },
            hollow: if dark { color(0x000000, 0.35) } else { color(0x5F86B5, 0.28) },
        }
    }
}

/// Converts sizes of the game's screen to the page.
#[derive(Clone, Copy)]
pub struct Scale(pub f32);
impl Scale {
    pub fn u(self, value: f32) -> Pixels { px(value * self.0) }
    pub fn shadow(self, x: f32, y: f32, blur: f32, color: Hsla) -> BoxShadow { BoxShadow::new(self.u(x), self.u(y), color).blur_radius(self.u(blur)) }

    /// A surface standing out of the page.
    pub fn raised(self, look: &Look, depth: f32) -> Vec<BoxShadow> {
        vec![self.shadow(depth * 0.4, depth, depth * 2.6, look.shadow), self.shadow(3., 3., 5., look.gloss).inset(), self.shadow(-3., -3., 6., look.hollow).inset()]
    }

    /// A hollow in a surface.
    pub fn sunk(self, look: &Look) -> Vec<BoxShadow> { vec![self.shadow(4., 4., 9., look.hollow).inset(), self.shadow(-3., -3., 6., look.gloss).inset()] }

    /// A label pill of the game (time, "new", "event").
    pub fn pill(self, look: &Look) -> Div {
        div().flex().flex_none().items_center().justify_center().h(self.u(32.)).rounded(self.u(16.)).text_color(white()).font_weight(FontWeight::MEDIUM)
            .text_size(self.u(20.)).whitespace_nowrap().shadow(vec![self.shadow(3., 5., 12., look.shadow)])
    }
}

/// A sprite of the game filling its parent, or its stand-in.
pub fn sprite(name: &str, fallback: impl IntoElement) -> AnyElement {
    match picture(name) {
        Some(file) => img(file).size_full().object_fit(ObjectFit::Contain).into_any_element(),
        None => fallback.into_any_element(),
    }
}

/// A colored sprite of the game in a square, or an icon in its place.
pub fn emblem(name: &str, stand_in: &str, size: f32, base: &str, look: &Look) -> Div {
    div().size(px(size)).flex().flex_none().items_center().justify_center().child(match game_icons::sized_picture(name, base, (size * 2.) as u32) {
        Some(url) => img(SharedUri::from(url)).size_full().object_fit(ObjectFit::Contain).into_any_element(),
        None => icon(stand_in, size * 0.7, look.soft).into_any_element(),
    })
}

/// The hollow label under a page's title: a sign in a disc and a text.
pub fn capsule(sign: &str, disc: Background, text: String, look: &Look) -> Div {
    let k = TOP;
    div().flex().items_center().gap(k.u(12.)).h(k.u(56.)).px(k.u(24.)).rounded(k.u(28.)).shadow(k.sunk(look)).text_size(px(14.)).text_color(look.ink)
        .when(!text.is_empty(), |d| d.child(div().size(px(20.)).flex().flex_none().items_center().justify_center().rounded_full().bg(disc).child(icon(sign, 14., white()))).child(text))
}

/// A small label, in the game's cyan when it is lit.
pub fn tag(text: impl Into<SharedString>, lit: bool, p: &Palette) -> Div {
    div().flex_none().px(px(9.)).py(px(2.)).rounded_full().text_size(px(11.)).font_weight(FontWeight::BOLD).whitespace_nowrap()
        .when(lit, |d| d.bg(cyan()).text_color(white())).when(!lit, |d| d.bg(p.surface_raised).text_color(p.muted)).child(text.into())
}

/// A choice between a few words, in a hollow.
pub fn segments<V: 'static>(id: &str, labels: &[(String, Option<String>)], selected: usize, enabled: bool, look: &Look, p: &Palette, cx: &mut Context<V>, choose: impl Fn(&mut V, usize, &mut Context<V>) + Clone + 'static) -> Div {
    div().flex().flex_none().p(px(3.)).rounded(px(17.)).shadow(Scale(0.5).sunk(look)).text_size(px(12.)).font_weight(FontWeight::SEMIBOLD)
        .children(labels.iter().enumerate().map(|(i, (label, hint))| {
            let (on, choose, hint) = (i == selected, choose.clone(), hint.clone());
            div().id(SharedString::from(format!("{id}-{i}"))).min_w(px(74.)).h(px(28.)).px(px(11.)).flex().items_center().justify_center().rounded(px(14.)).whitespace_nowrap()
                // What is off stays quiet, what is on is lit.
                .map(|d| match (on, i) { (true, 0) => d.bg(p.surface_raised).text_color(p.ink), (true, _) => d.bg(p.brand).text_color(p.on_brand), _ => d.text_color(p.muted) })
                .when(enabled && !on, |d| d.cursor_pointer().hover({ let c = p.ink; move |s| s.text_color(c) }).on_click(cx.listener(move |view, _, _, cx| choose(view, i, cx))))
                .when_some(hint, |d, hint| d.tooltip(move |window, cx| Tooltip::new(hint.clone()).build(window, cx)))
                .child(label.clone())
        }))
}

/// The colored line under the game's page headers.
pub fn rainbow() -> Div {
    pub const COLORS: [u32; 12] = [0x45E3AC, 0x4EE59A, 0x6EE77B, 0x93E959, 0xB7EC37, 0xDBEC16, 0xECE313, 0xEFD029, 0xF2BE3C, 0xF3AC51, 0xF49C65, 0xF39473];
    div().flex().flex_none().h(px(4.)).children(COLORS.windows(2).map(|c| div().flex_1().bg(linear_gradient(90., linear_color_stop(rgb(c[0]), 0.), linear_color_stop(rgb(c[1]), 1.)))))
}

pub fn magenta() -> Background { linear_gradient(135., linear_color_stop(rgb(0xF0766F), 0.), linear_color_stop(rgb(0xE8479F), 1.)) }
pub fn cyan() -> Background { linear_gradient(135., linear_color_stop(rgb(0x00DCB4), 0.), linear_color_stop(rgb(0x00BEE6), 1.)) }

/// A round button of the game.
pub fn round_button(id: impl Into<ElementId>, glyph: &str, label: String, size: f32, enabled: bool, look: &Look) -> Stateful<Div> {
    let k = Scale(size / 72.);
    div().id(id).size(px(size)).flex().flex_none().items_center().justify_center().rounded_full().bg(look.panel).shadow(k.raised(look, 7.))
        .child(icon(glyph, size * 0.52, look.soft))
        .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
        .when(enabled, |d| d.cursor_pointer().hover({ let c = look.empty_tab; move |s| s.bg(c) }))
        .when(!enabled, |d| d.opacity(0.5))
}

pub fn panel(p: &Palette) -> Div { div().p(px(18.)).rounded(px(12.)).border_1().border_color(p.line).bg(p.panel).flex().flex_col() }

/// A title and what it does, next to a switch.
pub fn switch_row(leading: Option<Div>, title: String, hint: String, switch: Stateful<Div>, p: &Palette) -> Div {
    div().flex().items_center().gap(px(10.)).children(leading)
        .child(div().flex_1().min_w_0().flex().flex_col()
            .child(div().text_size(px(13.)).font_weight(FontWeight::SEMIBOLD).child(title))
            .child(div().text_size(px(11.5)).text_color(p.muted).child(hint)))
        .child(switch)
}

/// An element of a pick, placed by its center.
pub fn placed(k: Scale, (x, y): (f32, f32), (w, h): (f32, f32)) -> Div { div().absolute().left(k.u(x - w / 2.)).top(k.u(y - h / 2.)).w(k.u(w)).h(k.u(h)) }

/// Scale of the header.
pub const TOP: Scale = Scale(0.78);
/// Space around the content of a page that fits the window.
pub const PAGE_MARGIN: f32 = 24.;

pub fn error_box(text: &str) -> Div { div().p(px(12.)).rounded(px(16.)).bg(color(0xF23E44, 0.85)).text_color(white()).child(text.to_string()) }

/// Height of a header without anything under its gauge.
pub const HEADER: f32 = 144. * TOP.0;

/// The top of a game screen: its title, what is under it and the colored line,
/// which stays in place from one page to the next.
pub fn header(title: String, height: f32, below: impl IntoElement, look: &Look, p: &Palette) -> Div {
    plain_header(title, height, below, look, p).child(rainbow())
}

/// Height of a header with its title alone.
pub const TITLE: f32 = 70. * TOP.0;

/// The same top without its colored line.
pub fn plain_header(title: String, height: f32, below: impl IntoElement, look: &Look, p: &Palette) -> Div {
    let k = TOP;
    div().relative().flex().flex_col().flex_none().bg(p.paper).font_family(look.font)
        .child(div().h(px(height)).flex().flex_col().items_center().pt(k.u(16.)).gap(k.u(10.))
            .child(div().text_size(k.u(44.)).line_height(k.u(50.)).font_weight(FontWeight::BOLD).text_color(p.ink).child(title))
            .child(below))
}

/// A zone at one end of a header, for a button or a name.
pub fn header_side(height: f32) -> Div { div().absolute().top_0().h(px(height)).flex().items_center() }

/// A card with its shadow, framed in the game's yellow when it is chosen.
pub fn card_art(url: &str, base: &str, chosen: bool, k: Scale, look: &Look, p: &Palette) -> Div {
    div().size_full().flex().rounded(k.u(9.)).shadow(vec![k.shadow(5., 8., 16., look.shadow)])
        .when(chosen, |d| d.shadow(chosen_frame(k)))
        .child(kit::remote_image(url, base, p))
}

/// The yellow frame of what is chosen.
pub fn chosen_frame(k: Scale) -> Vec<BoxShadow> {
    vec![BoxShadow::new(px(0.), px(0.), color(0xFFD93D, 1.)).spread_radius(k.u(6.)), k.shadow(0., 0., 26., color(0xFFD93D, 0.9))]
}

/// The small cross that takes a card away.
pub fn remove_cross(id: impl Into<ElementId>, look: &Look, p: &Palette) -> Stateful<Div> {
    div().id(id).size(px(22.)).flex().flex_none().items_center().justify_center().rounded_full().bg(look.panel).cursor_pointer()
        .shadow(vec![BoxShadow::new(px(0.), px(2.), color(0x000000, 0.35)).blur_radius(px(6.))]).hover({ let c = look.empty_tab; move |s| s.bg(c) }).child(icon("x", 12., p.ink))
}
