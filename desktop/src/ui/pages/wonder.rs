//! Wonder Pick: an account's list drawn as the game's own screen, three picks
//! to a row. Clicking a card decides the one that will be won; picks can also
//! be composed by hand.
//!
//! Sizes and colors are those of the game's interface files, in the units of
//! its 720 px wide screen (`Scale` converts them). Pictures, logos and fonts
//! come from the installed game; a plain drawing stands in until they are
//! imported. The background and the page's own controls follow the
//! application's theme.

use crate::api::{Api, CatalogResult, PlayerSummary, WonderElement, WonderList, WonderPick, WonderSettings};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::card_library::{CardLibrary, LibraryEvent};
use crate::ui::forms::{self, Choice, ChoiceState};
use crate::ui::game_icons::{self, picture};
use crate::ui::game_look::*;
use crate::ui::kit::{self, icon, pal, Kind};
use crate::ui::tasks::{after, spawn_api};
use gpui_kit::component::select::SelectEvent;
use gpui_kit::component::slider::{Slider, SliderEvent, SliderState};
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::time::Duration;

pub struct WonderPage {
    api: Api,
    profiles: Vec<PlayerSummary>,
    /// The account shown, by ID.
    account: String,
    account_select: ChoiceState,
    list: Option<WonderList>,
    active: bool,
    busy: bool,
    error: String,
    settings_open: bool,
    /// Examples of simulated players' nicknames.
    nicknames: Vec<String>,
    /// Chances per mil of a rare and of a bonus pick.
    rare: Entity<SliderState>,
    bonus: Entity<SliderState>,
    /// Set when the saved chances changed; the sliders follow on render.
    pending_chances: bool,
    /// A slider moved and its chance is not saved yet.
    chances_moved: bool,
    /// The pick being composed: it takes the whole page.
    composer: Option<Composer>,
    /// The composed pick is on its way to the list.
    adding: bool,
    /// The cards to choose from, while a pick is composed.
    library: Option<(Entity<CardLibrary>, Subscription)>,
    /// Counts the lists asked for, so a late answer never replaces a newer one.
    request: u64,
    _poll: Task<()>,
    _save: Task<()>,
    _subs: Vec<Subscription>,
}

/// A pick being composed.
#[derive(Default)]
struct Composer {
    /// In the order of the game, which sorts the cards of a pick.
    cards: Vec<CatalogResult>,
    forced: Option<usize>,
    /// The pick the server makes of the cards, for its cost and its expansion.
    preview: Option<WonderPick>,
    /// The player made up when the page opened: name, icon and its picture.
    owner: String,
    owner_icon: String,
    owner_picture: String,
}

impl Composer {
    fn add(&mut self, card: CatalogResult) {
        if self.cards.len() == CARDS { return }
        let index = self.cards.partition_point(|c| c.id <= card.id);
        self.cards.insert(index, card);
        self.forced = self.forced.map(|f| if f >= index { f + 1 } else { f });
    }

    fn remove(&mut self, index: usize) {
        self.cards.remove(index);
        self.forced = match self.forced {
            Some(f) if f == index => None,
            Some(f) if f > index => Some(f - 1),
            other => other,
        };
    }

    fn ids(&self) -> Vec<String> { self.cards.iter().map(|c| c.id.clone()).collect() }

    fn show(&mut self, pick: WonderPick) {
        // A pick of promotional cards only names no player.
        if self.owner.is_empty() { (self.owner, self.owner_icon, self.owner_picture) = (pick.owner.clone(), pick.owner_icon_id.clone(), pick.owner_icon.clone()) }
        self.preview = Some(pick);
    }

    /// The pick to draw: the last preview, with the cards chosen since.
    fn pick(&self) -> WonderPick {
        let known = self.preview.clone().unwrap_or_else(|| WonderPick { kind: "player".into(), ..Default::default() });
        let elements = self.cards.iter().enumerate().map(|(i, card)| {
            let details = known.elements.get(i).filter(|e| known.elements.len() == self.cards.len() && e.name == card.name);
            details.cloned().unwrap_or_else(|| WonderElement { name: card.name.clone(), amount: 1, image_url: card.image_url.clone(), ..Default::default() })
        }).collect();
        WonderPick { id: "composed".into(), forced: self.forced.map_or(-1, |f| f as i64), picked: -1, owner: self.owner.clone(), owner_icon: self.owner_picture.clone(), elements, ..known }
    }
}

/// "2.5" for 25 per mil, with a comma in French.
fn percent(per_mil: i64, french: bool) -> String {
    if per_mil % 10 == 0 { return (per_mil / 10).to_string() }
    format!("{}{}{}", per_mil / 10, if french { ',' } else { '.' }, per_mil % 10)
}

/// Seconds left before a date, or since it when negative.
fn seconds_left(date: &str) -> i64 {
    chrono::DateTime::parse_from_rfc3339(date).map(|end| (end.with_timezone(&chrono::Utc) - chrono::Utc::now()).num_seconds()).unwrap_or(0)
}

/// "03 h 28 min 48 s".
fn countdown(seconds: i64) -> String {
    let s = seconds.max(0);
    let two = |v: i64| format!("{v:02}");
    tf("wonder.countdown", &[("hours", &two(s / 3600)), ("minutes", &two(s / 60 % 60)), ("seconds", &two(s % 60))])
}

