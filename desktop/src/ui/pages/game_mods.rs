//! Game modifications of the selected emulator: each modification of the
//! server catalog is off, on in local mode, or on in local and official
//! mode (its "also online" box). Changes stay on the page until Apply installs them on the emulator;
//! switching modes then installs the right ones by itself.
//!
//! The custom battle AI card also lists the battle AI models imported on
//! the server: importing or deleting one takes effect at once, choosing one
//! is a change like the others.

use crate::ui::app::PageEvent;
use crate::api::{AndroidDevice, Api, GameModEntry, GameModStatus, GameModel};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::forms;
use crate::ui::kit::{self, icon, pal, Kind};
use crate::ui::tasks::spawn_api;
use gpui_kit::component::input::InputState;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use serde_json::{json, Value};
use std::time::Duration;

/// Sanity bounds only (as on the server).
const MAX_CARDS: i64 = 9999;
const MAX_PACKS: i64 = 9999;

const CUSTOM_AI: &str = "customBattleAI";

#[derive(Clone, Copy, PartialEq, Eq)]
enum Action {
    Apply,
    Restore,
}

/// Where a modification is on.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Mode {
    Off,
    Local,
    /// Local and official mode.
    Online,
}

impl Mode {
    fn of(entry: &GameModEntry) -> Mode {
        match (entry.enabled, entry.official) {
            (false, _) => Mode::Off,
            (true, false) => Mode::Local,
            (true, true) => Mode::Online,
        }
    }
}

pub struct GameModsPage {
    api: Api,
    status: GameModStatus,
    loaded: bool,
    synced: bool,
    /// The emulator the page is for, and the known ones.
    serial: String,
    devices: Vec<AndroidDevice>,
    /// Draft of each modification's mode, saved with Apply.
    modes: std::collections::BTreeMap<String, Mode>,
    running: Option<Action>,
    step: Option<String>,
    error: String,
    notice: Option<String>,
    cards: Entity<InputState>,
    counts: Entity<InputState>,
    /// Draft of the custom battle AI model: name and fingerprint.
    ai_model: Option<(String, String)>,
    /// A model import or deletion is running.
    models_busy: bool,
    _poll: Task<()>,
}

impl EventEmitter<PageEvent> for GameModsPage {}

/// The "boosters" settings typed on the page.
fn boosters_settings(cards: &str, counts: &str) -> Result<Value, String> {
    let cards: i64 = cards.trim().parse().ok().filter(|c| (1..=MAX_CARDS).contains(c)).ok_or_else(|| tf("gameMods.boosters.invalidCards", &[("max", &MAX_CARDS)]))?;
    let mut list: Vec<i64> = Vec::new();
    for part in counts.split([',', ';', ' ']).map(str::trim).filter(|s| !s.is_empty()) {
        let value: i64 = part.parse().map_err(|_| tf("gameMods.boosters.invalidCount", &[("value", &part)]))?;
        if value <= 10 {
            return Err(tf("gameMods.boosters.countTooSmall", &[("value", &value)]));
        }
        if value > MAX_PACKS {
            return Err(tf("gameMods.boosters.countTooLarge", &[("value", &value), ("max", &MAX_PACKS)]));
        }
        if value.to_string().starts_with("10") {
            return Err(tf("gameMods.boosters.countStartsWithTen", &[("value", &value)]));
        }
        if list.contains(&value) {
            return Err(tf("gameMods.boosters.countTwice", &[("value", &value)]));
        }
        list.push(value);
    }
    for a in &list {
        for b in &list {
            if a != b && b.to_string().starts_with(&a.to_string()) {
                return Err(tf("gameMods.boosters.countsClash", &[("a", a), ("b", b)]));
            }
        }
    }
    if list.is_empty() {
        return Err(t("gameMods.boosters.noCount"));
    }
    list.sort_unstable();
    Ok(json!({ "cards": cards, "packCounts": list }))
}

