//! Pack Studio: what the next packs opened in local mode contain. One tile for
//! each kind of draw, beside the pack and an example of what it would give,
//! drawn like the game's screens. Five chosen cards have their own page, like
//! a composed Wonder Pick.

use crate::api::{Api, CatalogResult, IllegalPackRule, Pack, PackRule, PackSample, PackStudio, RuleSlot};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::app::PageEvent;
use crate::ui::card_library::{expansion_choice, CardLibrary, LibraryEvent};
use crate::ui::forms::{self, Choice, ChoiceState};
use crate::ui::game_icons;
use crate::ui::game_look::*;
use crate::ui::kit::{self, icon, pal, Kind};
use crate::ui::number_field::{NumberChanged, NumberField, Steps};
use crate::ui::tasks::{after, spawn_api};
use gpui_kit::component::input::{InputEvent, InputState};
use gpui_kit::component::select::SelectEvent;
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::time::Duration;

/// How packs are drawn.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Mode { Official, Table, Rarity, Cards, Custom }

impl Mode {
    fn of(rule: &PackRule) -> Self {
        match rule.mode.as_str() {
            "illegal" => Mode::Custom,
            _ if !locked(rule).is_empty() => Mode::Cards,
            "table" => Mode::Table,
            "rarity" => Mode::Rarity,
            _ => Mode::Official,
        }
    }

    fn key(self) -> &'static str { match self { Mode::Official => "official", Mode::Table => "table", Mode::Rarity => "rarity", Mode::Cards => "cards", Mode::Custom => "custom" } }
    fn title(self) -> String { t(&format!("packs.{}", self.key())) }
    fn hint(self) -> String { t(&format!("packs.{}Hint", self.key())) }
}

/// The cards a rule imposes.
fn locked(rule: &PackRule) -> Vec<String> {
    rule.packs.iter().flatten().next().into_iter().flatten().filter(|slot| slot.locked && !slot.card_id.is_empty()).map(|slot| slot.card_id.clone()).collect()
}

/// What a rule does, without the settings its kind of draw ignores: two rules
/// with the same essence give the same packs.
fn essence(rule: &PackRule) -> PackRule {
    let mode = Mode::of(rule);
    let mut kept = PackRule { mode: mode.key().into(), free_openings: rule.free_openings, fixed_seed: rule.fixed_seed, ..Default::default() };
    match mode {
        Mode::Official => {}
        Mode::Table => kept.table_kind = rule.table_kind.clone(),
        Mode::Rarity => kept.rarity = rule.rarity.clone(),
        Mode::Cards => (kept.target_pack_id, kept.packs) = (rule.target_pack_id.clone(), Some(vec![slots(&locked(rule))])),
        Mode::Custom => {
            kept.return_pack_count = rule.return_pack_count;
            let filters = &rule.illegal;
            let (mut expansions, mut rarities, mut kinds) = (filters.expansion_ids.clone().unwrap_or_default(), filters.rarities.clone().unwrap_or_default(), filters.card_kinds.clone().unwrap_or_default());
            expansions.sort();
            rarities.sort();
            kinds.sort();
            kept.illegal = IllegalPackRule { expansion_ids: Some(expansions), rarities: Some(rarities), card_kinds: Some(kinds), ..filters.clone() };
        }
    }
    kept
}

fn slots(cards: &[String]) -> Vec<RuleSlot> { cards.iter().map(|id| RuleSlot { card_id: id.clone(), locked: true }).collect() }

fn toggle<T: PartialEq>(values: &mut Option<Vec<T>>, value: T) {
    let values = values.get_or_insert_with(Vec::new);
    match values.iter().position(|v| *v == value) { Some(i) => { values.remove(i); } None => values.push(value) }
}

/// The values of every pack, each once, in the order of `known`.
fn offered(packs: &[Pack], known: &[&str], values: impl Fn(&Pack) -> &Option<Vec<String>>) -> Vec<String> {
    let mut all: Vec<String> = Vec::new();
    for value in packs.iter().flat_map(|pack| values(pack).iter().flatten()) { if !all.contains(value) { all.push(value.clone()) } }
    all.sort_by_key(|value| known.iter().position(|k| k == value).unwrap_or(known.len()));
    all
}

/// The kinds of packs, as the game names them.
const KINDS: [&str; 5] = ["normal", "plus1", "guarantee", "rare", "theme_rare"];

fn kind_choice(kind: &str, base: &str) -> Choice {
    let label = |key: &str| Choice::new(kind.to_owned(), t(key));
    match kind {
        "normal" => label("packs.kindNormal"),
        "plus1" => label("packs.kindPlus1"),
        "rare" => label("packs.kindRare"),
        "theme_rare" => label("packs.kindThemeRare"),
        // Four diamonds or more, drawn when the icons are imported.
        "guarantee" => { let diamonds = rarity_choice(400, base); if diamonds.pictures.is_empty() { label("packs.kindGuarantee") } else { Choice { value: kind.to_owned().into(), label: t("packs.orMore").into(), ..diamonds } } }
        _ => Choice::new(kind.to_owned(), kind.to_owned()),
    }
}