/// The special picks, the friends', the other players', then what expired and
/// what was already picked.
fn rank(pick: &WonderPick) -> u8 {
    match pick.kind.as_str() { _ if pick.picked >= 0 => 5, _ if pick.expired => 4, "bonus" => 0, "rare" => 1, _ if pick.friend => 2, _ => 3 }
}

/// A pick stays marked as new until the next renewal.
const NEW_FOR: i64 = 30 * 60;

/// The account to show first: the one playing, else the selected one.
fn preferred(profiles: &[PlayerSummary]) -> String {
    profiles.iter().find(|p| p.in_use_on.is_some())
        .or_else(|| profiles.iter().find(|p| p.active))
        .or_else(|| profiles.first())
        .map(|p| p.id.clone()).unwrap_or_default()
}

/// The chance per mil a slider shows.
fn chance(slider: &Entity<SliderState>, cx: &App) -> i64 { slider.read(cx).value().end().round() as i64 }

impl WonderPage {
    pub fn new(api: Api, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let account_select = forms::select_state(Vec::new(), "", window, cx);
        let mut slider = || cx.new(|_| SliderState::new().min(0.).max(1000.).step(5.));
        let (rare, bonus) = (slider(), slider());
        let mut subs = vec![
            cx.subscribe(&account_select, |this: &mut Self, _, event: &SelectEvent<_>, cx| {
                let SelectEvent::Confirm(Some(value)) = event else { return };
                this.account = value.to_string();
                this.list = None;
                this.reload(cx);
            }),
        ];
        for slider in [&rare, &bonus] {
            subs.push(cx.subscribe(slider, |this: &mut Self, _, event: &SliderEvent, cx| if matches!(event, SliderEvent::Change(_)) {
                this.chances_moved = true;
                this.save_chances(400, cx);
                cx.notify();
            }));
        }
        WonderPage {
            api, profiles: Vec::new(), account: String::new(), account_select, list: None, active: true, busy: false, error: String::new(),
            settings_open: false, nicknames: Vec::new(), rare, bonus, pending_chances: false, chances_moved: false,
            composer: None, adding: false, library: None, request: 0, _poll: Task::ready(()), _save: Task::ready(()), _subs: subs,
        }
    }

    /// Keeps the accounts in step with the app.
    pub fn set_profiles(&mut self, profiles: Vec<PlayerSummary>, window: &mut Window, cx: &mut Context<Self>) {
        let names = |list: &[PlayerSummary]| list.iter().map(|p| (p.id.clone(), p.display_name.clone())).collect::<Vec<_>>();
        if names(&profiles) == names(&self.profiles) { return }
        self.profiles = profiles;
        if !self.profiles.iter().any(|p| p.id == self.account) {
            self.account = preferred(&self.profiles);
            self.list = None;
            self.reload(cx);
        }
        let choices = self.profiles.iter().map(|p| Choice::new(p.id.clone(), p.display_name.clone())).collect();
        forms::set_choices(&self.account_select, choices, &self.account, window, cx);
    }

    /// Only the visible page asks the server for the list.
    pub fn set_active(&mut self, active: bool, cx: &mut Context<Self>) {
        if active == self.active { return }
        self.active = active;
        if active { self.reload(cx) } else { self._poll = Task::ready(()) }
    }

    /// Loads the list now, then follows what the game does with it.
    pub fn reload(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let background = cx.background_executor().clone();
        // Countdowns move every second; the server is asked every ten.
        self._poll = cx.spawn(async move |this, cx| loop {
            let Ok((account, request)) = this.update(cx, |page, _| (page.account.clone(), page.request)) else { return };
            if account.is_empty() { return }
            let (probe, id) = (api.clone(), account.clone());
            let result = background.spawn(async move { probe.wonder_picks(&id) }).await;
            let Ok(()) = this.update(cx, |page, cx| {
                // A change made meanwhile has already brought a newer list.
                if page.account != account || page.request != request { return }
                page.apply(result);
                cx.notify();
            }) else { return };
            for _ in 0..10 {
                background.timer(Duration::from_secs(1)).await;
                if this.update(cx, |_, cx| cx.notify()).is_err() { return }
            }
        });
    }

    fn apply(&mut self, result: anyhow::Result<WonderList>) {
        match result {
            Ok(list) => {
                if self.list.as_ref().map(|l| &l.settings) != Some(&list.settings) { self.pending_chances = true }
                self.list = Some(list);
                self.error.clear();
            }
            Err(error) => {
                // A refused change leaves the sliders where the server is.
                self.pending_chances = true;
                self.error = error.to_string();
            }
        }
    }

    /// Runs a change whose answer is the new list.
    fn change(&mut self, cx: &mut Context<Self>, work: impl FnOnce(&Api, &str) -> anyhow::Result<WonderList> + Send + 'static) {
        if self.busy || self.account.is_empty() { return }
        self.busy = true;
        self.request += 1;
        let account = self.account.clone();
        let shown = account.clone();
        spawn_api(cx, &self.api, move |api| work(api, &account), move |page: &mut Self, result, _| {
            page.busy = false;
            // A refused pick stays open, with its cards.
            if std::mem::take(&mut page.adding) && result.is_ok() { page.composer = None }
            if page.account == shown { page.apply(result) }
        });
    }