/// The official pack counts a list of chosen counts hides (2 when 25 is
/// chosen: the game plays the animations whose name starts with the count).
fn hidden_counts(counts: &[i64]) -> Vec<i64> {
    (2..=9).filter(|c| counts.iter().any(|n| n.to_string().starts_with(&c.to_string()))).collect()
}

fn join(values: &[i64]) -> String { values.iter().map(|v| v.to_string()).collect::<Vec<_>>().join(", ") }

/// Translates the server's progress message (in English).
fn step_label(message: &str) -> String {
    const STEPS: &[(&str, &str)] = &[
        ("Checking the game", "gameMods.step.checking"),
        ("Reading the original game files", "gameMods.step.originals"),
        ("Building modification", "gameMods.step.building"),
        ("Writing the modified game files", "gameMods.step.writing"),
        ("Copying", "gameMods.step.copying"),
        ("Restoring the original game files", "gameMods.step.restoring"),
    ];
    STEPS.iter().find(|(prefix, _)| message.starts_with(prefix)).map(|(_, key)| t(key)).unwrap_or_else(|| t("gameMods.step.working"))
}

impl GameModsPage {
    pub fn new(api: Api, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let mut page = GameModsPage {
            api,
            status: GameModStatus::default(),
            loaded: false,
            synced: false,
            serial: String::new(),
            devices: Vec::new(),
            modes: Default::default(),
            running: None,
            step: None,
            error: String::new(),
            notice: None,
            cards: forms::text_state("20", "20", window, cx),
            counts: forms::text_state("15, 50", "15, 50", window, cx),
            ai_model: None,
            models_busy: false,
            _poll: Task::ready(()),
        };
        page.reload(cx);
        page
    }

    /// The selected emulator and the known ones; another emulator reloads
    /// the page (its changes not applied are dropped).
    pub fn set_context(&mut self, serial: String, devices: Vec<AndroidDevice>, cx: &mut Context<Self>) {
        self.devices = devices;
        if serial != self.serial {
            let first = self.serial.is_empty();
            self.serial = serial;
            if !first && self.running.is_none() {
                self.notice = None;
                self.error.clear();
                self.reload(cx);
            }
        }
    }

    fn reload(&mut self, cx: &mut Context<Self>) {
        spawn_api(cx, &self.api, |api| api.game_mods(), |page, result, _| match result {
            Ok(status) => page.set_status(status),
            Err(error) => page.error = error.to_string(),
        });
    }

    fn set_status(&mut self, status: GameModStatus) {
        self.modes = status.settings.modifications.iter().map(|(id, e)| (id.clone(), Mode::of(e))).collect();
        self.ai_model = saved_model(status.settings.modifications.get(CUSTOM_AI));
        self.status = status;
        self.loaded = true;
        self.synced = false;
    }

    fn entry(&self, id: &str) -> GameModEntry {
        self.status.settings.modifications.get(id).cloned().unwrap_or_default()
    }

    fn mode(&self, id: &str) -> Mode { self.modes.get(id).copied().unwrap_or(Mode::Off) }

    /// The name of an emulator, as the device picker shows it.
    fn device_name(&self, serial: &str) -> String {
        self.devices.iter()
            .find(|d| d.serial == serial || d.aliases.as_ref().is_some_and(|a| a.iter().any(|s| s == serial)))
            .map(|d| crate::ui::device::unique_title(d, &self.devices))
            .unwrap_or_else(|| serial.to_string())
    }

    /// The boosters settings typed on the page, when they differ from the
    /// saved ones (an error counts as a change: Apply shows it).
    fn boosters_changed(&self, cx: &App) -> bool {
        if self.mode("boosters") == Mode::Off { return false }
        match boosters_settings(&forms::text(&self.cards, cx), &forms::text(&self.counts, cx)) {
            Ok(value) => value != self.entry("boosters").settings,
            Err(_) => true,
        }
    }

