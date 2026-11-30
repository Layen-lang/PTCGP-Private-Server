//! Versus: local PvP between the devices in local mode. The page answers
//! three questions: can I play now, what is happening, and what happened.
//! Settings are folded at the bottom; a profile's ranked points and event
//! wins are edited in Accounts.

use crate::api::{AndroidDevice, Api, PlayerSummary, PvpEngine, PvpSettings, PvpView};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::device;
use crate::ui::forms;
use crate::ui::kit::{self, icon, pal, Kind};
use crate::ui::tasks::spawn_api;
use gpui_kit::component::input::InputState;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::time::Duration;

pub struct VersusPage {
    api: Api,
    view: PvpView,
    loaded: bool,
    settings_synced: bool,
    settings_open: bool,
    active: bool,
    busy: bool,
    error: String,
    poll_error: String,
    notice: Option<String>,
    profiles: Vec<PlayerSummary>,
    devices: Vec<AndroidDevice>,
    delay: Entity<InputState>,
    _poll: Task<()>,
}

/// Ranked rank as the game names it, e.g. "Poké Ball 2".
pub fn rank_label(main: i64, sub: i64) -> String {
    if main <= 0 {
        return t("versus.rank.none");
    }
    tf("versus.rank.format", &[("rank", &t(&format!("versus.rank.{main}"))), ("sub", &sub)])
}

fn mode_label(mode: &str) -> String { t(&format!("versus.mode.{mode}")) }

fn integer(field: &Entity<InputState>, min: i64, max: i64, cx: &App) -> Option<i64> {
    forms::text(field, cx).trim().parse().ok().filter(|v| (min..=max).contains(v))
}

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
enum Readiness {
    Unavailable,
    NoGame,
    Solo,
    Ready,
}

impl VersusPage {
    pub fn new(api: Api, profiles: Vec<PlayerSummary>, devices: Vec<AndroidDevice>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let mut page = VersusPage {
            api,
            view: PvpView::default(),
            loaded: false,
            settings_synced: false,
            settings_open: false,
            active: true,
            busy: false,
            error: String::new(),
            poll_error: String::new(),
            notice: None,
            profiles,
            devices,
            delay: forms::text_state("15", "15", window, cx),
            _poll: Task::ready(()),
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
                        page.view = view;
                        page.poll_error.clear();
                        page.loaded = true;
                    }
                    Err(error) => page.poll_error = error.to_string(),
                }
                // Waiting times move even when the state does not.
                cx.notify();
                page.active
            }) else { return };
            if !live { return }
            background.timer(Duration::from_secs(2)).await;
        });
    }

    fn save_settings(&mut self, settings: PvpSettings, cx: &mut Context<Self>) {
        if self.busy || !self.loaded { return }
        self.busy = true;
        self.error.clear();
        self.notice = None;
        spawn_api(cx, &self.api, move |api| api.save_pvp_settings(&settings), |page, result, _| {
            page.busy = false;
            match result {
                Ok(settings) => {
                    page.view.settings = settings;
                    page.notice = Some(t("versus.settingsSaved"));
                }
                Err(error) => page.error = error.to_string(),
            }
        });
    }

    fn save_delay(&mut self, cx: &mut Context<Self>) {
        let Some(delay) = integer(&self.delay, 3, 120, cx) else {
            self.error = t("versus.delayInvalid");
            return;
        };
        let mut settings = self.view.settings.clone();
        settings.bot_delay_seconds = delay;
        self.save_settings(settings, cx);
    }

    fn device_name(&self, serial: &str) -> String {
        match self.devices.iter().find(|d| matches_serial(d, serial)) {
            Some(found) => device::unique_title(found, &self.devices),
            None => serial.to_string(),
        }
    }

    /// The account launched on a device, if any.
    fn account_on(&self, serial: &str) -> Option<String> {
        let device = self.devices.iter().find(|d| matches_serial(d, serial));
        self.profiles.iter().find(|p| p.in_use_on.as_deref().map(|on| on == serial || device.map(|d| matches_serial(d, on)).unwrap_or(false)).unwrap_or(false))
            .map(|p| p.display_name.clone())
    }

    fn player_name(&self, id: &str) -> String {
        if id.starts_with("sparring-") {
            return t("versus.sparring");
        }
        if let Some(deck) = id.strip_prefix("bot:") {
            return tf("versus.bot", &[("deck", &deck)]);
        }
        self.profiles.iter().find(|p| p.id == id).map(|p| p.display_name.clone()).unwrap_or_else(|| id.to_string())
    }

    fn readiness(&self) -> Readiness {
        if !self.view.available {
            return Readiness::Unavailable;
        }
        match self.view.engines.iter().filter(|e| e.connected).count() {
            0 => Readiness::NoGame,
            1 => Readiness::Solo,
            _ => Readiness::Ready,
        }
    }
}