    fn save_settings(&mut self, settings: WonderSettings, cx: &mut Context<Self>) {
        self.change(cx, move |api, account| { api.save_wonder_settings(&settings)?; api.wonder_picks(account) });
    }

    /// Saves the sliders once they rest, after any change under way.
    fn save_chances(&mut self, delay: u64, cx: &mut Context<Self>) {
        self._save = after(cx, Duration::from_millis(delay), |this: &mut Self, cx| {
            if this.busy { return this.save_chances(200, cx) }
            this.chances_moved = false;
            let Some(mut settings) = this.list.as_ref().map(|l| l.settings.clone()) else { return };
            (settings.rare_per_mil, settings.bonus_per_mil) = (chance(&this.rare, cx), chance(&this.bonus, cx));
            this.save_settings(settings, cx);
        });
    }

    /// Asks for other examples of nicknames.
    fn load_nicknames(&mut self, cx: &mut Context<Self>) {
        spawn_api(cx, &self.api, |api| api.wonder_nicknames(), |page: &mut Self, result, _| match result {
            Ok(names) => page.nicknames = names,
            Err(error) => page.error = error.to_string(),
        });
    }

    fn open_composer(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let library = cx.new(|cx| CardLibrary::new(self.api.clone(), "", window, cx));
        let events = cx.subscribe(&library, |this: &mut Self, _, event: &LibraryEvent, cx| match event {
            LibraryEvent::Picked(card) => { let card = card.clone(); this.choose(|c| c.add(card), cx) }
            LibraryEvent::Error(error) => { this.error = error.clone(); cx.notify() }
        });
        self.library = Some((library, events));
        self.composer = Some(Composer::default());
        // Without a card yet, the answer names the player.
        self.choose(|_| {}, cx);
    }

    /// Changes the chosen cards, then asks what pick they give.
    fn choose(&mut self, change: impl FnOnce(&mut Composer), cx: &mut Context<Self>) {
        let Some(composer) = &mut self.composer else { return };
        change(composer);
        if let Some((library, _)) = &self.library {
            let (ids, full) = (composer.ids(), composer.cards.len() == CARDS);
            library.update(cx, |library, cx| library.set_chosen(ids, full, cx));
        }
        cx.notify();
        let (cards, owner, owner_icon, account) = (composer.ids(), composer.owner.clone(), composer.owner_icon.clone(), self.account.clone());
        if account.is_empty() { return }
        let asked = cards.clone();
        spawn_api(cx, &self.api, move |api| api.preview_wonder_pick(&account, &cards, (&owner, &owner_icon)), move |this: &mut Self, result, _| {
            let Some(composer) = this.composer.as_mut().filter(|c| c.ids() == asked) else { return };
            match result {
                Ok(pick) => composer.show(pick),
                Err(error) => this.error = error.to_string(),
            }
        });
    }

    fn add_composed(&mut self, cx: &mut Context<Self>) {
        let Some(composer) = self.composer.as_ref().filter(|c| c.cards.len() == CARDS) else { return };
        let (cards, owner, owner_icon) = (composer.ids(), composer.owner.clone(), composer.owner_icon.clone());
        let forced = composer.forced.map(|f| f as i64).unwrap_or(-1);
        if self.busy { return }
        self.adding = true;
        self.change(cx, move |api, account| api.compose_wonder_pick(account, &cards, forced, (&owner, &owner_icon)));
    }
}

/// The veil the game draws over a pick already used.
fn used_veil(look: &Look) -> Hsla { color(0x899AB2, if look.dark { 0.3 } else { 0.5 }) }

/// One point of stamina, or its empty place.
fn stamina(size: Pixels, full: bool, look: &Look) -> Div {
    let plain = div().w(size * 0.7).h(size * 0.55).rounded(size * 0.14).bg(if full { color(0xFF9F2E, 1.) } else { look.empty_tab });
    div().size(size).flex().flex_none().items_center().justify_center().when(!full && look.dark, |d| d.opacity(0.35)).child(sprite(if full { "cmn_icn_stamina_challenge" } else { "cmn_icn_stamina_challenge_br" }, plain))
}

/// The game's banner of a rare or bonus pick.
fn banner(kind: &str, k: Scale) -> Div {
    let (name, title, tone) = if kind == "rare" { ("feed_img_sticker_001", t("wonder.rare"), 0xFFC4E4) } else { ("feed_img_sticker_003", t("wonder.bonus"), 0xEFF2CE) };
    div().relative().flex().flex_none().w(k.u(628.)).h(k.u(102.))
        .child(match picture(name) {
            Some(file) => img(file).size_full().rounded(k.u(50.)).object_fit(ObjectFit::Fill).into_any_element(),
            None => div().size_full().rounded_full().bg(color(tone, 1.)).into_any_element(),
        })
        .child(placed(k, (314., 51.), (314., 40.)).flex().items_center().justify_center().text_color(color(0x3A4452, 1.)).text_size(k.u(28.)).font_weight(FontWeight::BOLD).whitespace_nowrap().child(title))
}

/// A pick of the game's screen.
const PICK: (f32, f32) = (686., 742.);