    /// The number of modifications changed on the page.
    fn changes(&self, cx: &App) -> usize {
        let modes = self.status.settings.modifications.iter().filter(|(id, e)| self.mode(id) != Mode::of(e)).count();
        let boosters = self.mode("boosters") == Mode::of(&self.entry("boosters")) && self.boosters_changed(cx);
        let entry = self.entry(CUSTOM_AI);
        let model = self.mode(CUSTOM_AI) != Mode::Off && self.mode(CUSTOM_AI) == Mode::of(&entry) && self.ai_model != saved_model(Some(&entry));
        modes + usize::from(boosters) + usize::from(model)
    }

    /// Follows the server's progress while an action runs.
    fn follow(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let background = cx.background_executor().clone();
        self._poll = cx.spawn(async move |this, cx| loop {
            background.timer(Duration::from_millis(800)).await;
            let probe = api.clone();
            let result = background.spawn(async move { probe.control_status() }).await;
            let Ok(live) = this.update(cx, |page, cx| {
                if let Some(step) = result.ok().filter(|s| s.busy).and_then(|s| s.step) {
                    page.step = Some(step_label(&step));
                    cx.notify();
                }
                page.running.is_some()
            }) else { return };
            if !live { return }
        });
    }

    fn start(&mut self, action: Action, cx: &mut Context<Self>) -> bool {
        if self.running.is_some() || !self.loaded { return false }
        self.error.clear();
        self.notice = None;
        self.running = Some(action);
        self.step = None;
        self.follow(cx);
        true
    }

    fn apply(&mut self, cx: &mut Context<Self>) {
        if self.running.is_some() || !self.loaded { return }
        let mut settings = self.status.settings.clone();
        for (id, entry) in settings.modifications.iter_mut() {
            let mode = self.mode(id);
            entry.enabled = mode != Mode::Off;
            entry.official = mode == Mode::Online;
            if id == CUSTOM_AI && entry.enabled {
                match &self.ai_model {
                    Some((name, sha)) => entry.settings = json!({ "model": name, "sha256": sha }),
                    None => {
                        self.error = t("gameMods.customBattleAI.noModel");
                        cx.notify();
                        return;
                    }
                }
            }
            if id == "boosters" && entry.enabled {
                match boosters_settings(&forms::text(&self.cards, cx), &forms::text(&self.counts, cx)) {
                    Ok(value) => entry.settings = value,
                    Err(message) => {
                        self.error = message;
                        cx.notify();
                        return;
                    }
                }
            }
        }
        if !self.start(Action::Apply, cx) { return }
        spawn_api(cx, &self.api, move |api| {
            api.save_game_mods(&settings)?;
            api.apply_game_mods()
        }, |page, result, cx| page.finish(result, "gameMods.applied", cx));
    }

    /// Drops the changes made on the page.
    fn cancel(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let status = self.status.clone();
        self.set_status(status);
        self.error.clear();
        self.sync_boosters(window, cx);
        cx.notify();
    }

    fn restore(&mut self, cx: &mut Context<Self>) {
        if !self.start(Action::Restore, cx) { return }
        spawn_api(cx, &self.api, |api| api.restore_game_mods(), |page, result, cx| page.finish(result, "gameMods.restored", cx));
    }

    fn finish(&mut self, result: anyhow::Result<GameModStatus>, notice: &str, cx: &mut Context<Self>) {
        self.running = None;
        self.step = None;
        self._poll = Task::ready(());
        match result {
            Ok(status) => {
                let failed: Vec<String> = status.modifications.iter().filter(|m| m.status != "applied").map(|m| self.title(&m.id)).collect();
                self.set_status(status);
                self.notice = Some(if failed.is_empty() { t(notice) } else { tf("gameMods.partly", &[("names", &failed.join(", "))]) });
            }
            Err(error) => {
                let message = error.to_string();
                // The server refuses while the game runs other data than the
                // prepared one; the update window offers to update.
                self.error = if message.to_lowercase().contains("game update detected") { t("gameMods.needsUpdate") } else { message };
                self.reload(cx);
            }
        }
        // The pack limits changed: the Packs page reloads them.
        cx.emit(PageEvent::Refresh);
    }