fn card(p: &Palette) -> Div {
    div().p(px(20.)).rounded(px(10.)).border_1().border_color(p.line).bg(p.panel).flex().flex_col()
}

fn row(p: &Palette) -> Div {
    div().flex().items_center().gap(px(12.)).py(px(10.)).border_t_1().border_color(p.line).text_size(px(13.))
}

/// A row's two lines: a title and a muted detail.
fn lines(title: impl Into<SharedString>, detail: impl Into<SharedString>, p: &Palette) -> Div {
    div().flex_1().min_w_0().flex().flex_col().gap(px(2.))
        .child(div().font_weight(FontWeight::SEMIBOLD).truncate().child(title.into()))
        .child(div().text_size(px(12.)).text_color(p.muted).truncate().child(detail.into()))
}

fn card_title(title: String, p: &Palette) -> Div {
    div().pb(px(8.)).text_size(px(15.)).font_weight(FontWeight::BOLD).text_color(p.ink).child(title)
}

fn empty(text: String, p: &Palette) -> Div {
    div().py(px(10.)).border_t_1().border_color(p.line).text_size(px(13.)).text_color(p.muted).child(text)
}

impl Render for VersusPage {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        if self.loaded && !self.settings_synced {
            self.settings_synced = true;
            let delay = self.view.settings.bot_delay_seconds.to_string();
            forms::set_text(&self.delay, &delay, window, cx);
        }
        let view = self.view.clone();
        let settings = view.settings.clone();
        let busy = self.busy;

        // Can I play now?
        let (state_icon, state_color, title) = match self.readiness() {
            Readiness::Unavailable => ("circle-x", p.danger, t("versus.state.unavailable")),
            Readiness::NoGame => ("triangle-alert", p.warning, t("versus.state.noGame")),
            Readiness::Solo => ("info", p.brand, t("versus.state.solo")),
            Readiness::Ready => ("circle-check", p.brand, t("versus.state.ready")),
        };
        let ready = matches!(self.readiness(), Readiness::Ready);
        let solo = matches!(self.readiness(), Readiness::Solo);
        let mut pills: Vec<Div> = Vec::new();
        if ready {
            for mode in ["random", "private", "ranked", "event"] {
                pills.push(kit::badge(mode_label(mode), p.brand_soft, p.brand_dark));
            }
        }
        if ready || solo {
            pills.push(if settings.bots_enabled {
                kit::badge(tf("versus.botsAfter", &[("seconds", &settings.bot_delay_seconds)]), p.surface_soft, p.ink)
            } else {
                kit::badge(t("versus.botsOff"), p.surface_soft, p.muted)
            });
        }
        let banner = card(&p).when(!self.loaded, |d| d.opacity(0.6))
            .border_color(if ready || solo { p.brand } else if view.available { p.warning } else { p.danger_line })
            .child(div().flex().flex_wrap().items_center().gap(px(10.))
                .child(icon(state_icon, 20., state_color))
                .child(div().text_size(px(15.)).font_weight(FontWeight::BOLD).mr(px(6.)).child(title))
                .children(pills));