/// The raised body of a pick and the hollow that holds its cards.
fn surface(kind: &str, k: Scale, look: &Look) -> [Div; 2] {
    [
        div().absolute().size_full().rounded(k.u(48.)).bg(look.panel).shadow(k.raised(look, 16.)),
        div().absolute().left(k.u(8.)).top(k.u(128.)).w(k.u(670.)).h(k.u(584.)).rounded(k.u(44.)).overflow_hidden().bg(look.panel)
            .when(kind == "rare", |d| d.child(div().absolute().size_full().when(look.dark, |d| d.opacity(0.25))
                .child(match picture("feed_img_bg_lucky") {
                    Some(file) => img(file).w(k.u(670.)).h(k.u(584.)).aspect_ratio(670. / 584.).rounded(k.u(44.)).object_fit(ObjectFit::Fill).into_any_element(),
                    None => div().size_full().bg(linear_gradient(120., linear_color_stop(rgb(0xE9F9E4), 0.), linear_color_stop(rgb(0xFBD3F2), 1.))).into_any_element(),
                })))
            .child(div().absolute().size_full().rounded(k.u(44.)).shadow(k.sunk(look))),
    ]
}

impl WonderPage {
    fn render_element(&self, pick: &WonderPick, index: usize, element: &WonderElement, k: Scale, look: &Look, p: &Palette) -> Stateful<Div> {
        let used = pick.picked >= 0;
        let won = pick.picked == index as i64;
        let chosen = !used && pick.forced == index as i64;
        let art = if element.item { (192., 192.) } else { CARD };
        let label = element.name.clone();
        placed(k, PLACES[index.min(CARDS - 1)], CARD).id(SharedString::from(format!("{}-{index}", pick.id)))
            .child(placed(k, (CARD.0 / 2., CARD.1 / 2.), art).flex().rounded(k.u(9.))
                .when(!element.item, |d| d.shadow(vec![k.shadow(5., 8., 16., look.shadow)]))
                // The game's yellow frame marks the card that will be won.
                .when(chosen, |d| d.shadow(chosen_frame(k)))
                .child(kit::remote_image(&element.image_url, &self.api.base, p)))
            .when(element.item, |d| d.child(placed(k, (CARD.0 - 52., CARD.1 / 2. + 76.), (112., 40.)).flex().items_center().justify_center().rounded(k.u(20.)).bg(look.pill)
                .text_color(white()).text_size(k.u(26.)).font_weight(FontWeight::BOLD).child(element.amount.to_string())))
            .when(!element.item, |d| {
                let owned = element.owned > 0;
                d.child(div().absolute().left_0().bottom_0().w(k.u(102.)).h(k.u(32.)).pr(k.u(12.)).flex().items_center().justify_center().rounded_bl(k.u(8.)).rounded_tr(k.u(20.))
                    .bg(if owned { look.tab } else { look.empty_tab }).text_color(if owned { white() } else { look.soft }).text_size(k.u(26.)).font_weight(FontWeight::BOLD).child(element.owned.to_string()))
            })
            .when(element.event, |d| d.child(k.pill(look).absolute().left(k.u(-10.)).top(k.u(-10.)).px(k.u(8.)).bg(color(0xFFB11D, 1.)).child(t("wonder.event"))))
            .when(won, |d| d.child(div().absolute().size_full().rounded(k.u(8.)).bg(color(0x4C5C74, 0.6))))
            .when(won || chosen, |d| d.child(placed(k, (CARD.0 - 8., 8.), (48., 48.)).flex().items_center().justify_center().rounded_full().bg(cyan()).shadow(vec![k.shadow(3., 5., 12., look.shadow)])
                .child(icon("check", 34. * k.0, white()))))
            .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
    }

    /// The owner and the expansion, or the banner of a special pick.
    fn render_header(&self, pick: &WonderPick, k: Scale, look: &Look, p: &Palette) -> Div {
        let header = div().absolute().left_0().top_0().w_full().h(k.u(128.));
        if pick.kind != "player" {
            return header.child(placed(k, (343., 64.), (628., 102.)).flex().child(banner(&pick.kind, k)));
        }
        let owner = div().absolute().left(k.u(136.)).top_0().h_full().w(k.u(300.)).flex().flex_col().justify_center()
            .child(div().truncate().text_size(k.u(27.)).font_weight(FontWeight::MEDIUM).text_color(look.ink).child(pick.owner.clone()))
            .when(pick.friend, |d| d.child(div().text_size(k.u(21.)).text_color(look.soft).child(t("wonder.friend"))));
        header
            .child(placed(k, (76., 64.), (88., 88.)).flex().items_center().justify_center().rounded_full().overflow_hidden().bg(look.empty_tab).shadow(vec![k.shadow(5., 9., 20., look.shadow)])
                .child(if pick.owner_icon.is_empty() { icon("user-round", 52. * k.0, look.soft).into_any_element() } else { kit::remote_image(&pick.owner_icon, &self.api.base, p) }))
            .child(placed(k, (108., 98.), (24., 24.)).flex().items_center().justify_center().rounded_full().bg(look.panel).child(icon("zoom-in", 20. * k.0, look.soft)))
            .child(owner)
            .when(!pick.logo.is_empty(), |d| d.child(placed(k, (554., 64.), (200., 112.)).flex().child(kit::remote_image(&pick.logo, &self.api.base, p))))
            .when(pick.logo.is_empty() && !pick.pack.is_empty(), |d| d.child(placed(k, (554., 64.), (200., 60.)).flex().items_center().justify_end()
                .child(div().truncate().text_size(k.u(20.)).text_color(look.soft).child(pick.pack.clone()))))
    }

