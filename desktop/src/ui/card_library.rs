//! The cards to choose from: a search, menus of expansions and rarities, and
//! the pages of cards in the order of their numbers. Clicking a card gives it
//! to the page that shows the library.

use crate::api::{Api, CardPage, CatalogResult};
use crate::i18n::{t, tf};
use crate::ui::forms::{self, Choice, ChoiceState, Picture};
use crate::ui::game_look::{cyan, rarity_choice, CARD};
use crate::ui::kit::{self, pal, Kind};
use crate::ui::tasks::{after, spawn_api};
use gpui_kit::component::input::{InputEvent, InputState};
use gpui_kit::component::select::SelectEvent;
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::time::Duration;

pub enum LibraryEvent {
    Picked(CatalogResult),
    Error(String),
}

pub struct CardLibrary {
    api: Api,
    query: Entity<InputState>,
    rarity: ChoiceState,
    expansion: ChoiceState,
    /// What the menus filter: an expansion and a rarity, or everything.
    filter: (String, i64),
    page: i64,
    cards: Option<CardPage>,
    /// The cards chosen so far, and whether no other can be added.
    chosen: Vec<String>,
    full: bool,
    /// Width of the library, which decides how many cards a row has.
    pub width: f32,
    /// Set when the menus have to follow the filters, on render.
    pending_filters: bool,
    _debounce: Task<()>,
    _subs: Vec<Subscription>,
}

impl EventEmitter<LibraryEvent> for CardLibrary {}

/// An expansion in a menu, with its logo.
pub fn expansion_choice(id: &str, name: &str, logo: &str, base: &str) -> Choice {
    let choice = Choice::new(id.to_owned(), name.to_owned());
    if logo.is_empty() { choice } else { choice.pictured(vec![Picture(format!("{base}{logo}"))], (66., 29.)) }
}

impl CardLibrary {
    /// Opens on the cards of an expansion, or on every card.
    pub fn new(api: Api, expansion: &str, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let query = forms::text_state("", &t("wonder.searchCard"), window, cx);
        let rarity = forms::select_state(vec![Choice::new("0", t("wonder.allRarities"))], "0", window, cx);
        let menu = forms::searchable_state(vec![Choice::new("", t("wonder.allExpansions"))], window, cx);
        let subs = vec![
            cx.subscribe(&query, |this: &mut Self, _, event: &InputEvent, cx| if matches!(event, InputEvent::Change) { this.page = 1; this.load(180, cx) }),
            cx.subscribe(&menu, |this: &mut Self, _, event: &SelectEvent<_>, cx| {
                let SelectEvent::Confirm(value) = event;
                (this.filter.0, this.page) = (value.as_ref().map(|v| v.to_string()).unwrap_or_default(), 1);
                this.load(0, cx);
            }),
            cx.subscribe(&rarity, |this: &mut Self, _, event: &SelectEvent<_>, cx| {
                let SelectEvent::Confirm(value) = event;
                (this.filter.1, this.page) = (value.as_ref().and_then(|v| v.parse().ok()).unwrap_or(0), 1);
                this.load(0, cx);
            }),
        ];
        let mut library = CardLibrary {
            api, query, rarity, expansion: menu, filter: (expansion.to_owned(), 0), page: 1, cards: None, chosen: Vec::new(), full: false, width: 0.,
            pending_filters: false, _debounce: Task::ready(()), _subs: subs,
        };
        library.load(0, cx);
        library
    }

    pub fn set_chosen(&mut self, chosen: Vec<String>, full: bool, cx: &mut Context<Self>) {
        (self.chosen, self.full) = (chosen, full);
        cx.notify();
    }

    fn load(&mut self, delay: u64, cx: &mut Context<Self>) {
        self._debounce = after(cx, Duration::from_millis(delay), |this: &mut Self, cx| {
            let (query, (expansion, rarity), page) = (forms::text(&this.query, cx), this.filter.clone(), this.page);
            let asked = (query.clone(), this.filter.clone(), page);
            spawn_api(cx, &this.api, move |api| api.numbered_card_page(&query, &expansion, rarity, page), move |this: &mut Self, result, cx| {
                if (forms::text(&this.query, cx), this.filter.clone(), this.page) != asked { return }
                match result {
                    Ok(cards) => {
                        this.pending_filters |= this.cards.is_none();
                        this.cards = Some(cards);
                    }
                    Err(error) => cx.emit(LibraryEvent::Error(error.to_string())),
                }
            });
        });
    }