    fn title(&self, id: &str) -> String { t(&format!("gameMods.{id}.title")) }

    /// The switch of a modification: off, or on in local mode (it keeps
    /// its "also online" choice off).
    fn switch(&self, id: &'static str, p: &Palette, cx: &mut Context<Self>) -> Stateful<Div> {
        let busy = self.running.is_some();
        let on = self.mode(id) != Mode::Off;
        kit::switch(SharedString::from(format!("{id}-switch")), on, p).when(!busy, |d| d.on_click(cx.listener(move |this, _, _, cx| {
            this.modes.insert(id.into(), if on { Mode::Off } else { Mode::Local });
            this.notice = None;
            cx.notify();
        })))
    }

    /// The "also online" choice, for an enabled modification the catalog
    /// lets stay in official mode.
    fn online_option(&self, id: &'static str, p: &Palette, cx: &mut Context<Self>) -> Option<Div> {
        let allowed = self.status.catalog.iter().any(|d| d.id == id && d.official);
        let mode = self.mode(id);
        if !allowed || mode == Mode::Off { return None }
        let busy = self.running.is_some();
        let online = mode == Mode::Online;
        Some(div().mt(px(12.)).pl(px(32.)).flex().flex_col()
            .child(kit::checkbox(SharedString::from(format!("{id}-online")), online, t("gameMods.online"), p).when(!busy, |d| d.on_click(cx.listener(move |this, _, _, cx| {
                this.modes.insert(id.into(), if online { Mode::Local } else { Mode::Online });
                this.notice = None;
                cx.notify();
            }))))
            .when(online, |d| d.child(div().text_size(px(12.)).text_color(p.muted).child(t("gameMods.onlineHint")))))
    }

    /// The title row of a modification.
    fn header(&self, id: &'static str, glyph: &'static str, p: &Palette, cx: &mut Context<Self>) -> Div {
        let on = self.mode(id) != Mode::Off;
        let failed = self.status.modifications.iter().find(|m| m.id == id && m.status != "applied").filter(|_| self.status.applied && Mode::of(&self.entry(id)) != Mode::Off);
        div().flex().items_center().gap(px(12.))
            .child(icon(glyph, 20., if on { p.brand } else { p.muted }))
            .child(div().flex_1().min_w_0().flex().flex_col().gap(px(2.))
                .child(div().flex().items_center().gap(px(8.))
                    .child(div().text_size(px(15.)).font_weight(FontWeight::BOLD).text_color(p.ink).child(self.title(id)))
                    .when_some(failed, |d, r| d.child(kit::badge(t(if r.status == "incompatible" { "gameMods.state.incompatible" } else { "gameMods.state.failed" }), p.danger_soft, p.danger))))
                .child(div().text_size(px(13.)).text_color(p.muted).child(t(&format!("gameMods.{id}.description")))))
            .child(self.switch(id, p, cx))
    }

    fn error_line(&self, id: &str, p: &Palette) -> Option<Div> {
        self.status.modifications.iter().find(|m| m.id == id && m.status != "applied" && !m.message.is_empty())
            .map(|r| div().mt(px(10.)).text_size(px(12.)).text_color(p.danger).child(r.message.clone()))
    }

    fn simple_card(&self, id: &'static str, glyph: &'static str, p: &Palette, cx: &mut Context<Self>) -> Div {
        card(p).child(self.header(id, glyph, p, cx)).children(self.online_option(id, p, cx)).children(self.error_line(id, p))
    }