    /// What the pick costs, in the notch at its bottom.
    fn render_cost(&self, pick: &WonderPick, k: Scale, look: &Look, p: &Palette) -> Div {
        let number = |value: i64| div().text_size(k.u(32.)).font_weight(FontWeight::BOLD).text_color(look.ink).child(value.to_string());
        let restore = pick.expired && pick.picked < 0;
        let dim = pick.picked >= 0;
        // The veil of a used pick also covers its cost.
        let tone = if dim { look.panel.blend(used_veil(look)) } else { look.panel };
        placed(k, (343., PICK.1), (256., 64.))
            .child(div().absolute().size_full().rounded(k.u(32.)).bg(tone).shadow(k.sunk(look)))
            .child(div().absolute().size_full().flex().items_center().justify_center().gap(k.u(16.)).when(dim, |d| d.opacity(0.5))
                .when(restore, |d| d.child(div().flex().items_center().gap(k.u(8.))
                    .child(div().size(k.u(46.)).flex().child(kit::remote_image(self.list.as_ref().map(|l| l.restore_image.as_str()).unwrap_or_default(), &self.api.base, p))).child(number(1))))
                .child(if pick.cost == 0 { div().text_size(k.u(28.)).font_weight(FontWeight::MEDIUM).text_color(look.soft).child(t("wonder.free")) }
                    else { div().flex().items_center().gap(k.u(8.)).child(stamina(k.u(46.), true, look)).child(number(pick.cost)) }))
    }

    fn render_pick(&self, pick: &WonderPick, k: Scale, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let used = pick.picked >= 0;
        let expired = pick.expired && !used;
        let fresh = !used && !expired && -seconds_left(&pick.created_at) < NEW_FOR;
        let id = pick.id.clone();
        let cards = pick.elements.iter().enumerate().take(CARDS).map(|(i, element)| {
            let (id, forced) = (pick.id.clone(), if pick.forced == i as i64 { -1 } else { i as i64 });
            self.render_element(pick, i, element, k, look, p).when(!used, |d| d.cursor_pointer()
                .on_click(cx.listener(move |this, _, _, cx| { let id = id.clone(); this.change(cx, move |api, account| api.force_wonder_pick(account, &id, forced)) })))
        }).collect::<Vec<_>>();
        // The veil and the band the game draws over a used or expired pick.
        let veil = |tone: Hsla| div().absolute().size_full().rounded(k.u(48.)).bg(tone);
        let band = |tone: Hsla| placed(k, (343., 438.), (512., 80.)).flex().items_center().justify_center().rounded(k.u(40.)).bg(tone).text_color(white()).shadow(vec![k.shadow(6., 10., 24., look.shadow)]);
        div().relative().group("pick").flex_none().w(k.u(PICK.0)).h(k.u(PICK.1))
            .children(surface(&pick.kind, k, look))
            .child(self.render_header(pick, k, look, p))
            .children(cards)
            .when(used, |d| d.child(veil(used_veil(look))).child(band(color(0x4C5C74, 0.9)).text_size(k.u(28.)).font_weight(FontWeight::MEDIUM).child(t("wonder.used"))))
            .when(expired, |d| d.child(veil(p.paper.opacity(0.5))).child(band(color(0xF23E44, 0.7)).font_weight(FontWeight::MEDIUM)
                .child(div().absolute().left(k.u(16.)).child(icon("clock", 48. * k.0, white())))
                .child(div().flex().flex_col().items_center().w(k.u(368.)).ml(k.u(24.))
                    .child(div().text_size(k.u(27.)).line_height(k.u(32.)).child(t("wonder.expired")))
                    .child(div().text_size(k.u(18.)).line_height(k.u(24.)).whitespace_nowrap().child(t("wonder.expiredHint"))))))
            .child(self.render_cost(pick, k, look, p))
            .child(div().absolute().left_0().top(k.u(-16.)).flex().gap(k.u(8.))
                .child(k.pill(look).gap(k.u(6.)).pl(k.u(8.)).pr(k.u(16.)).bg(look.pill).child(icon("clock", 24. * k.0, white())).child(countdown(seconds_left(&pick.ends_at))))
                .when(fresh, |d| d.child(k.pill(look).px(k.u(10.)).bg(magenta()).child(t("wonder.new")))))
            .child(div().absolute().right(k.u(-10.)).top(k.u(-20.)).invisible().group_hover("pick", |s| s.visible())
                .child(round_button("remove", "trash", t("wonder.remove"), 32., true, look).id(SharedString::from(format!("remove-{}", pick.id)))
                    .on_click(cx.listener(move |this, _, _, cx| { let id = id.clone(); this.change(cx, move |api, account| api.remove_wonder_pick(account, &id)) }))))
    }

    /// When the next point of stamina comes back, in seconds.
    fn next_power(&self) -> Option<i64> { self.list.as_ref().map(|l| seconds_left(&l.next_power_at)).filter(|s| *s > 0) }

    /// Height of the header above its colored line, the same on both pages.
    fn top_height(&self) -> f32 { (if self.next_power().is_some() { 184. } else { 144. }) * TOP.0 }