    fn turn(&mut self, delta: i64, cx: &mut Context<Self>) { self.page += delta; self.load(0, cx) }

    fn sync_menus(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let Some(cards) = &self.cards else { return };
        let choices = std::iter::once(Choice::new("0", t("wonder.allRarities"))).chain(cards.rarities.iter().flatten().map(|r| rarity_choice(*r, &self.api.base))).collect();
        forms::set_choices(&self.rarity, choices, &self.filter.1.to_string(), window, cx);
        let choices = std::iter::once(Choice::new("", t("wonder.allExpansions")))
            .chain(cards.expansions.iter().flatten().map(|e| expansion_choice(&e.id, if e.long_name.is_empty() { &e.name } else { &e.long_name }, &e.logo_url, &self.api.base))).collect();
        forms::set_choices(&self.expansion, choices, &self.filter.0, window, cx);
    }
}

impl Render for CardLibrary {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = &pal(cx);
        if std::mem::take(&mut self.pending_filters) { self.sync_menus(window, cx) }
        let columns = (self.width / 124.).floor().clamp(2., 12.) as u16;
        let grid = || div().grid().grid_cols(columns).gap(px(9.)).p(px(4.));
        let (page, pages) = self.cards.as_ref().map_or((1, 1), |l| (l.page, l.total_pages.max(1)));
        let cards = match &self.cards {
            None => grid().children((0..columns * 3).map(|_| kit::skeleton(p).aspect_ratio(CARD.0 / CARD.1))),
            Some(cards) if cards.items.iter().flatten().next().is_none() => div().py(px(40.)).text_center().text_size(px(13.)).text_color(p.muted).child(t("wonder.noCard")),
            Some(cards) => grid().children(cards.items.clone().unwrap_or_default().into_iter().map(|card| {
                let count = self.chosen.iter().filter(|id| **id == card.id).count();
                let label = format!("{} · {}", card.name, card.number);
                div().id(SharedString::from(format!("card-{}", card.id))).relative().flex().aspect_ratio(CARD.0 / CARD.1).rounded(px(5.))
                    .child(div().size_full().flex().when(count > 0 || self.full, |d| d.opacity(0.4)).child(kit::remote_image(&card.image_url, &self.api.base, p)))
                    .when(count > 0, |d| d.child(div().absolute().top(px(-4.)).right(px(-4.)).size(px(22.)).flex().items_center().justify_center().rounded_full().bg(cyan())
                        .text_color(white()).text_size(px(12.)).font_weight(FontWeight::BOLD).child(count.to_string())))
                    .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
                    .when(!self.full, |d| d.cursor_pointer().hover({ let c = p.brand; move |s| s.shadow(vec![BoxShadow::new(px(0.), px(0.), c).spread_radius(px(3.))]) })
                        .on_click(cx.listener(move |_, _, _, cx| cx.emit(LibraryEvent::Picked(card.clone())))))
            })),
        };
        div().size_full().flex().flex_col().gap(px(10.))
            .child(div().flex().flex_none().flex_wrap().gap(px(10.))
                .child(div().flex_1().min_w(px(180.)).child(forms::input(&self.query)))
                .child(div().w(px(260.)).flex_none().child(forms::select(&self.expansion).menu_width(px(330.)).menu_max_h(px(460.)).search_placeholder(t("wonder.searchExpansion"))))
                .child(div().w(px(180.)).flex_none().child(forms::select(&self.rarity).menu_max_h(px(460.)))))
            // Another page starts from its top.
            .child(div().id(SharedString::from(format!("cards-{page}-{}-{}", self.filter.0, self.filter.1))).flex_1().min_h_0().overflow_y_scroll().child(cards))
            .when(pages > 1, |d| d.child(div().flex().flex_none().items_center().justify_center().gap(px(16.))
                .child(kit::button("previous-page", Kind::Quiet, t("common.previous"), Some("chevron-left"), page <= 1, p).when(page > 1, |d| d.on_click(cx.listener(|this, _, _, cx| this.turn(-1, cx)))))
                .child(div().text_size(px(12.)).text_color(p.muted).child(tf("common.pageOf", &[("page", &page), ("pages", &pages)])))
                .child(kit::button("next-page", Kind::Quiet, t("common.next"), Some("chevron-right"), page >= pages, p).when(page < pages, |d| d.on_click(cx.listener(|this, _, _, cx| this.turn(1, cx)))))))
    }
}