    fn boosters_card(&self, p: &Palette, cx: &mut Context<Self>) -> Div {
        let id = "boosters";
        let on = self.mode(id) != Mode::Off;
        let counts: Vec<i64> = forms::text(&self.counts, cx).split([',', ';', ' ']).filter_map(|s| s.trim().parse().ok()).collect();
        let hidden = hidden_counts(&counts);
        card(p)
            .child(self.header(id, "pack-studio", p, cx))
            .when(on, |d| d
                .child(div().mt(px(16.)).flex().flex_wrap().gap(px(16.))
                    .child(div().w(px(180.)).child(kit::field(t("gameMods.boosters.cards"), forms::input(&self.cards), None, p)))
                    .child(div().flex_1().min_w(px(260.)).child(kit::field(t("gameMods.boosters.counts"), forms::input(&self.counts), Some(t("gameMods.boosters.countsHint")), p))))
                .when(!hidden.is_empty(), |d| d.child(div().mt(px(10.)).text_size(px(12.)).text_color(p.warning).child(tf("gameMods.boosters.hidden", &[("counts", &join(&hidden))])))))
            .children(self.error_line(id, p))
    }

    /// Asks for a model file and imports it; the imported model is chosen.
    fn import_model(&mut self, cx: &mut Context<Self>) {
        if self.models_busy || self.running.is_some() { return }
        let picked = cx.prompt_for_paths(PathPromptOptions { files: true, directories: false, multiple: false, prompt: Some(t("gameMods.customBattleAI.pick").into()) });
        cx.spawn(async move |this, cx| {
            let Ok(Ok(Some(paths))) = picked.await else { return };
            let Some(path) = paths.into_iter().next() else { return };
            let _ = this.update(cx, |page, cx| {
                page.models_busy = true;
                page.error.clear();
                let before: Vec<String> = page.status.models.iter().map(|m| m.name.clone()).collect();
                let path = path.to_string_lossy().to_string();
                spawn_api(cx, &page.api, move |api| api.import_game_model(&path), move |page, result, _| {
                    page.models_busy = false;
                    match result {
                        Ok(status) => {
                            if let Some(new) = status.models.iter().find(|m| !before.contains(&m.name)) {
                                page.ai_model = Some((new.name.clone(), new.sha256.clone()));
                            }
                            page.status.models = status.models;
                        }
                        Err(error) => page.error = error.to_string(),
                    }
                });
                cx.notify();
            });
        }).detach();
    }

    fn delete_model(&mut self, name: String, cx: &mut Context<Self>) {
        if self.models_busy || self.running.is_some() { return }
        self.models_busy = true;
        self.error.clear();
        spawn_api(cx, &self.api, { let name = name.clone(); move |api| api.delete_game_model(&name) }, move |page, result, _| {
            page.models_busy = false;
            match result {
                Ok(status) => {
                    if page.ai_model.as_ref().is_some_and(|(n, _)| *n == name) {
                        page.ai_model = None;
                    }
                    page.status.models = status.models;
                }
                Err(error) => page.error = error.to_string(),
            }
        });
    }

    fn model_row(&self, index: usize, model: &GameModel, p: &Palette, cx: &mut Context<Self>) -> Stateful<Div> {
        let busy = self.running.is_some() || self.models_busy;
        let chosen = self.ai_model.as_ref().is_some_and(|(n, s)| *n == model.name && *s == model.sha256);
        let pick = (model.name.clone(), model.sha256.clone());
        let name = model.name.clone();
        div().id(("game-model", index)).flex().items_center().gap(px(10.)).px(px(12.)).py(px(8.)).rounded(px(8.)).border_1()
            .border_color(if chosen { p.brand } else { p.line }).when(chosen, |d| d.bg(p.brand_soft))
            .when(!busy, |d| d.cursor_pointer().on_click(cx.listener(move |this, _, _, cx| {
                this.ai_model = Some(pick.clone());
                this.notice = None;
                cx.notify();
            })))
            .child(div().size(px(16.)).flex_none().rounded_full().border_1().border_color(if chosen { p.brand } else { p.control_border })
                .flex().items_center().justify_center().when(chosen, |d| d.child(div().size(px(8.)).rounded_full().bg(p.brand))))
            .child(div().flex_1().min_w_0().flex().flex_col()
                .child(div().text_size(px(13.)).font_weight(FontWeight::SEMIBOLD).text_color(p.ink).child(model.name.clone()))
                .child(div().text_size(px(11.)).text_color(p.muted).child(tf("gameMods.customBattleAI.size", &[("mb", &format!("{:.1}", model.size as f64 / 1_048_576.0)), ("id", &&model.sha256[..12.min(model.sha256.len())])]))))
            .child(kit::button(SharedString::from(format!("game-model-delete-{index}")), Kind::Quiet, t("gameMods.customBattleAI.delete"), Some("trash"), busy, p)
                .when(!busy, |b| b.on_click(cx.listener(move |this, _, _, cx| this.delete_model(name.clone(), cx)))))
    }