    /// The top of the game's screen: the title and the stamina.
    fn render_top(&self, title: String, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let k = TOP;
        let list = self.list.as_ref();
        let (power, limit) = list.map(|l| (l.power, l.power_limit)).unwrap_or((0, 5));
        let next = self.next_power();
        let refill = list.is_some() && power < limit && !self.busy;
        let gauge = div().relative().flex().items_center().h(k.u(56.)).pl(k.u(16.)).pr(k.u(5.)).rounded(k.u(28.)).shadow(k.sunk(look))
            .children((0..limit.max(power)).map(|i| stamina(k.u(40.), i < power, look)))
            .child(div().ml(k.u(4.)).child(round_button("refill", "plus", t(if power < limit { "wonder.refill" } else { "wonder.full" }), 48. * k.0, refill, look)
                .when(refill, |d| d.on_click(cx.listener(|this, _, _, cx| this.change(cx, |api, account| api.wonder_action(account, "refill")))))));
        let timer = next.map(|s| k.pill(look).mt(k.u(-4.)).gap(k.u(6.)).pl(k.u(8.)).pr(k.u(14.)).bg(look.pill).child(icon("clock", 24. * k.0, white())).child(countdown(s)));
        header(title, self.top_height(), div().flex().flex_col().items_center().gap(k.u(10.)).child(gauge).children(timer), look, p)
    }

    /// The account shown, what a click does, and the actions on its list.
    fn render_actions(&self, p: &Palette, cx: &mut Context<Self>) -> Div {
        let ready = self.list.is_some();
        let active = |on: bool| if on { Kind::Primary } else { Kind::Secondary };
        let hint = t("wonder.renewHint");
        div().flex().flex_wrap().items_center().gap(px(12.))
            .child(div().w(px(210.)).flex_none().child(forms::select(&self.account_select)))
            .child(div().flex_1().min_w(px(220.)).text_size(px(13.)).text_color(p.muted).child(div().child(t("wonder.hint"))).child(div().child(t("wonder.applyNote"))))
            .child(kit::button("renew", Kind::Secondary, t("wonder.renew"), Some("refresh-cw"), !ready || self.busy, p)
                .tooltip(move |window, cx| Tooltip::new(hint.clone()).build(window, cx))
                .when(ready && !self.busy, |d| d.on_click(cx.listener(|this, _, _, cx| this.change(cx, |api, account| api.wonder_action(account, "renew"))))))
            .child(kit::button("compose", Kind::Secondary, t("wonder.compose"), Some("plus"), !ready, p)
                .when(ready, |d| d.on_click(cx.listener(|this, _, window, cx| this.open_composer(window, cx)))))
            .child(kit::button("settings", active(self.settings_open), t("wonder.settings"), Some("settings"), !ready, p)
                .when(ready, |d| d.on_click(cx.listener(|this, _, _, cx| {
                    this.settings_open = !this.settings_open;
                    if this.settings_open && this.nicknames.is_empty() { this.load_nicknames(cx) }
                    cx.notify();
                }))))
    }

    /// The settings of every account, saved as they change: a tile each.
    fn render_settings(&self, list: &WonderList, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let settings = &list.settings;
        // Two tiles to a row, one when they would be too narrow.
        let tile = || panel(p).flex_1().min_w(px(380.)).px(px(14.)).py(px(10.)).gap(px(8.));
        let simulated = kit::switch("simulated", settings.simulated_players, p)
            .on_click(cx.listener({ let s = settings.clone(); move |this, _, _, cx| this.save_settings(WonderSettings { simulated_players: !s.simulated_players, ..s.clone() }, cx) }));
        let free = kit::switch("free-picks", settings.free_picks, p)
            .on_click(cx.listener({ let s = settings.clone(); move |this, _, _, cx| this.save_settings(WonderSettings { free_picks: !s.free_picks, ..s.clone() }, cx) }));
        let names = self.nicknames.iter().map(|name| div().px(px(9.)).py(px(1.)).rounded_full().bg(p.surface_raised).text_size(px(11.5)).whitespace_nowrap().child(name.clone()));
        let others = t("wonder.otherNames");
        let chances = [("rare", &self.rare, list.game.rare_per_mil), ("bonus", &self.bonus, list.game.bonus_per_mil)].map(|(kind, slider, game)| {
            let value = chance(slider, cx);
            let slider_label = t(&format!("wonder.{kind}"));
            tile()
                .child(div().flex().items_center().gap(px(8.))
                    .child(banner(kind, Scale(0.34)).font_family(look.font))
                    .child(div().flex_1().min_w_0().truncate().text_right().text_size(px(11.5)).text_color(p.muted).child(t("wonder.chanceHint")))
                    .child(div().font_family(look.font).text_size(px(18.)).font_weight(FontWeight::BOLD).whitespace_nowrap().child(tf("wonder.percent", &[("value", &percent(value, crate::i18n::locale() == "fr_FR"))]))))
                .child(div().flex().items_center().gap(px(16.)).pl(px(8.))
                    .child(div().flex_1().min_w_0().child(Slider::new(slider).accessibility_label(slider_label).bg(p.brand).text_color(white())))
                    .child(kit::chip(kind, t("wonder.likeGame"), value == game, p).flex_none().min_h(px(28.)).px(px(10.))
                        .when(value != game, |d| d.on_click(cx.listener({ let slider = slider.clone(); move |this, _, window, cx| {
                            slider.update(cx, |state, cx| state.set_value(game as f32, window, cx));
                            this.chances_moved = true;
                            this.save_chances(0, cx);
                            cx.notify();
                        } })))))
        });
        let [rare, bonus] = chances;
        let row = || div().flex().flex_wrap().gap(px(10.));
        div().flex().flex_col().gap(px(10.))
            .child(row()
                .child(tile()
                    .child(switch_row(None, t("wonder.simulated"), t("wonder.simulatedHint"), simulated, p))
                    .when(settings.simulated_players, |d| d.child(div().flex().flex_wrap().items_center().gap(px(5.)).children(names)
                        .child(div().id("other-names").p(px(4.)).rounded_full().cursor_pointer().hover({ let c = p.surface_raised; move |s| s.bg(c) }).child(icon("refresh-cw", 13., p.muted))
                            .tooltip(move |window, cx| Tooltip::new(others.clone()).build(window, cx))
                            .on_click(cx.listener(|this, _, _, cx| this.load_nicknames(cx)))))))
                .child(tile().justify_center().child(switch_row(Some(stamina(px(32.), true, look)), t("wonder.freePicks"), t("wonder.freePicksHint"), free, p))))
            .child(row().child(rare).child(bonus))
    }