/// Cards in a row and their width, as large as the space allows.
fn arrange(count: usize, width: f32, height: f32, gap: f32) -> (usize, f32) {
    let ratio = CARD.1 / CARD.0;
    (3..=20).map(|columns| {
        let rows = count.max(1).div_ceil(columns) as f32;
        let across = (width - gap * (columns as f32 - 1.)) / columns as f32;
        let down = (height - gap * (rows - 1.)) / rows / ratio;
        (columns, across.min(down).floor())
    }).fold((3, 0.), |best, next| if next.1 > best.1 { next } else { best })
}

pub struct PacksPage {
    api: Api,
    studio: Option<PackStudio>,
    /// The rule the server follows.
    saved: PackRule,
    /// The settings shown; `rule` keeps those the mode uses.
    draft: PackRule,
    mode: Mode,
    /// The pack shown, by ID: the one that gets the five cards.
    pack: String,
    five: Vec<CatalogResult>,
    sample: Option<PackSample>,
    /// Cards the nonstandard rule shown can give, once the server counted them.
    pool: Option<i64>,
    pack_menu: ChoiceState,
    kind_menu: ChoiceState,
    rarity_menu: ChoiceState,
    /// Menus that add a filter to nonstandard packs.
    filter_expansion: ChoiceState,
    filter_rarity: ChoiceState,
    filter_kind: ChoiceState,
    seed: Entity<InputState>,
    /// The numbers of nonstandard packs, typed or set by their buttons.
    packs_field: Entity<NumberField>,
    cards_field: Entity<NumberField>,
    /// Set when the menus have to follow the draft, on render.
    pending_menus: bool,
    pending_seed: bool,
    /// The page where the five cards are chosen.
    library: Option<(Entity<CardLibrary>, Subscription)>,
    /// The rule shown was changed here and is not saved yet.
    unsaved: bool,
    saving: bool,
    error: String,
    _sample: Task<()>,
    _subs: Vec<Subscription>,
}

impl EventEmitter<PageEvent> for PacksPage {}

impl PacksPage {
    pub fn new(api: Api, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let mut menu = |searchable: bool| if searchable { forms::searchable_state(Vec::new(), window, cx) } else { forms::select_state(Vec::new(), "", window, cx) };
        let (pack_menu, kind_menu, rarity_menu) = (menu(true), menu(false), menu(false));
        let (filter_expansion, filter_rarity, filter_kind) = (menu(true), menu(false), menu(false));
        let seed = forms::text_state("", &t("packs.seedNone"), window, cx);
        // What a menu changes once a value is chosen.
        type Change = fn(&mut PacksPage, String);
        let changes: [(&ChoiceState, Change); 6] = [
            (&pack_menu, |this, value| this.pack = value),
            (&kind_menu, |this, value| (this.mode, this.draft.table_kind) = (Mode::Table, value)),
            (&rarity_menu, |this, value| (this.mode, this.draft.rarity) = (Mode::Rarity, value)),
            (&filter_expansion, |this, value| this.filter(|f| toggle(&mut f.expansion_ids, value))),
            (&filter_rarity, |this, value| if let Ok(value) = value.parse() { this.filter(|f| toggle(&mut f.rarities, value)) }),
            (&filter_kind, |this, value| this.filter(|f| toggle(&mut f.card_kinds, value))),
        ];
        let mut subs: Vec<Subscription> = changes.into_iter().map(|(menu, change)| cx.subscribe(menu, move |this: &mut Self, _, event: &SelectEvent<_>, cx| {
            let SelectEvent::Confirm(Some(value)) = event else { return };
            if value.is_empty() { return }
            this.edit(cx, |this| change(this, value.to_string()));
        })).collect();
        subs.push(cx.subscribe(&seed, |this: &mut Self, seed, event: &InputEvent, cx| if matches!(event, InputEvent::Change) {
            let seed = forms::text(&seed, cx).trim().parse().ok();
            if seed != this.draft.fixed_seed { this.edit(cx, |this| this.draft.fixed_seed = seed) }
        }));
        let list = Steps::List((1..=10).collect());
        let packs_field = cx.new(|cx| NumberField::new(["fewer-packs", "more-packs"], list.clone(), window, cx));
        let cards_field = cx.new(|cx| NumberField::new(["fewer-cards", "more-cards"], list, window, cx));
        subs.push(cx.subscribe(&packs_field, |this: &mut Self, _, event: &NumberChanged, cx| { let count = event.0; this.edit(cx, |this| (this.mode, this.draft.return_pack_count) = (Mode::Custom, count)) }));
        subs.push(cx.subscribe(&cards_field, |this: &mut Self, _, event: &NumberChanged, cx| { let count = event.0; this.edit(cx, |this| this.filter(|f| f.card_count = count)) }));
        let page = PacksPage {
            api, studio: None, saved: PackRule::default(), draft: PackRule::default(), mode: Mode::Official, pack: String::new(), five: Vec::new(), sample: None, pool: None,
            pack_menu, kind_menu, rarity_menu, filter_expansion, filter_rarity, filter_kind, seed, packs_field, cards_field, pending_menus: false, pending_seed: false,
            library: None, unsaved: false, saving: false, error: String::new(), _sample: Task::ready(()), _subs: subs,
        };
        spawn_api(cx, &page.api, |api| {
            let studio = api.pack_studio()?;
            let mut five = Vec::new();
            for id in locked(&studio.rule) { five.extend(api.cards(&id, "")?.into_iter().find(|card| card.id == id)) }
            Ok((studio, five))
        }, |this: &mut Self, result, cx| match result {
            Ok((studio, five)) => this.open(studio, five, cx),
            Err(error) => cx.emit(PageEvent::Error(error.to_string())),
        });
        page
    }