    fn custom_ai_card(&self, p: &Palette, cx: &mut Context<Self>) -> Div {
        let on = self.mode(CUSTOM_AI) != Mode::Off;
        let busy = self.running.is_some() || self.models_busy;
        let models = self.status.models.clone();
        let missing = self.ai_model.as_ref().is_some_and(|(n, s)| !models.iter().any(|m| m.name == *n && m.sha256 == *s));
        card(p)
            .child(self.header(CUSTOM_AI, "brain", p, cx))
            .when(on, |d| d
                .child(div().mt(px(16.)).flex().flex_col().gap(px(8.))
                    .when(models.is_empty(), |d| d.child(div().text_size(px(13.)).text_color(p.muted).child(t("gameMods.customBattleAI.none"))))
                    .children(models.iter().enumerate().map(|(i, m)| self.model_row(i, m, p, cx)))
                    .when(missing, |d| d.child(div().text_size(px(12.)).text_color(p.warning).child(t("gameMods.customBattleAI.missing")))))
                .child(div().mt(px(12.)).flex().items_center().gap(px(12.))
                    .child(kit::button("game-model-import", Kind::Secondary, t("gameMods.customBattleAI.import"), Some("upload"), busy, p)
                        .when(!busy, |b| b.on_click(cx.listener(|this, _, _, cx| this.import_model(cx)))))
                    .when(self.models_busy, |d| d.child(kit::spinner(16., p.muted)))
                    .child(div().flex_1().text_size(px(12.)).text_color(p.muted).child(t("gameMods.customBattleAI.hint")))))
            .children(self.error_line(CUSTOM_AI, p))
    }

    /// Fills the boosters fields from the saved settings.
    fn sync_boosters(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let settings = self.entry("boosters").settings;
        if let Some(cards) = settings.get("cards").and_then(Value::as_i64) {
            forms::set_text(&self.cards, &cards.to_string(), window, cx);
        }
        if let Some(counts) = settings.get("packCounts").and_then(Value::as_array) {
            let counts: Vec<i64> = counts.iter().filter_map(Value::as_i64).collect();
            forms::set_text(&self.counts, &join(&counts), window, cx);
        }
    }

    /// The emulator, its state and its actions.
    fn device_card(&self, p: &Palette, cx: &mut Context<Self>) -> Div {
        let busy = self.running.is_some() || !self.loaded;
        let modified = self.status.applied || self.status.device.is_some();
        let name = if self.status.serial.is_empty() { t("gameMods.device.none") } else { self.device_name(&self.status.serial) };
        card(p).child(div().flex().flex_wrap().items_center().gap(px(12.))
            .child(icon("smartphone", 20., p.ink))
            .child(div().flex_1().min_w(px(200.)).flex().flex_col().gap(px(2.))
                .child(div().text_size(px(15.)).font_weight(FontWeight::BOLD).text_color(p.ink).child(name))
                .child(div().text_size(px(13.)).text_color(p.muted).child(t(if modified { "gameMods.device.modified" } else { "gameMods.device.original" }))))
            .child(kit::button("game-mods-restore", Kind::Secondary, t("gameMods.restore"), Some("rotate-ccw"), busy || !modified, p)
                .when(!busy && modified, |b| b.on_click(cx.listener(|this, _, _, cx| this.restore(cx))))))
    }