    /// The page of a pick being composed: the pick, drawn like those of the
    /// list, beside the cards to choose from.
    fn render_composer(&self, composer: &Composer, (width, height): (f32, f32), look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        const GAP: f32 = 30.;
        // As large as the page allows, with room for the hint and the button.
        let side = (width * 0.36).min((height - 160.) * PICK.0 / PICK.1).clamp(250., 520.).floor();
        let k = Scale(side / PICK.0);
        let missing = CARDS - composer.cards.len();
        let pick = composer.pick();

        let cards = pick.elements.iter().enumerate().map(|(i, element)| {
            self.render_element(&pick, i, element, k, look, p).cursor_pointer()
                .on_click(cx.listener(move |this, _, _, cx| { if let Some(c) = &mut this.composer { c.forced = if c.forced == Some(i) { None } else { Some(i) } } cx.notify() }))
                .child(remove_cross(("unslot", i), look, p).absolute().bottom(px(-6.)).right(px(-6.))
                    .on_click(cx.listener(move |this, _, _, cx| { cx.stop_propagation(); this.choose(|c| c.remove(i), cx) })))
        }).collect::<Vec<_>>();
        let empty = (composer.cards.len()..CARDS).map(|i| placed(k, PLACES[i], CARD).flex().items_center().justify_center().rounded(k.u(12.)).border_2().border_dashed().border_color(p.control_border)
            .child(icon("plus", 44. * k.0, p.muted)));
        let label = match missing { 0 => t("wonder.addToList"), 1 => t("wonder.missingOne"), n => tf("wonder.missingCards", &[("count", &n)]) };
        let left = div().w(px(side)).flex_none().flex().flex_col()
            .child(div().relative().flex_none().w(px(side)).h(k.u(PICK.1)).font_family(look.font)
                .children(surface(&pick.kind, k, look))
                .child(self.render_header(&pick, k, look, p))
                .children(cards).children(empty)
                .when(composer.preview.is_some() && missing < CARDS, |d| d.child(self.render_cost(&pick, k, look, p))))
            .child(div().pt(k.u(32.) + px(14.)).pb(px(14.)).child(div().w_full().text_center().text_size(px(12.)).text_color(p.muted).child(t("wonder.composeHint"))))
            .child(kit::button("add-composed", Kind::Primary, label, (missing == 0).then_some("check"), missing > 0 || self.busy, p).w_full()
                .when(missing == 0 && !self.busy, |d| d.on_click(cx.listener(|this, _, _, cx| this.add_composed(cx)))));

        let right = self.library.as_ref().map(|(library, _)| {
            library.update(cx, |library, _| library.width = width - side - GAP);
            div().flex_1().min_w_0().h_full().child(library.clone())
        });
        let account = self.profiles.iter().find(|p| p.id == self.account).map(|p| p.display_name.clone()).unwrap_or_default();
        let side_of_header = || header_side(self.top_height());
        let header = div().relative().flex_none().child(self.render_top(t("wonder.compose"), look, p, cx))
            .child(side_of_header().left(px(28.)).child(kit::button("back", Kind::Secondary, t("wonder.back"), Some("chevron-left"), false, p).on_click(cx.listener(|this, _, _, cx| { this.composer = None; cx.notify() }))))
            .child(side_of_header().right(px(28.)).gap(px(8.)).max_w(px(220.)).text_size(px(13.)).text_color(p.muted).child(icon("user-round", 16., p.muted)).child(div().truncate().child(account)));
        div().size_full().flex().flex_col().bg(p.paper).text_color(p.ink)
            .child(header)
            .when(!self.error.is_empty(), |d| d.child(div().px(px(28.)).pt(px(16.)).child(error_box(&self.error))))
            .child(div().flex_1().min_h_0().w(px(width)).mx_auto().py(px(PAGE_MARGIN)).flex().gap(px(GAP)).child(left).children(right))
    }
}