    /// Shows the rule in force.
    fn open(&mut self, studio: PackStudio, five: Vec<CatalogResult>, cx: &mut Context<Self>) {
        let rule = studio.rule.clone();
        let known = |id: &str| studio.packs.iter().any(|pack| pack.id == id);
        // Without a chosen pack, the latest one with several kinds of draws.
        let latest = studio.packs.iter().find(|pack| pack.on_sale && pack.table_kinds.as_ref().is_some_and(|kinds| kinds.len() > 1)).or(studio.packs.first());
        self.pack = if known(&rule.target_pack_id) { rule.target_pack_id.clone() } else { latest.map(|pack| pack.id.clone()).unwrap_or_default() };
        (self.mode, self.five) = (Mode::of(&rule), five);
        self.draft = rule.clone();
        if !KINDS.contains(&self.draft.table_kind.as_str()) || self.mode != Mode::Table { self.draft.table_kind = "rare".into() }
        if self.draft.rarity.is_empty() { self.draft.rarity = "AR".into() }
        if self.mode != Mode::Custom { self.draft.return_pack_count = 10 }
        self.draft.return_pack_count = studio.limits.nearest(self.draft.return_pack_count);
        let filters = &mut self.draft.illegal;
        filters.card_count = if filters.card_count == 0 { CARDS as i64 } else { filters.card_count.clamp(1, studio.limits.max_cards) };
        (self.saved, self.studio) = (rule, Some(studio));
        self.pending_seed = true;
        self.refresh(cx);
    }

    /// The rule the page describes.
    fn rule(&self) -> PackRule {
        let mode = match self.mode { Mode::Official => "official", Mode::Rarity => "rarity", Mode::Custom => "illegal", Mode::Table | Mode::Cards => "table" };
        let mut rule = PackRule { mode: mode.into(), target_pack_id: String::new(), packs: None, updated_at: None, ..self.draft.clone() };
        if self.mode == Mode::Cards {
            let kinds = self.shown().and_then(|pack| pack.table_kinds.clone()).unwrap_or_default();
            rule.table_kind = kinds.iter().find(|kind| *kind == "normal").or(kinds.first()).cloned().unwrap_or_default();
            rule.target_pack_id = self.pack.clone();
            rule.packs = Some(vec![slots(&self.five_ids())]);
        }
        if self.mode != Mode::Custom { rule.return_pack_count = 1 }
        rule
    }

    fn five_ids(&self) -> Vec<String> { self.five.iter().map(|card| card.id.clone()).collect() }
    fn shown(&self) -> Option<&Pack> { self.studio.as_ref()?.packs.iter().find(|pack| pack.id == self.pack) }

    /// Changes the filters of nonstandard packs, and selects them.
    fn filter(&mut self, change: impl FnOnce(&mut IllegalPackRule)) {
        self.mode = Mode::Custom;
        change(&mut self.draft.illegal);
    }

    /// Changes what the page describes: the game follows at once.
    fn edit(&mut self, cx: &mut Context<Self>, change: impl FnOnce(&mut Self)) {
        change(self);
        self.unsaved = true;
        self.refresh(cx);
    }

    /// Shows the rule, saves it if it changed and draws an example of it.
    fn refresh(&mut self, cx: &mut Context<Self>) {
        self.pending_menus = true;
        self.pool = None;
        self.error.clear();
        if let Some((library, _)) = &self.library {
            let (ids, full) = (self.five_ids(), self.five.len() == CARDS);
            library.update(cx, |library, cx| library.set_chosen(ids, full, cx));
        }
        cx.notify();
        self._sample = after(cx, Duration::from_millis(120), |this: &mut Self, cx| {
            this.save(cx);
            if this.mode == Mode::Cards || this.pack.is_empty() { return }
            let (rule, pack) = (this.rule(), this.pack.clone());
            let asked = (rule.clone(), pack.clone());
            spawn_api(cx, &this.api, move |api| api.sample_pack(&rule, &pack), move |this: &mut Self, result, cx| {
                if (this.rule(), this.pack.clone()) != asked { return }
                match result {
                    Ok(sample) => {
                        (this.pool, this.sample) = (Some(sample.pool), Some(sample));
                        this.save(cx);
                    }
                    Err(error) => this.error = error.to_string(),
                }
            });
        });
    }

