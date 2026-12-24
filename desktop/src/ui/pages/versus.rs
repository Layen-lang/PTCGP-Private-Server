//! Versus: local PvP between the devices in local mode. The battle being
//! played is shown like an arena, above the players and the modes; the last
//! battles are beside it. A profile's ranked points and event wins are edited
//! in Accounts.

use crate::api::{AndroidDevice, Api, PlayerSummary, PvpBattle, PvpEngine, PvpHistoryEntry, PvpSettings, PvpView};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::device;
use crate::ui::game_icons;
use crate::ui::game_look::*;
use crate::ui::kit::{self, icon, pal};
use crate::ui::number_field::{NumberChanged, NumberField, Steps};
use crate::ui::tasks::spawn_api;
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::collections::HashMap;
use std::time::Duration;

/// Seconds a player waits before a bot comes, as the server accepts them.
const DELAY: Steps = Steps::Range { min: 3, max: 120, step: 5 };

/// The modes, with the game's icon and whether one player is enough.
const MODES: [(&str, &str, bool); 4] = [
    ("random", "home_icn_battle_multiple_random", false), ("private", "home_icn_battle_multiple_private", false),
    ("ranked", "home_icn_battle_multiple_rating", true), ("event", "home_icn_battle_multiple_event", false),
];

pub struct VersusPage {
    api: Api,
    view: PvpView,
    loaded: bool,
    active: bool,
    busy: bool,
    /// The settings changed again while they were being saved.
    unsaved: bool,
    error: String,
    poll_error: String,
    profiles: Vec<PlayerSummary>,
    devices: Vec<AndroidDevice>,
    /// Ranks of the players shown, by account, and what they were read for.
    ranks: HashMap<String, (i64, i64)>,
    ranks_for: (Vec<String>, usize),
    delay: Entity<NumberField>,
    _poll: Task<()>,
    _delay: Subscription,
}

/// Ranked rank as the game names it, e.g. "Poké Ball 2".
pub fn rank_label(main: i64, sub: i64) -> String {
    if main <= 0 {
        return t("versus.rank.none");
    }
    tf("versus.rank.format", &[("rank", &t(&format!("versus.rank.{main}"))), ("sub", &sub)])
}

fn mode_label(mode: &str) -> String { t(&format!("versus.mode.{mode}")) }

fn mode_icon(mode: &str) -> &'static str { MODES.iter().find(|m| m.0 == mode).map_or("home_icn_battle_multiple", |m| m.1) }

/// Seconds since an RFC 3339 time, if it parses.
fn seconds_since(time: &str) -> Option<i64> {
    let at = chrono::DateTime::parse_from_rfc3339(time).ok()?;
    Some((chrono::Utc::now() - at.with_timezone(&chrono::Utc)).num_seconds().max(0))
}

/// "12 s", "3 min", "2 h 05".
fn duration(seconds: i64) -> String {
    match seconds {
        s if s < 60 => format!("{s} s"),
        s if s < 3600 => format!("{} min", s / 60),
        s => format!("{} h {:02}", s / 3600, (s % 3600) / 60),
    }
}

fn matches_serial(device: &AndroidDevice, serial: &str) -> bool {
    device.serial == serial || device.aliases.as_ref().map(|a| a.iter().any(|x| x == serial)).unwrap_or(false)
}

/// "3:24", like the game's battle clock.
fn clock(seconds: i64) -> String { format!("{}:{:02}", seconds / 60, seconds % 60) }

fn length(entry: &PvpHistoryEntry) -> Option<i64> {
    let at = |time: &str| chrono::DateTime::parse_from_rfc3339(time).ok();
    Some((at(&entry.finished_at)? - at(&entry.started_at)?).num_seconds().max(0))
}

/// Why a battle ended without a normal finish, in words.
fn reason_label(reason: &str) -> Option<String> {
    let key = match reason {
        "lose declaration" => "versus.reason.conceded",
        "player disconnected" => "versus.reason.disconnected",
        "opponent did not join" => "versus.reason.noShow",
        "engine host disconnected" => "versus.reason.hostClosed",
        r if r.starts_with("engine:") => "versus.reason.engineError",
        _ => return None,
    };
    Some(t(key))
}

/// What the page can tell the player about playing now.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Readiness {
    Unavailable,
    NoGame,
    Solo,
    Ready,
}