        // Devices: every emulator in local mode, then the others.
        let mut entries: Vec<(String, Option<PvpEngine>)> = view.engines.iter().map(|e| (e.serial.clone(), Some(e.clone()))).collect();
        for found in &self.devices {
            if !view.engines.iter().any(|e| matches_serial(found, &e.serial)) {
                entries.push((found.serial.clone(), None));
            }
        }
        let devices = card(&p).child(card_title(t("versus.devices"), &p))
            .when(entries.is_empty(), |d| d.child(empty(t("versus.noDevice"), &p)))
            .children(entries.iter().enumerate().map(|(i, (serial, engine))| {
                let account = self.account_on(serial).map(|name| tf("versus.device.account", &[("name", &name)]));
                let (detail, badge, muted) = match engine {
                    None => (account.unwrap_or_default(), kit::badge(t("versus.device.off"), p.surface_soft, p.muted), true),
                    Some(engine) if !engine.connected => (account.unwrap_or_else(|| t("versus.device.noAccount")), kit::badge(t("versus.device.waiting"), p.warning_soft, p.warning), false),
                    Some(engine) if engine.battles > 0 => (account.unwrap_or_else(|| t("versus.device.noAccount")), kit::badge(tf("versus.device.hosting", &[("count", &engine.battles)]), p.brand, p.on_brand), false),
                    Some(_) => (account.unwrap_or_else(|| t("versus.device.noAccount")), kit::badge(t("versus.device.canHost"), p.brand_soft, p.brand_dark), false),
                };
                row(&p).id(("device", i))
                    .child(icon("smartphone", 18., if muted { p.muted } else { p.ink }))
                    .child(lines(self.device_name(serial), detail, &p).when(muted, |d| d.text_color(p.muted)))
                    .child(badge)
            }));

        // What is happening now?
        let waiting: Vec<_> = view.queue.iter().filter(|q| !q.matched).cloned().collect();
        let live = card(&p).child(card_title(t("versus.live"), &p))
            .when(waiting.is_empty() && view.battles.is_empty(), |d| d.child(empty(t("versus.idle"), &p)))
            .children(view.battles.iter().enumerate().map(|(i, battle)| {
                let mut names = battle.players.clone();
                if battle.bot {
                    if let Some(last) = names.last_mut() { *last = tf("versus.bot", &[("deck", last)]) }
                }
                let opponents = if names.len() >= 2 { tf("versus.vs", &[("a", &names[0]), ("b", &names[1])]) } else { names.join("") };
                let host = if battle.bot { t("versus.hostGame") } else if battle.engine.is_empty() { t("versus.hostPending") } else { tf("versus.hostedBy", &[("device", &self.device_name(&battle.engine))]) };
                let mut detail = vec![mode_label(&battle.mode), host];
                if let Some(secs) = seconds_since(&battle.since) { detail.push(tf("versus.since", &[("time", &duration(secs))])) }
                let state = if battle.running { kit::badge(t("versus.running"), p.brand, p.on_brand) } else { kit::badge(t("versus.starting"), p.brand_soft, p.brand_dark) };
                row(&p).id(("battle", i))
                    .child(icon("versus", 18., p.brand))
                    .child(lines(opponents, detail.join(" · "), &p))
                    .child(state)
            }))
            .children(waiting.iter().enumerate().map(|(i, entry)| {
                let name = if entry.nickname.is_empty() { self.player_name(&entry.player_id) } else { entry.nickname.clone() };
                let mut detail = vec![mode_label(&entry.mode)];
                if !entry.device.is_empty() { detail.push(self.device_name(&entry.device)) }
                let waited = seconds_since(&entry.since);
                if let Some(secs) = waited { detail.push(tf("versus.waiting", &[("time", &duration(secs))])) }
                if entry.mode == "ranked" && settings.bots_enabled {
                    let left = settings.bot_delay_seconds - waited.unwrap_or(0);
                    detail.push(if left > 0 { tf("versus.botIn", &[("seconds", &left)]) } else { t("versus.botSoon") });
                }
                row(&p).id(("queue", i))
                    .child(icon("search", 18., p.muted))
                    .child(lines(tf("versus.searchingFor", &[("name", &name)]), detail.join(" · "), &p))
                    .child(kit::badge(t("versus.searching"), p.surface_soft, p.muted))
            }));