    /// Why the rule shown cannot be followed.
    fn missing(&self) -> Option<String> {
        match (self.mode, self.pool) {
            (Mode::Cards, _) => match CARDS - self.five.len().min(CARDS) { 0 => None, 1 => Some(t("wonder.missingOne")), n => Some(tf("wonder.missingCards", &[("count", &n)])) },
            (Mode::Custom, Some(0)) => Some(t("packs.poolEmpty")),
            (Mode::Custom, Some(pool)) if !self.draft.illegal.allow_duplicates && self.draft.illegal.card_count > pool => Some(t("packs.poolTooSmall")),
            _ => None,
        }
    }

    /// Saves the rule shown once it is complete. Until then, and while a
    /// nonstandard rule is being counted, the game keeps the previous one.
    fn save(&mut self, cx: &mut Context<Self>) {
        let counting = self.mode == Mode::Custom && self.pool.is_none();
        if !self.unsaved || self.saving || counting || self.missing().is_some() { return }
        self.unsaved = false;
        let rule = self.rule();
        if essence(&rule) == essence(&self.saved) { return }
        self.saving = true;
        spawn_api(cx, &self.api, move |api| api.save_pack_rule(&rule), |this: &mut Self, result, cx| {
            this.saving = false;
            match result {
                Ok(rule) => this.saved = rule,
                Err(error) => this.error = error.to_string(),
            }
            // Something may have changed meanwhile.
            this.save(cx);
        });
    }

    fn open_library(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let expansion = self.shown().map(|pack| pack.expansion_id.clone()).unwrap_or_default();
        let library = cx.new(|cx| CardLibrary::new(self.api.clone(), &expansion, window, cx));
        let events = cx.subscribe(&library, |this: &mut Self, _, event: &LibraryEvent, cx| match event {
            LibraryEvent::Picked(card) => { let card = card.clone(); this.edit(cx, |this| if this.five.len() < CARDS { this.five.push(card) }) }
            LibraryEvent::Error(error) => { this.error = error.clone(); cx.notify() }
        });
        self.library = Some((library, events));
        self.edit(cx, |this| this.mode = Mode::Cards);
    }

    fn sync_menus(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let Some(studio) = &self.studio else { return };
        let base = self.api.base.clone();
        let codes = RARITIES.map(|rarity| rarity.1);
        let packs = studio.packs.iter().map(|pack| expansion_choice(&pack.id, &pack.name, &pack.logo_url, &base)).collect();
        forms::set_choices(&self.pack_menu, packs, &self.pack, window, cx);
        let kinds = offered(&studio.packs, &KINDS, |pack| &pack.table_kinds).iter().map(|kind| kind_choice(kind, &base)).collect();
        forms::set_choices(&self.kind_menu, kinds, &self.draft.table_kind, window, cx);
        let rarities = offered(&studio.packs, &codes, |pack| &pack.rarities).into_iter().map(|code| {
            let known = RARITIES.iter().find(|rarity| rarity.1 == code).map(|rarity| rarity_choice(rarity.0, &base));
            Choice { value: code.clone().into(), ..known.unwrap_or_else(|| Choice::new(code.clone(), code)) }
        }).collect();
        forms::set_choices(&self.rarity_menu, rarities, &self.draft.rarity, window, cx);

        let limits = &studio.limits;
        self.packs_field.update(cx, |field, cx| field.show(self.draft.return_pack_count, Steps::List(limits.pack_counts.clone()), cx));
        self.cards_field.update(cx, |field, cx| field.show(self.draft.illegal.card_count, Steps::Range { min: 1, max: limits.max_cards, step: 1 }, cx));

        // The filter menus stay on their first line, which names what they add.
        let filters = &self.draft.illegal;
        let first = |none: bool, all: &str, add: &str| std::iter::once(Choice::new("", t(if none { all } else { add })));
        let chosen = |list: &Option<Vec<String>>, id: &String| list.as_ref().is_some_and(|list| list.contains(id));
        let expansions = first(filters.expansion_ids.iter().flatten().next().is_none(), "wonder.allExpansions", "packs.addExpansion")
            .chain(studio.filters.expansions.iter().flatten().filter(|e| !chosen(&filters.expansion_ids, &e.id)).map(|e| expansion_choice(&e.id, &e.name, &e.logo_url, &base))).collect();
        forms::set_choices(&self.filter_expansion, expansions, "", window, cx);
        let rarities = first(filters.rarities.iter().flatten().next().is_none(), "wonder.allRarities", "packs.addRarity")
            .chain(studio.filters.rarities.iter().flatten().filter(|r| !filters.rarities.iter().flatten().any(|v| *v == r.value)).map(|r| rarity_choice(r.value, &base))).collect();
        forms::set_choices(&self.filter_rarity, rarities, "", window, cx);
        let kinds = first(filters.card_kinds.iter().flatten().next().is_none(), "packs.allCardKinds", "packs.addCardKind")
            .chain(studio.filters.card_kinds.iter().flatten().filter(|k| !chosen(&filters.card_kinds, k)).map(|k| Choice::new(k.clone(), card_kind(k)))).collect();
        forms::set_choices(&self.filter_kind, kinds, "", window, cx);
    }
}