/// Someone in the arena, or a free place.
#[derive(Clone, Default)]
struct Fighter {
    name: String,
    picture: String,
    /// Main and sub rank.
    rank: Option<(i64, i64)>,
    detail: String,
    bot: bool,
}

/// What the arena shows: two sides and what is between them.
struct Scene {
    sides: [Option<Fighter>; 2],
    icon: &'static str,
    title: String,
    clock: Option<String>,
    state: Option<(String, bool)>,
    detail: String,
}

impl VersusPage {
    pub fn new(api: Api, profiles: Vec<PlayerSummary>, devices: Vec<AndroidDevice>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let delay = cx.new(|cx| NumberField::new(["sooner", "later"], DELAY, window, cx));
        let sub = cx.subscribe(&delay, |this: &mut Self, _, event: &NumberChanged, cx| {
            let settings = PvpSettings { bot_delay_seconds: event.0, ..this.view.settings.clone() };
            this.save_settings(settings, cx);
        });
        let mut page = VersusPage {
            api, view: PvpView::default(), loaded: false, active: true, busy: false, unsaved: false, error: String::new(), poll_error: String::new(), profiles, devices,
            ranks: HashMap::new(), ranks_for: Default::default(), delay, _poll: Task::ready(()), _delay: sub,
        };
        page.start(cx);
        page
    }

    /// Only the visible page polls the server.
    pub fn set_active(&mut self, active: bool, cx: &mut Context<Self>) {
        if active == self.active { return }
        self.active = active;
        if active { self.start(cx) } else { self._poll = Task::ready(()) }
    }

    /// Keeps account names and emulator names in step with the app.
    pub fn set_context(&mut self, profiles: Vec<PlayerSummary>, devices: Vec<AndroidDevice>) {
        self.profiles = profiles;
        self.devices = devices;
    }

    fn start(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let background = cx.background_executor().clone();
        self._poll = cx.spawn(async move |this, cx| loop {
            let probe = api.clone();
            let result = background.spawn(async move { probe.pvp() }).await;
            let Ok(live) = this.update(cx, |page, cx| {
                match result {
                    Ok(view) => {
                        // A choice being saved is newer than this answer.
                        let settings = if page.busy { page.view.settings.clone() } else { view.settings.clone() };
                        page.view = PvpView { settings, ..view };
                        page.poll_error.clear();
                        page.loaded = true;
                        page.show_delay(cx);
                        page.read_ranks(cx);
                    }
                    Err(error) => page.poll_error = error.to_string(),
                }
                cx.notify();
                page.active
            }) else { return };
            if !live { return }
            // The clocks move between two answers.
            for _ in 0..2 {
                background.timer(Duration::from_secs(1)).await;
                if this.update(cx, |_, cx| cx.notify()).is_err() { return }
            }
        });
    }

    fn show_delay(&mut self, cx: &mut Context<Self>) {
        let seconds = self.view.settings.bot_delay_seconds;
        self.delay.update(cx, |field, cx| field.show(seconds, DELAY, cx));
    }

    /// Reads the ranks of the accounts shown, again after each battle.
    fn read_ranks(&mut self, cx: &mut Context<Self>) {
        let launched = self.view.engines.iter().filter_map(|e| self.account_on(&e.serial)).map(|p| p.id.clone());
        let mut ids: Vec<String> = launched.chain(self.view.battles.iter().flat_map(|b| b.player_ids.clone())).filter(|id| self.profile(id).is_some()).collect();
        ids.sort();
        ids.dedup();
        let wanted = (ids, self.view.history.len());
        if wanted == self.ranks_for { return }
        self.ranks_for = wanted.clone();
        spawn_api(cx, &self.api, move |api| {
            Ok(wanted.0.into_iter().filter_map(|id| { let season = api.player_pvp(&id).ok()?.season?; Some((id, (season.main_rank, season.sub_rank))) }).collect::<Vec<_>>())
        }, |page: &mut Self, result, _| if let Ok(ranks) = result { page.ranks.extend(ranks) });
    }

    fn save_settings(&mut self, settings: PvpSettings, cx: &mut Context<Self>) {
        if !self.loaded { return }
        self.view.settings = settings.clone();
        cx.notify();
        if self.busy { self.unsaved = true; return }
        self.busy = true;
        self.error.clear();
        spawn_api(cx, &self.api, move |api| api.save_pvp_settings(&settings), |page: &mut Self, result, cx| {
            page.busy = false;
            if std::mem::take(&mut page.unsaved) { return page.save_settings(page.view.settings.clone(), cx) }
            match result {
                Ok(settings) => page.view.settings = settings,
                Err(error) => page.error = error.to_string(),
            }
            page.show_delay(cx);
        });
    }