    /// The changes to apply, right under the modifications, shown only when
    /// there are some.
    fn changes_bar(&self, p: &Palette, cx: &mut Context<Self>) -> Option<Div> {
        let changes = self.changes(cx);
        if changes == 0 && !self.status.pending { return None }
        let busy = self.running.is_some() || !self.loaded;
        let device = self.device_name(&self.status.serial);
        let title = match changes {
            0 => tf("gameMods.bar.pending", &[("device", &device)]),
            1 => tf("gameMods.bar.one", &[("device", &device)]),
            n => tf("gameMods.bar.many", &[("count", &n), ("device", &device)]),
        };
        Some(div().flex().flex_wrap().items_center().gap(px(12.)).p(px(16.)).rounded(px(10.)).border_1().border_color(p.brand).bg(p.panel)
            .child(div().flex_1().min_w(px(220.)).flex().flex_col().gap(px(2.))
                .child(div().text_size(px(14.)).font_weight(FontWeight::BOLD).text_color(p.ink).child(title))
                .child(div().text_size(px(12.)).text_color(p.muted).child(t("gameMods.bar.note"))))
            .when(changes > 0, |d| d.child(kit::button("game-mods-cancel", Kind::Quiet, t("gameMods.cancel"), None, busy, p)
                .when(!busy, |b| b.on_click(cx.listener(|this, _, window, cx| this.cancel(window, cx))))))
            .child(kit::button("game-mods-apply", Kind::Primary, t("gameMods.apply"), Some("check"), busy, p)
                .when(!busy, |b| b.on_click(cx.listener(|this, _, _, cx| this.apply(cx))))))
    }
}

/// The model chosen in saved custom battle AI settings.
fn saved_model(entry: Option<&GameModEntry>) -> Option<(String, String)> {
    let settings = &entry?.settings;
    let name = settings.get("model").and_then(Value::as_str).filter(|s| !s.is_empty())?;
    let sha = settings.get("sha256").and_then(Value::as_str).unwrap_or_default();
    Some((name.to_string(), sha.to_string()))
}

fn card(p: &Palette) -> Div {
    div().p(px(20.)).rounded(px(10.)).border_1().border_color(p.line).bg(p.panel).flex().flex_col()
}

impl Render for GameModsPage {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        if self.loaded && !self.synced {
            self.synced = true;
            self.sync_boosters(window, cx);
        }
        let progress = self.running.map(|action| {
            let text = self.step.clone().unwrap_or_else(|| t(if action == Action::Apply { "gameMods.applying" } else { "gameMods.restoring" }));
            div().flex().items_center().gap(px(10.)).p(px(12.)).rounded(px(8.)).bg(p.surface_soft).text_size(px(13.))
                .child(kit::spinner(16., p.muted)).child(text)
        });
        let cards: Vec<Div> = self.status.catalog.clone().iter().filter_map(|d| match d.id.as_str() {
            "boosters" => Some(self.boosters_card(&p, cx)),
            "darkMode" => Some(self.simple_card("darkMode", "moon", &p, cx)),
            "autoBattle" => Some(self.simple_card("autoBattle", "swords", &p, cx)),
            CUSTOM_AI => Some(self.custom_ai_card(&p, cx)),
            _ => None,
        }).collect();
        let bar = self.changes_bar(&p, cx);
        div().id("game-mods").size_full().overflow_y_scroll().child(div().max_w(px(960.)).mx_auto().p(px(32.)).flex().flex_col().gap(px(16.))
            .child(kit::heading(t("gameMods.title"), &p))
            .child(div().text_size(px(14.)).text_color(p.muted).child(t("gameMods.intro")))
            .child(self.device_card(&p, cx))
            .when(!self.error.is_empty(), |d| d.child(div().p(px(12.)).rounded(px(8.)).border_1().border_color(p.danger_line).bg(p.danger_soft).text_color(p.danger).child(self.error.clone())))
            .when_some(self.notice.clone(), |d, notice| d.child(div().p(px(12.)).rounded(px(8.)).bg(p.brand_soft).text_color(p.brand_dark).child(notice)))
            .children(cards)
            .when_some(bar, |d, bar| d.child(bar))
            .when_some(progress, |d, progress| d.child(progress)))
    }
}