fn card_kind(kind: &str) -> String { match kind { "pokemon" => t("packs.pokemon"), "trainer" => t("packs.trainer"), _ => kind.to_owned() } }

/// The pictures of a menu entry, for a chosen filter.
fn pictures(choice: &Choice) -> Option<Div> {
    let (width, height) = choice.picture_size;
    (!choice.pictures.is_empty()).then(|| div().flex().flex_none().items_center().children(choice.pictures.iter().map(|picture| img(SharedString::from(picture.0.clone())).w(px(width)).h(px(height)).object_fit(ObjectFit::Contain))))
}

impl PacksPage {
    /// The pack and what it gives: an example, or the five cards.
    fn render_pack(&self, side: f32, height: f32, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        const ART: f32 = 150.;
        let k = Scale(side / 686.);
        let pack = self.shown().cloned().unwrap_or_default();
        let cards = if self.mode == Mode::Cards { self.five.clone() } else { self.sample.as_ref().map(|s| s.cards.clone()).unwrap_or_default() };
        let places = if self.mode == Mode::Cards { CARDS } else { cards.len().max(CARDS) };

        // The game's picture leaves empty room at both sides of the pack.
        let art = div().relative().flex_none().w(px(ART * 0.58)).h(px(ART)).overflow_hidden()
            .child(div().absolute().top_0().left(px(-ART * 0.21)).size(px(ART)).flex().child(if pack.image_url.is_empty() { icon("pack-studio", ART * 0.4, look.soft).m_auto().into_any_element() } else { kit::remote_image(&pack.image_url, &self.api.base, p) }));
        let top = div().flex().items_center().gap(px(14.)).child(art)
            .child(div().flex_1().min_w_0().flex().flex_col().gap(px(14.))
                .when(!pack.logo_url.is_empty(), |d| d.child(div().h(px(78.)).w_full().flex().child(kit::remote_image(&pack.logo_url, &self.api.base, p))))
                .child(forms::select(&self.pack_menu).menu_width(px(460.)).menu_max_h(px(480.)).search_placeholder(t("packs.searchPack"))));

        let gap = if places > 20 { 4. } else { 9. };
        let room = (side - 28. - 28., (height - 28. - ART - 12. - 28. - 12. - 36. - 44.).max(150.));
        let (columns, width) = arrange(places, room.0, room.1, gap);
        let size = |d: Div| d.relative().flex_none().w(px(width)).h(px(width * CARD.1 / CARD.0));
        let small = Scale(width / CARD.0);
        let grid = (0..places).map(|i| match cards.get(i) {
            Some(card) => {
                let label = card.name.clone();
                size(div()).id(("card", i)).child(card_art(&card.image_url, &self.api.base, false, small, look, p))
                    .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
                    .when(self.mode == Mode::Cards, |d| d.child(remove_cross(("remove", i), look, p).absolute().bottom(px(-6.)).right(px(-6.))
                        .on_click(cx.listener(move |this, _, _, cx| this.edit(cx, |this| { this.five.remove(i); })))))
                    .into_any_element()
            }
            None if self.mode == Mode::Cards => size(div()).id(("empty", i)).flex().items_center().justify_center().rounded(small.u(12.)).border_2().border_dashed().border_color(p.control_border)
                .child(icon("plus", 44. * small.0, p.muted))
                .when(self.library.is_none(), |d| d.cursor_pointer().hover({ let c = p.brand; move |s| s.border_color(c) }).on_click(cx.listener(|this, _, window, cx| this.open_library(window, cx))))
                .into_any_element(),
            None => size(div()).child(kit::skeleton(p).size_full()).into_any_element(),
        }).collect::<Vec<_>>();
        let grid = div().flex().flex_wrap().justify_center().gap(px(gap)).max_w(px(columns as f32 * (width + gap) - gap + 1.)).children(grid);
        let foot = div().flex().items_center().justify_between().h(px(36.)).pl(px(6.))
            .child(div().text_size(px(12.5)).font_weight(FontWeight::SEMIBOLD).text_color(p.muted).child(t(if self.mode == Mode::Cards { "packs.yourCards" } else { "packs.example" })))
            .child(if self.mode != Mode::Cards {
                kit::button("another", Kind::Quiet, t("packs.another"), Some("refresh-cw"), self.draft.fixed_seed.is_some(), p)
                    .when(self.draft.fixed_seed.is_none(), |d| d.on_click(cx.listener(|this, _, _, cx| this.refresh(cx))))
            } else if self.library.is_none() {
                kit::button("choose", Kind::Quiet, t("packs.chooseCards"), Some("wallet-cards"), false, p).on_click(cx.listener(|this, _, window, cx| this.open_library(window, cx)))
            } else { div().id("none") });

        // A pack without the draw asked for is opened normally.
        let lacks = |values: &Option<Vec<String>>, value: &str| !values.iter().flatten().any(|v| v == value);
        let note = match self.mode {
            Mode::Cards => "packs.othersNote",
            Mode::Table if lacks(&pack.table_kinds, &self.draft.table_kind) => "packs.fallbackNote",
            Mode::Rarity if lacks(&pack.rarities, &self.draft.rarity) => "packs.fallbackNote",
            _ => "packs.everyoneNote",
        };
        let live = essence(&self.saved) == essence(&self.rule());
        let status = match self.missing() {
            Some(missing) => div().flex().flex_col().items_center()
                .child(div().text_size(px(13.)).font_weight(FontWeight::SEMIBOLD).text_color(if self.mode == Mode::Cards { p.ink } else { p.danger }).child(missing))
                .child(t("packs.untilComplete")),
            None => div().flex().items_center().justify_center().gap(px(8.))
                .child(div().size(px(18.)).flex().flex_none().items_center().justify_center().rounded_full().bg(cyan()).when(!live, |d| d.opacity(0.35)).child(icon("check", 12., white())))
                .child(div().child(t(note))),
        };
        div().w(px(side)).flex_none().flex().flex_col().gap(px(12.))
            .child(div().flex().flex_col().gap(px(12.)).p(px(14.)).rounded(k.u(48.)).bg(look.panel).shadow(k.raised(look, 16.))
                .child(top)
                .child(div().relative().rounded(k.u(40.)).p(px(14.)).flex().justify_center().shadow(k.sunk(look)).child(grid))
                .child(foot))
            .child(status.w_full().text_center().text_size(px(12.)).text_color(p.muted))
    }