    fn device_name(&self, serial: &str) -> String {
        match self.devices.iter().find(|d| matches_serial(d, serial)) {
            Some(found) => device::unique_title(found, &self.devices),
            None => serial.to_string(),
        }
    }

    fn profile(&self, id: &str) -> Option<&PlayerSummary> { self.profiles.iter().find(|p| p.id == id) }

    /// The account launched on a device, if any.
    fn account_on(&self, serial: &str) -> Option<&PlayerSummary> {
        let device = self.devices.iter().find(|d| matches_serial(d, serial));
        self.profiles.iter().find(|p| p.in_use_on.as_deref().is_some_and(|on| on == serial || device.is_some_and(|d| matches_serial(d, on))))
    }

    fn fighter(&self, id: &str, name: &str, device: &str) -> Fighter {
        let profile = self.profile(id);
        let device = if device.is_empty() { profile.and_then(|p| p.in_use_on.as_deref()).unwrap_or_default() } else { device };
        Fighter {
            name: if name.is_empty() { self.player_name(id) } else { name.to_owned() },
            picture: profile.map(|p| p.profile_image_url.clone()).unwrap_or_default(),
            rank: self.ranks.get(id).copied(),
            detail: if device.is_empty() { String::new() } else { self.device_name(device) },
            bot: id.starts_with("bot:"),
        }
    }

    fn bot() -> Fighter { Fighter { name: t("versus.bot"), bot: true, ..Default::default() } }

    fn player_name(&self, id: &str) -> String {
        if id.starts_with("sparring-") { return t("versus.sparring") }
        if id.starts_with("bot:") { return t("versus.bot") }
        self.profile(id).map(|p| p.display_name.clone()).unwrap_or_else(|| id.to_string())
    }

    fn readiness(&self) -> Readiness {
        if !self.view.available { return Readiness::Unavailable }
        match self.view.engines.iter().filter(|e| e.connected).count() {
            0 => Readiness::NoGame,
            1 => Readiness::Solo,
            _ => Readiness::Ready,
        }
    }

    fn battle_scene(&self, battle: &PvpBattle) -> Scene {
        let mut sides = battle.players.iter().take(if battle.bot { 1 } else { 2 }).enumerate()
            .map(|(i, name)| self.fighter(battle.player_ids.get(i).map_or("", String::as_str), name, ""));
        let first = sides.next();
        let second = if battle.bot { Some(Self::bot()) } else { sides.next() };
        Scene {
            sides: [first, second],
            icon: mode_icon(&battle.mode),
            title: mode_label(&battle.mode),
            clock: seconds_since(&battle.since).map(clock),
            state: Some((t(if battle.running { "versus.running" } else { "versus.starting" }), battle.running)),
            detail: if battle.bot || battle.engine.is_empty() { String::new() } else { tf("versus.hostedBy", &[("device", &self.device_name(&battle.engine))]) },
        }
    }

    /// The battle being played, else the search, else who could play.
    fn scenes(&self) -> Vec<Scene> {
        let mut scenes: Vec<Scene> = self.view.battles.iter().map(|battle| self.battle_scene(battle)).collect();
        for entry in self.view.queue.iter().filter(|entry| !entry.matched) {
            let waited = seconds_since(&entry.since);
            let bot = entry.mode == "ranked" && self.view.settings.bots_enabled;
            let left = self.view.settings.bot_delay_seconds - waited.unwrap_or(0);
            scenes.push(Scene {
                sides: [Some(self.fighter(&entry.player_id, &entry.nickname, &entry.device)), None],
                icon: mode_icon(&entry.mode),
                title: mode_label(&entry.mode),
                clock: waited.map(clock),
                state: Some((t("versus.searching"), false)),
                detail: if !bot { String::new() } else if left > 0 { tf("versus.botIn", &[("seconds", &left)]) } else { t("versus.botSoon") },
            });
        }
        if scenes.is_empty() {
            let mut players = self.view.engines.iter().filter(|e| e.connected).map(|e| self.account_on(&e.serial).map_or_else(|| Fighter { name: self.device_name(&e.serial), ..Default::default() }, |p| self.fighter(&p.id, "", &e.serial)));
            scenes.push(Scene { sides: [players.next(), players.next()], icon: "home_icn_battle_multiple", title: t("versus.idle"), clock: None, state: None, detail: t(if self.view.available { "versus.idleHint" } else { "versus.state.unavailable" }) });
        }
        scenes
    }