impl Render for WonderPage {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        let look = Look::new(&p, game_icons::font(cx));
        if let Some(settings) = self.list.as_ref().map(|l| l.settings.clone()).filter(|_| self.pending_chances && !self.chances_moved) {
            self.pending_chances = false;
            for (slider, value) in [(&self.rare, settings.rare_per_mil), (&self.bonus, settings.bonus_per_mil)] {
                slider.update(cx, |state, cx| state.set_value(value as f32, window, cx));
            }
        }
        // Three picks to a row, however wide the window is.
        const COLUMNS: f32 = 3.;
        let (margin, gap) = (28., 26.);
        let width = (kit::width(cx) - kit::sidebar_width(cx) - 2. * margin).clamp(600., 1560.);
        if let Some(composer) = &self.composer {
            // The application's top bar, the header and its line take the rest.
            let height = f32::from(window.viewport_size().height) - 69. - self.top_height() - 4. - 2. * PAGE_MARGIN;
            return self.render_composer(composer, (width, height), &look, &p, cx);
        }
        let k = Scale(((width - (COLUMNS - 1.) * gap - 1.) / COLUMNS).floor() / PICK.0);
        let message = |text: String| panel(&p).text_size(px(14.)).text_color(p.muted).child(text);
        let content = div().w(px(width)).mx_auto().pt(px(20.)).pb(px(32.)).flex().flex_col().gap(px(26.))
            .when(!self.profiles.is_empty(), |d| d.child(self.render_actions(&p, cx)))
            .when(!self.error.is_empty(), |d| d.child(error_box(&self.error)));
        let content = if self.profiles.is_empty() {
            content.child(message(t("wonder.noAccount")))
        } else if let Some(list) = self.list.clone() {
            let mut picks: Vec<&WonderPick> = list.picks.iter().collect();
            picks.sort_by_key(|pick| rank(pick));
            content
                .when(self.settings_open, |d| d.child(self.render_settings(&list, &look, &p, cx)))
                .when(list.picks.is_empty(), |d| d.child(message(t("wonder.empty"))))
                .child(div().flex().flex_wrap().font_family(look.font).gap_x(px(gap)).gap_y(k.u(64.)).pb(k.u(48.)).children(picks.into_iter().map(|pick| self.render_pick(pick, k, &look, &p, cx)).collect::<Vec<_>>()))
        } else if self.error.is_empty() {
            content.child(div().py(px(60.)).flex().items_center().justify_center().gap(px(12.)).text_color(p.muted).child(kit::spinner(18., p.muted)).child(t("common.loading")))
        } else {
            content
        };
        div().size_full().flex().flex_col().bg(p.paper)
            .child(self.render_top(t("wonder.title"), &look, &p, cx))
            .child(div().id("wonder").flex_1().min_h_0().overflow_y_scroll().child(content))
    }
}

#[cfg(test)]
mod tests {
    use super::{percent, rank, seconds_left, CatalogResult, Composer, WonderPick};

    #[test]
    fn chances_are_percentages() {
        assert_eq!([(25, true), (25, false), (200, true), (1000, false), (5, true)].map(|(v, french)| percent(v, french)), ["2,5", "2.5", "20", "100", "0,5"]);
    }

    #[test]
    fn cards_are_sorted_and_keep_the_winner() {
        let card = |id: &str| CatalogResult { id: id.into(), name: id.into(), ..Default::default() };
        let mut composer = Composer::default();
        for id in ["C", "A"] { composer.add(card(id)) }
        composer.forced = Some(1);
        for id in ["B", "C", "D", "E"] { composer.add(card(id)) }
        // The sixth card is refused.
        assert_eq!(composer.ids(), ["A", "B", "C", "C", "D"]);
        assert_eq!(composer.forced, Some(2));
        let pick = composer.pick();
        assert_eq!((pick.forced, pick.picked, pick.elements.len(), pick.elements[2].name.as_str()), (2, -1, 5, "C"));
    }

    #[test]
    fn removing_a_card_keeps_the_winner() {
        let mut composer = Composer { cards: vec![CatalogResult::default(); 5], forced: Some(3), ..Default::default() };
        composer.remove(1);
        assert_eq!(composer.forced, Some(2));
        composer.remove(2);
        assert_eq!((composer.forced, composer.cards.len()), (None, 3));
    }

    #[test]
    fn special_picks_and_friends_come_first() {
        let pick = |kind: &str, friend, expired, picked| WonderPick { kind: kind.into(), friend, expired, picked, ..Default::default() };
        let order = [
            pick("bonus", false, false, -1), pick("rare", false, false, -1), pick("player", true, false, -1),
            pick("player", false, false, -1), pick("player", true, true, -1), pick("bonus", false, false, 2),
        ];
        assert_eq!(order.map(|p| rank(&p)), [0, 1, 2, 3, 4, 5]);
        // A used pick stays last after its end.
        assert_eq!(rank(&pick("player", false, true, 2)), 5);
    }

    #[test]
    fn dates_become_seconds() {
        assert!((3598..=3600).contains(&seconds_left(&(chrono::Utc::now() + chrono::Duration::hours(1)).to_rfc3339())));
        assert!(seconds_left(&(chrono::Utc::now() - chrono::Duration::hours(1)).to_rfc3339()) <= -3600);
        assert_eq!(seconds_left(""), 0);
    }
}