    /// A kind of draw: clicking anywhere on its tile selects it.
    fn tile(&self, mode: Mode, glyph: AnyElement, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Stateful<Div> {
        let selected = self.mode == mode;
        let live = Mode::of(&self.saved) == mode;
        panel(p).id(mode.key()).flex_1().min_w(px(260.)).px(px(14.)).py(px(12.)).gap(px(10.)).cursor_pointer()
            .when(selected, |d| d.shadow(chosen_frame(Scale(0.42))))
            .when(!selected, |d| d.hover({ let c = p.control_border; move |s| s.border_color(c) }))
            .on_click(cx.listener(move |this, _, _, cx| if this.mode != mode { this.edit(cx, |this| this.mode = mode) }))
            .child(div().flex().items_center().gap(px(11.))
                .child(div().size(px(36.)).flex().flex_none().items_center().justify_center().rounded_full().bg(look.panel).shadow(Scale(0.5).raised(look, 7.)).child(glyph))
                .child(div().flex_1().min_w_0()
                    .child(div().text_size(px(14.)).font_weight(FontWeight::SEMIBOLD).child(mode.title()))
                    .child(div().text_size(px(11.5)).line_height(px(15.)).text_color(p.muted).child(mode.hint())))
                .when(live, |d| d.child(div().flex_none().px(px(9.)).py(px(2.)).rounded_full().bg(cyan()).text_color(white()).text_size(px(11.)).font_weight(FontWeight::BOLD).child(t("packs.live")))))
    }

    fn render_custom(&self, studio: &PackStudio, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Stateful<Div> {
        let filters = &self.draft.illegal;
        let number = |title: &str, field: &Entity<NumberField>| div().flex().items_center().gap(px(10.))
            .child(div().flex_1().min_w_0().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).child(t(title))).child(field.clone());
        let (boosters, cards) = (number("packs.boosters", &self.packs_field), number("packs.cardsPerPack", &self.cards_field));
        let raise = div().id("raise-limits").self_start().text_size(px(12.)).text_color(p.muted).underline().cursor_pointer()
            .hover({ let c = p.brand; move |s| s.text_color(c) }).child(t("packs.raiseLimits"))
            .on_click(cx.listener(|_, _, _, cx| { cx.stop_propagation(); cx.emit(PageEvent::GameMod("boosters")) }));
        let duplicates = div().flex().items_center().gap(px(10.))
            .child(div().flex_1().min_w_0().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).child(t("packs.duplicates")))
            .child(kit::switch("duplicates", filters.allow_duplicates, p).on_click(cx.listener(|this, _, _, cx| { cx.stop_propagation(); this.edit(cx, |this| this.filter(|f| f.allow_duplicates = !f.allow_duplicates)) })));

        // The chosen filters, each with a cross.
        let base = &self.api.base;
        let mut chips: Vec<Stateful<Div>> = Vec::new();
        let chip = |id: String, choice: Choice| {
            let shown = pictures(&choice).map(IntoElement::into_any_element).unwrap_or_else(|| div().child(choice.label.clone()).into_any_element());
            let label = choice.label.clone();
            div().id(SharedString::from(id)).h(px(28.)).pl(px(10.)).pr(px(8.)).flex().flex_none().items_center().gap(px(6.)).rounded_full().bg(p.surface_raised).text_size(px(12.)).cursor_pointer()
                .hover({ let c = p.surface_hover; move |s| s.bg(c) }).child(shown).child(icon("x", 11., p.muted))
                .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
        };
        for id in filters.expansion_ids.iter().flatten().cloned() {
            let known = studio.filters.expansions.iter().flatten().find(|e| e.id == id);
            let choice = known.map_or_else(|| Choice::new(id.clone(), id.clone()), |e| Choice { picture_size: (50., 22.), ..expansion_choice(&e.id, &e.name, &e.logo_url, base) });
            chips.push(chip(format!("without-{id}"), choice).on_click(cx.listener(move |this, _, _, cx| { let id = id.clone(); this.edit(cx, |this| this.filter(|f| toggle(&mut f.expansion_ids, id))) })));
        }
        for value in filters.rarities.iter().flatten().copied() {
            chips.push(chip(format!("without-{value}"), rarity_choice(value, base)).on_click(cx.listener(move |this, _, _, cx| this.edit(cx, |this| this.filter(|f| toggle(&mut f.rarities, value))))));
        }
        for kind in filters.card_kinds.iter().flatten().cloned() {
            chips.push(chip(format!("without-{kind}"), Choice::new(kind.clone(), card_kind(&kind))).on_click(cx.listener(move |this, _, _, cx| { let kind = kind.clone(); this.edit(cx, |this| this.filter(|f| toggle(&mut f.card_kinds, kind))) })));
        }
        let pool = self.sample.as_ref().filter(|_| self.mode == Mode::Custom).map(|sample| sample.pool);
        let menu = |state: &ChoiceState| div().flex_1().min_w(px(170.)).child(forms::select(state).menu_width(px(330.)).menu_max_h(px(420.)).search_placeholder(t("wonder.searchExpansion")));
        self.tile(Mode::Custom, icon("settings", 20., look.soft).into_any_element(), look, p, cx)
            .child(div().flex().flex_wrap().gap_x(px(28.)).gap_y(px(8.)).children([boosters, cards].map(|d| d.flex_1().min_w(px(200.)))).child(duplicates.flex_none().w(px(170.))))
            .child(raise)
            .child(div().flex().flex_wrap().gap(px(10.)).child(menu(&self.filter_expansion)).child(menu(&self.filter_rarity)).child(menu(&self.filter_kind)))
            .child(div().flex().flex_wrap().items_center().gap(px(6.)).min_h(px(28.)).children(chips)
                .children(pool.map(|pool| div().ml_auto().text_size(px(12.)).font_weight(FontWeight::SEMIBOLD).text_color(if self.missing().is_some() { p.danger } else { p.muted })
                    .child(if pool == 1 { t("packs.poolOne") } else { tf("packs.pool", &[("count", &pool)]) }))))
    }