    fn face(&self, picture: &str, name: &str, bot: bool, size: f32, look: &Look, p: &Palette) -> Div {
        let round = div().flex_none().rounded_full().shadow(Scale(size / 160.).raised(look, 8.));
        if picture.is_empty() {
            let glyph = if bot { "gamepad-2" } else { "user-round" };
            return round.size(px(size)).flex().items_center().justify_center().bg(p.surface_raised).child(icon(glyph, size * 0.5, p.muted));
        }
        round.child(kit::avatar(name, picture, size, &self.api.base, p))
    }

    fn rank_badge(&self, rank: (i64, i64), size: f32, look: &Look) -> Option<Div> {
        (1..=5).contains(&rank.0).then(|| emblem(&format!("rank_match_icn_rank_0{}", rank.0), "award", size, &self.api.base, look))
    }

    fn render_side(&self, side: &Option<Fighter>, size: f32, look: &Look, p: &Palette) -> Div {
        let free = Fighter { name: t("versus.free"), ..Default::default() };
        let fighter = side.as_ref().unwrap_or(&free);
        let line = |text: String| div().max_w_full().truncate().text_size(px(12.)).text_color(p.muted).child(text);
        div().flex_1().min_w_0().flex().flex_col().items_center().when(side.is_none(), |d| d.opacity(0.45))
            .child(div().relative().child(self.face(&fighter.picture, &fighter.name, fighter.bot, size, look, p))
                .children(fighter.rank.and_then(|rank| self.rank_badge(rank, size * 0.4, look)).map(|badge| badge.absolute().right(px(-size * 0.08)).bottom(px(-size * 0.05)))))
            .child(div().mt(px(10.)).max_w_full().truncate().font_family(look.font).text_size(px(18.)).font_weight(FontWeight::BOLD).child(fighter.name.clone()))
            .children(fighter.rank.map(|(main, sub)| line(rank_label(main, sub))))
            .when(!fighter.detail.is_empty(), |d| d.child(line(fighter.detail.clone())))
    }

    fn render_arena(&self, scene: &Scene, look: &Look, p: &Palette) -> Div {
        let k = Scale(0.56);
        div().rounded(k.u(48.)).p(px(13.)).bg(look.panel).shadow(k.raised(look, 16.))
            .child(div().rounded(k.u(40.)).min_h(px(236.)).px(px(16.)).py(px(18.)).shadow(k.sunk(look)).flex().items_center().gap(px(10.))
                .child(self.render_side(&scene.sides[0], 100., look, p))
                .child(div().w(px(210.)).flex_none().flex().flex_col().items_center().gap(px(5.)).text_center()
                    .child(emblem(scene.icon, "versus", 78., &self.api.base, look))
                    .child(div().font_family(look.font).text_size(px(17.)).line_height(px(21.)).font_weight(FontWeight::BOLD).child(scene.title.clone()))
                    .children(scene.clock.clone().map(|clock| div().font_family(look.font).text_size(px(28.)).line_height(px(32.)).font_weight(FontWeight::MEDIUM).child(clock)))
                    .children(scene.state.clone().map(|(state, lit)| tag(state, lit, p)))
                    .when(!scene.detail.is_empty(), |d| d.child(div().text_size(px(12.)).text_color(p.muted).child(scene.detail.clone()))))
                .child(self.render_side(&scene.sides[1], 100., look, p)))
    }

    /// A device and who plays on it.
    fn render_player(&self, serial: &str, engine: Option<&PvpEngine>, look: &Look, p: &Palette) -> Div {
        let account = self.account_on(serial);
        let (state, lit) = match engine {
            None => ("versus.device.off", false),
            Some(engine) if !engine.connected => ("versus.device.waiting", false),
            _ if account.is_some_and(|a| self.view.battles.iter().any(|b| b.player_ids.contains(&a.id))) => ("versus.device.playing", true),
            Some(_) => ("versus.device.ready", true),
        };
        let rank = account.and_then(|a| self.ranks.get(&a.id)).copied();
        let device = self.device_name(serial);
        let (name, detail) = match account { Some(account) => (account.display_name.clone(), device), None => (device, t("versus.device.noAccount")) };
        panel(p).w_full().px(px(14.)).py(px(11.)).when(engine.is_none(), |d| d.opacity(0.6))
            .child(div().flex().items_center().gap(px(11.))
                .child(self.face(account.map_or("", |a| &a.profile_image_url), &name, false, 44., look, p))
                .child(div().flex_1().min_w_0()
                    .child(div().truncate().text_size(px(14.)).font_weight(FontWeight::SEMIBOLD).child(name))
                    .child(div().truncate().text_size(px(12.)).text_color(p.muted).child(detail)))
                .children(rank.and_then(|rank| Some(div().flex_none().flex().flex_col().items_center().child(self.rank_badge(rank, 28., look)?)
                    .child(div().text_size(px(10.5)).text_color(p.muted).child(rank_label(rank.0, rank.1))))))
                .child(tag(t(state), lit, p)))
    }