        // What happened?
        let history = card(&p).child(card_title(t("versus.history"), &p))
            .when(view.history.is_empty(), |d| d.child(empty(t("versus.noHistory"), &p)))
            .children(view.history.iter().rev().take(20).enumerate().map(|(i, entry)| {
                let names: Vec<String> = entry.players.iter().map(|id| self.player_name(id)).collect();
                let opponents = if names.len() >= 2 { tf("versus.vs", &[("a", &names[0]), ("b", &names[1])]) } else { names.join("") };
                let mut detail = vec![mode_label(&entry.mode)];
                if let Some(reason) = reason_label(&entry.reason) { detail.push(reason) }
                if let Some(secs) = seconds_since(&entry.finished_at) { detail.push(tf("versus.ago", &[("time", &duration(secs))])) }
                let length = chrono::DateTime::parse_from_rfc3339(&entry.started_at).ok().zip(chrono::DateTime::parse_from_rfc3339(&entry.finished_at).ok())
                    .map(|(start, end)| (end - start).num_seconds().max(0));
                if let Some(secs) = length { detail.push(tf("versus.lasted", &[("time", &format!("{}:{:02}", secs / 60, secs % 60))])) }
                let result = if entry.winner.is_empty() {
                    kit::badge(t("versus.draw"), p.surface_soft, p.muted)
                } else {
                    kit::badge(tf("versus.winner", &[("name", &self.player_name(&entry.winner))]), p.brand_soft, p.brand_dark)
                };
                row(&p).id(("history", i))
                    .child(icon(if entry.winner.is_empty() { "minus" } else { "trophy" }, 18., if entry.winner.is_empty() { p.muted } else { p.brand }))
                    .child(lines(opponents, detail.join(" · "), &p))
                    .child(result)
            }));

        // Settings, folded: they rarely change.
        let open = self.settings_open;
        let settings_card = card(&p)
            .child(div().id("settings-fold").flex().items_center().gap(px(12.)).cursor_pointer()
                .child(icon("settings", 18., p.muted))
                .child(div().flex_1().font_weight(FontWeight::SEMIBOLD).text_size(px(14.)).child(t("versus.settings")))
                .child(icon(if open { "chevron-up" } else { "chevron-down" }, 16., p.muted))
                .on_click(cx.listener(|this, _, _, cx| { this.settings_open = !this.settings_open; cx.notify() })))
            .when(open, |d| d
                .child(row(&p).mt(px(12.)).justify_between()
                    .child(div().flex_1().font_weight(FontWeight::SEMIBOLD).child(t("versus.bots")))
                    .child(kit::switch("bots", settings.bots_enabled, &p).on_click(cx.listener(|this, _, _, cx| {
                        let mut settings = this.view.settings.clone();
                        settings.bots_enabled = !settings.bots_enabled;
                        this.save_settings(settings, cx);
                    }))))
                .child(row(&p).items_end()
                    .child(div().w(px(200.)).child(kit::field(t("versus.botDelay"), forms::input(&self.delay), None, &p)))
                    .child(kit::button("save-delay", Kind::Secondary, t("common.apply"), Some("check"), busy, &p).on_click(cx.listener(|this, _, _, cx| this.save_delay(cx))))));

        div().id("versus").size_full().overflow_y_scroll().child(div().max_w(px(960.)).mx_auto().p(px(32.)).flex().flex_col().gap(px(16.))
            .child(kit::heading(t("versus.title"), &p))
            .children([&self.poll_error, &self.error].into_iter().filter(|e| !e.is_empty()).map(|e| div().p(px(12.)).rounded(px(8.)).border_1().border_color(p.danger_line).bg(p.danger_soft).text_color(p.danger).child(e.clone())))
            .when_some(self.notice.clone(), |d, notice| d.child(div().p(px(12.)).rounded(px(8.)).bg(p.brand_soft).text_color(p.brand_dark).child(notice)))
            .child(banner)
            .child(devices)
            .child(live)
            .child(history)
            .child(settings_card))
    }
}