    fn render_tiles(&self, studio: &PackStudio, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let glyph = |name: &str| icon(name, 20., look.soft).into_any_element();
        let star = |name: &str, stand_in: &str| div().size(px(26.)).flex().items_center().justify_center().child(match game_icons::small_picture(name, &self.api.base) {
            Some(url) => img(SharedUri::from(url)).size_full().object_fit(ObjectFit::Contain).into_any_element(),
            None => icon(stand_in, 20., look.soft).into_any_element(),
        }).into_any_element();
        let row = || div().flex().flex_wrap().gap(px(12.));
        let chosen = self.five.iter().map(|card| div().flex_none().w(px(28.)).h(px(39.)).flex().child(kit::remote_image(&card.image_url, &self.api.base, p)));
        let official = self.tile(Mode::Official, glyph("pack-studio"), look, p, cx);
        let table = self.tile(Mode::Table, star("cmn_icn_rarity_03", "award"), look, p, cx).child(forms::select(&self.kind_menu));
        let rarity = self.tile(Mode::Rarity, star("cmn_icn_rarity_04", "items"), look, p, cx).child(forms::select(&self.rarity_menu).menu_max_h(px(460.)));
        let cards = self.tile(Mode::Cards, glyph("wallet-cards"), look, p, cx).child(div().flex().items_center().gap(px(5.)).min_h(px(40.)).children(chosen)
            .child(kit::button("pick-cards", Kind::Secondary, t(if self.five.is_empty() { "packs.chooseCards" } else { "packs.changeCards" }), None, false, p).ml_auto().min_h(px(36.)).text_size(px(12.5))
                .on_click(cx.listener(|this, _, window, cx| { cx.stop_propagation(); this.open_library(window, cx) }))));
        let option = || panel(p).flex_1().min_w(px(260.)).px(px(14.)).py(px(10.)).justify_center();
        let free = kit::switch("free", self.draft.free_openings, p).on_click(cx.listener(|this, _, _, cx| this.edit(cx, |this| this.draft.free_openings = !this.draft.free_openings)));
        div().flex().flex_col().gap(px(12.))
            .child(row().child(official).child(cards))
            .child(row().child(table).child(rarity))
            .child(self.render_custom(studio, look, p, cx).w_full())
            .child(div().pt(px(6.)).text_size(px(12.5)).font_weight(FontWeight::SEMIBOLD).text_color(p.muted).child(t("packs.always")))
            .child(row()
                .child(option().child(switch_row(None, t("packs.free"), t("packs.freeHint"), free, p)))
                .child(option().child(div().flex().items_center().gap(px(10.))
                    .child(div().flex_1().min_w_0().child(div().text_size(px(13.)).font_weight(FontWeight::SEMIBOLD).child(t("packs.seed"))).child(div().text_size(px(11.5)).text_color(p.muted).child(t("packs.seedHint"))))
                    .child(div().w(px(120.)).flex_none().child(forms::input(&self.seed))))))
    }
}