    fn render_mode(&self, (mode, sprite, alone): (&'static str, &str, bool), look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let settings = &self.view.settings;
        let open = match self.readiness() { Readiness::Ready => true, Readiness::Solo => alone && settings.bots_enabled, _ => false };
        panel(p).w_full().h_full().px(px(14.)).py(px(11.)).gap(px(9.))
            .child(div().flex().items_center().gap(px(11.))
                .child(emblem(sprite, "versus", 42., &self.api.base, look).when(!open, |d| d.opacity(0.45)))
                .child(div().flex_1().min_w_0()
                    .child(div().text_size(px(14.)).font_weight(FontWeight::SEMIBOLD).child(mode_label(mode)))
                    .child(div().text_size(px(11.5)).line_height(px(15.)).text_color(p.muted).child(t(&format!("versus.hint.{mode}")))))
                .when(alone, |d| d.child(kit::switch("bots", settings.bots_enabled, p).on_click(cx.listener(|this, _, _, cx| {
                    let settings = PvpSettings { bots_enabled: !this.view.settings.bots_enabled, ..this.view.settings.clone() };
                    this.save_settings(settings, cx);
                })))))
            .when(alone && settings.bots_enabled, |d| d.child(div().flex().items_center().gap(px(10.))
                .child(div().flex_1().min_w_0().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).child(t("versus.botDelay")))
                .child(self.delay.clone())))
    }

    fn render_result(&self, index: usize, entry: &PvpHistoryEntry, look: &Look, p: &Palette) -> Stateful<Div> {
        const FACE: f32 = 30.;
        let side = |i: usize| {
            let id = entry.players.get(i).cloned().unwrap_or_default();
            let fighter = self.fighter(&id, "", "");
            let won = !entry.winner.is_empty() && entry.winner == id;
            // The game's laurel is drawn around the winner.
            let laurel = emblem("battle_result_mvp", "trophy", FACE * 1.62, &self.api.base, look).absolute().left(px(-FACE * 0.31)).top(px(-FACE * 0.34));
            let has_laurel = game_icons::picture("battle_result_mvp").is_some();
            div().flex_1().min_w_0().flex().items_center().gap(px(13.)).when(i == 1, |d| d.flex_row_reverse())
                .child(div().relative().flex_none().child(self.face(&fighter.picture, &fighter.name, fighter.bot, FACE, look, p)).when(won && has_laurel, |d| d.child(laurel)))
                .child(div().min_w_0().truncate().text_size(px(13.)).font_weight(if won { FontWeight::BOLD } else { FontWeight::MEDIUM }).child(fighter.name))
                .when(!won && !entry.winner.is_empty(), |d| d.opacity(0.5))
        };
        let how = if entry.winner.is_empty() { t("versus.draw") } else { reason_label(&entry.reason).or(length(entry).map(clock)).unwrap_or_default() };
        let ago = seconds_since(&entry.finished_at).map(|seconds| tf("versus.ago", &[("time", &duration(seconds))])).unwrap_or_default();
        let label = mode_label(&entry.mode);
        div().id(("result", index)).flex().items_center().gap(px(12.)).h(px(54.)).border_t_1().border_color(p.line)
            .tooltip(move |window, cx| Tooltip::new(label.clone()).build(window, cx))
            .child(emblem(mode_icon(&entry.mode), "versus", 30., &self.api.base, look).mr(px(4.)))
            .child(side(0)).child(div().flex_none().font_family(look.font).text_size(px(12.)).font_weight(FontWeight::BOLD).text_color(p.muted).child("VS")).child(side(1))
            .child(div().w(px(92.)).flex_none().flex().flex_col().items_end().text_size(px(11.5)).line_height(px(15.)).text_color(p.muted)
                .child(div().truncate().child(how)).child(div().truncate().child(ago)))
    }
}