impl Render for PacksPage {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        let look = Look::new(&p, game_icons::font(cx));
        if std::mem::take(&mut self.pending_menus) { self.sync_menus(window, cx) }
        if std::mem::take(&mut self.pending_seed) { forms::set_text(&self.seed, &self.draft.fixed_seed.map(|seed| seed.to_string()).unwrap_or_default(), window, cx) }
        const GAP: f32 = 30.;
        let width = (kit::width(cx) - kit::sidebar_width(cx) - 56.).clamp(600., 1360.);
        // The application's top bar, the header and its line take the rest.
        let height = f32::from(window.viewport_size().height) - 69. - HEADER - 4. - 2. * PAGE_MARGIN;
        let side = (width * 0.36).clamp(280., 440.).floor();
        let status = capsule("check", cyan(), if self.studio.is_some() { tf("packs.inGame", &[("mode", &Mode::of(&self.saved).title())]) } else { String::new() }, &look);
        let title = t(if self.library.is_some() { "packs.cards" } else { "packs.title" });
        let head = header(title, HEADER, status, &look, &p)
            .when(self.library.is_some(), |d| d.child(header_side(HEADER).left(px(28.)).child(kit::button("back", Kind::Secondary, t("wonder.back"), Some("chevron-left"), false, &p)
                .on_click(cx.listener(|this, _, _, cx| { this.library = None; cx.notify() })))));
        let page = div().size_full().flex().flex_col().bg(p.paper).text_color(p.ink).child(head)
            .when(!self.error.is_empty(), |d| d.child(div().px(px(28.)).pt(px(16.)).child(error_box(&self.error))));
        let Some(studio) = self.studio.clone() else {
            return page.child(div().py(px(60.)).flex().items_center().justify_center().gap(px(12.)).text_color(p.muted).child(kit::spinner(18., p.muted)).child(t("common.loading")));
        };
        let left = self.render_pack(side, height, &look, &p, cx);
        if let Some((library, _)) = &self.library {
            library.update(cx, |library, _| library.width = width - side - GAP);
            return page.child(div().flex_1().min_h_0().w(px(width)).mx_auto().py(px(PAGE_MARGIN)).flex().gap(px(GAP)).child(left).child(div().flex_1().min_w_0().h_full().child(library.clone())));
        }
        let tiles = self.render_tiles(&studio, &look, &p, cx);
        page.child(div().id("packs").flex_1().min_h_0().overflow_y_scroll()
            .child(div().w(px(width)).mx_auto().py(px(PAGE_MARGIN)).flex().items_start().gap(px(GAP)).child(left).child(div().flex_1().min_w_0().child(tiles))))
    }
}

#[cfg(test)]
mod tests {
    use super::{arrange, essence, slots, IllegalPackRule, Mode, PackRule, CARD};

    fn rule(mode: &str) -> PackRule { PackRule { mode: mode.into(), ..Default::default() } }

    #[test]
    fn a_rule_tells_its_kind_of_draw() {
        assert_eq!([Mode::of(&rule("official")), Mode::of(&rule("table")), Mode::of(&rule("rarity")), Mode::of(&rule("illegal"))], [Mode::Official, Mode::Table, Mode::Rarity, Mode::Custom]);
        // Five locked cards are saved as a table whose cards are all imposed.
        assert_eq!(Mode::of(&PackRule { packs: Some(vec![slots(&["A".into()])]), ..rule("table") }), Mode::Cards);
        assert_eq!(Mode::of(&PackRule { packs: Some(vec![Vec::new()]), ..rule("table") }), Mode::Table);
    }

    #[test]
    fn settings_a_draw_ignores_do_not_make_another_rule() {
        let official = PackRule { rarity: "UR".into(), return_pack_count: 10, packs: Some(vec![Vec::new()]), ..rule("official") };
        assert_eq!(essence(&official), essence(&rule("official")));
        assert_ne!(essence(&PackRule { free_openings: true, ..rule("official") }), essence(&rule("official")));
        let custom = |rarities: Option<Vec<i64>>| PackRule { illegal: IllegalPackRule { rarities, ..Default::default() }, ..rule("illegal") };
        assert_eq!(essence(&custom(Some(vec![500, 100]))), essence(&custom(Some(vec![100, 500]))));
        assert_eq!(essence(&custom(None)), essence(&custom(Some(Vec::new()))));
        assert_ne!(essence(&custom(None)), essence(&custom(Some(vec![100]))));
    }

    #[test]
    fn cards_fill_the_space() {
        assert_eq!(arrange(5, 330., 400., 9.).0, 3);
        // Eleven cards need more columns to stay within the height.
        let (columns, width) = arrange(11, 330., 340., 9.);
        assert!(columns >= 4 && width * columns as f32 <= 330. && width * CARD.1 / CARD.0 * 11usize.div_ceil(columns) as f32 <= 340.);
    }
}