impl Render for VersusPage {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        let look = Look::new(&p, game_icons::font(cx));
        let width = (kit::width(cx) - kit::sidebar_width(cx) - 56.).clamp(600., 1360.);
        let page = div().size_full().flex().flex_col().bg(p.paper).text_color(p.ink).child(plain_header(t("versus.title"), TITLE, div(), &look, &p));
        if !self.loaded && self.poll_error.is_empty() {
            return page.child(div().py(px(60.)).flex().items_center().justify_center().gap(px(12.)).text_color(p.muted).child(kit::spinner(18., p.muted)).child(t("common.loading")));
        }

        // Every device in local mode, then the others.
        let engines = &self.view.engines;
        let others = self.devices.iter().filter(|d| !engines.iter().any(|e| matches_serial(d, &e.serial)));
        let players: Vec<Div> = engines.iter().map(|e| self.render_player(&e.serial, Some(e), &look, &p)).chain(others.map(|d| self.render_player(&d.serial, None, &look, &p))).collect();
        let scenes: Vec<Div> = self.scenes().iter().map(|scene| self.render_arena(scene, &look, &p)).collect();
        let modes: Vec<Div> = MODES.into_iter().map(|mode| self.render_mode(mode, &look, &p, cx)).collect();
        // Side by side when there is room for both.
        let wide = width >= 900.;
        let column = if wide { (width * 0.6).floor() } else { width };
        // Two tiles to a row, all of the same width.
        let pairs = |tiles: Vec<Div>| div().flex().flex_wrap().gap(px(12.)).children(tiles.into_iter().map(|tile| div().w(px(((column - 12.) / 2.).floor())).child(tile)));
        let title = |key: &str| div().pt(px(4.)).text_size(px(12.5)).font_weight(FontWeight::SEMIBOLD).text_color(p.muted).child(t(key));
        let left = div().flex().flex_col().gap(px(12.)).children(scenes)
            .child(if players.is_empty() { panel(&p).text_size(px(13.)).text_color(p.muted).child(t("versus.noDevice")) } else { pairs(players) })
            .child(title("versus.modes"))
            .child(pairs(modes));
        let results: Vec<_> = self.view.history.iter().rev().take(20).enumerate().map(|(i, entry)| self.render_result(i, entry, &look, &p)).collect();
        let right = panel(&p).px(px(16.)).pt(px(14.)).pb(px(8.))
            .child(div().pb(px(10.)).font_family(look.font).text_size(px(18.)).font_weight(FontWeight::BOLD).child(t("versus.history")))
            .when(results.is_empty(), |d| d.child(div().py(px(14.)).border_t_1().border_color(p.line).text_size(px(13.)).text_color(p.muted).child(t("versus.noHistory"))))
            .children(results);
        page.child(div().id("versus").flex_1().min_h_0().overflow_y_scroll().child(div().w(px(width)).mx_auto().py(px(PAGE_MARGIN)).flex().flex_col().gap(px(16.))
            .children([&self.poll_error, &self.error].into_iter().filter(|e| !e.is_empty()).map(|e| error_box(e)))
            .child(div().flex().gap(px(18.)).map(|d| if wide { d.items_start() } else { d.flex_col() })
                .child(left.map(|d| if wide { d.w(px(column)).flex_none() } else { d }))
                .child(right.map(|d| if wide { d.flex_1().min_w_0() } else { d })))))
    }
}

#[cfg(test)]
mod tests {
    use super::{clock, duration, length, PvpHistoryEntry};

    #[test]
    fn times_are_short() {
        assert_eq!([clock(5), clock(204), clock(3700)], ["0:05", "3:24", "61:40"]);
        assert_eq!([duration(59), duration(600), duration(3720)], ["59 s", "10 min", "1 h 02"]);
    }

    #[test]
    fn a_battle_lasts_from_its_start_to_its_end() {
        let entry = |start: &str, end: &str| PvpHistoryEntry { started_at: start.into(), finished_at: end.into(), ..Default::default() };
        assert_eq!(length(&entry("2026-12-24T14:00:00Z", "2026-12-24T14:06:12.5Z")), Some(372));
        assert_eq!(length(&entry("", "2026-12-24T14:06:12Z")), None);
    }
}
