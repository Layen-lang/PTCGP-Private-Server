//! Game modifications of the selected emulator: each modification of the
//! server catalog is off, on in local mode, or on everywhere (official mode
//! too). Changes stay on the page until they are installed on the emulator;
//! switching modes then installs the right ones by itself.
//!
//! The custom battle AI card also lists the battle AI models imported on
//! the server: importing or deleting one takes effect at once, choosing one
//! is a change like the others. The game speed changes at once too, even in
//! a running game, where its modification is installed.

use crate::api::{AndroidDevice, Api, GameModEntry, GameModStatus, GameModel};
use crate::i18n::{t, tf};
use crate::theme::Palette;
use crate::ui::app::PageEvent;
use crate::ui::forms;
use crate::ui::game_icons;
use crate::ui::game_look::*;
use crate::ui::kit::{self, icon, pal, Kind};
use crate::ui::number_field::{NumberChanged, NumberField, Steps};
use crate::ui::spotlight::Spotlight;
use crate::ui::tasks::spawn_api;
use gpui_kit::component::input::{Input, InputEvent, InputState};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use serde_json::{json, Value};
use std::time::Duration;

/// Sanity bounds only (as on the server).
const MAX_CARDS: i64 = 9999;
const MAX_PACKS: i64 = 9999;

const CUSTOM_AI: &str = "customBattleAI";
const SPEED: &str = "gameSpeed";
/// As on the server.
const MAX_SPEED: i64 = 30;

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
    /// The emulator the page is for, and the known ones.
    serial: String,
    devices: Vec<AndroidDevice>,
    /// Draft of each modification's mode, saved with Apply.
    modes: std::collections::BTreeMap<String, Mode>,
    running: Option<Action>,
    step: Option<String>,
    error: String,
    notice: Option<String>,
    /// Draft of the giant openings: cards per pack and packs per opening.
    cards: i64,
    counts: Vec<i64>,
    cards_field: Entity<NumberField>,
    /// The number of packs being added, and why it cannot be.
    count_field: Entity<InputState>,
    count_error: Option<String>,
    /// Draft of the custom battle AI model: name and fingerprint.
    ai_model: Option<(String, String)>,
    /// A model import or deletion is running.
    models_busy: bool,
    /// The game speed chosen, and whether it is on its way to the game.
    speed: i64,
    speed_field: Entity<NumberField>,
    speed_sending: bool,
    spotlight: Spotlight,
    _poll: Task<()>,
    _subs: Vec<Subscription>,
}

impl EventEmitter<PageEvent> for GameModsPage {}

/// Numbers of cards a pack can have.
const CARD_STEPS: Steps = Steps::Range { min: 1, max: MAX_CARDS, step: 5 };
const SPEED_STEPS: Steps = Steps::Range { min: 1, max: MAX_SPEED, step: 1 };

/// Why the game cannot offer this number of packs next to the others.
fn count_problem(value: i64, others: &[i64]) -> Option<String> {
    if value <= 10 { return Some(tf("gameMods.boosters.countTooSmall", &[("value", &value)])) }
    if value > MAX_PACKS { return Some(tf("gameMods.boosters.countTooLarge", &[("value", &value), ("max", &MAX_PACKS)])) }
    let text = value.to_string();
    if text.starts_with("10") { return Some(tf("gameMods.boosters.countStartsWithTen", &[("value", &value)])) }
    if others.contains(&value) { return Some(tf("gameMods.boosters.countTwice", &[("value", &value)])) }
    let clash = others.iter().find(|other| other.to_string().starts_with(&text) || text.starts_with(&other.to_string()))?;
    let (a, b) = (value.min(*clash), value.max(*clash));
    Some(tf("gameMods.boosters.countsClash", &[("a", &a), ("b", &b)]))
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
        let cards_field = cx.new(|cx| NumberField::new(["fewer-mod-cards", "more-mod-cards"], CARD_STEPS, window, cx));
        let count_field = forms::text_state("", &t("gameMods.boosters.add"), window, cx);
        let speed_field = cx.new(|cx| NumberField::new(["slower-game", "faster-game"], SPEED_STEPS, window, cx));
        let subs = vec![
            cx.subscribe(&speed_field, |this: &mut Self, _, event: &NumberChanged, cx| { this.speed = event.0; this.notice = None; this.send_speed(cx); cx.notify() }),
            cx.subscribe(&cards_field, |this: &mut Self, _, event: &NumberChanged, cx| { this.cards = event.0; this.notice = None; cx.notify() }),
            cx.subscribe_in(&count_field, window, |this: &mut Self, _, event: &InputEvent, window, cx| match event {
                InputEvent::PressEnter { .. } => this.add_count(window, cx),
                InputEvent::Change => { this.count_error = None; cx.notify() }
                _ => {}
            }),
        ];
        let mut page = GameModsPage {
            api,
            status: GameModStatus::default(),
            loaded: false,
            serial: String::new(),
            devices: Vec::new(),
            modes: Default::default(),
            running: None,
            step: None,
            error: String::new(),
            notice: None,
            cards: 20,
            counts: vec![15, 50],
            cards_field,
            count_field,
            count_error: None,
            ai_model: None,
            models_busy: false,
            speed: 2,
            speed_field,
            speed_sending: false,
            spotlight: Spotlight::default(),
            _poll: Task::ready(()),
            _subs: subs,
        };
        page.reload(cx);
        page
    }

    /// Leads the user to a modification.
    pub fn reveal(&mut self, id: &'static str, cx: &mut Context<Self>) {
        self.spotlight.show(id);
        cx.notify();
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
        self.ai_model = saved_model(&status.settings.modifications.get(CUSTOM_AI).cloned().unwrap_or_default());
        self.status = status;
        self.loaded = true;
        self.count_error = None;
        let settings = self.entry("boosters").settings;
        self.speed = saved_speed(&self.entry(SPEED)).unwrap_or(self.speed);
        if let Some(cards) = settings.get("cards").and_then(Value::as_i64) { self.cards = cards }
        if let Some(counts) = settings.get("packCounts").and_then(Value::as_array) { self.counts = counts.iter().filter_map(Value::as_i64).collect() }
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

    /// The giant openings of the page, as they are saved.
    fn boosters(&self) -> Value { json!({ "cards": self.cards, "packCounts": self.counts }) }

    /// Whether a modification differs from what is saved.
    fn changed(&self, id: &str) -> bool {
        let entry = self.entry(id);
        self.mode(id) != Mode::of(&entry) || (entry.enabled && match id {
            "boosters" => self.boosters() != entry.settings,
            CUSTOM_AI => self.ai_model != saved_model(&entry),
            SPEED => !self.speed_live() && Some(self.speed) != saved_speed(&entry),
            _ => false,
        })
    }

    /// Whether the emulator's game takes a new speed without an
    /// installation: its modification is installed and stays on.
    fn speed_live(&self) -> bool {
        self.mode(SPEED) == Mode::Local && self.entry(SPEED).enabled && self.status.modifications.iter().any(|m| m.id == SPEED && m.status == "applied")
    }

    /// Gives the chosen speed to the game, one request at a time: the speed
    /// chosen meanwhile follows.
    fn send_speed(&mut self, cx: &mut Context<Self>) {
        let speed = self.speed;
        if self.speed_sending || self.running.is_some() || !self.speed_live() || Some(speed) == saved_speed(&self.entry(SPEED)) { return }
        self.speed_sending = true;
        self.error.clear();
        let serial = self.serial.clone();
        spawn_api(cx, &self.api, move |api| api.set_game_speed(speed), move |page: &mut Self, result, cx| {
            page.speed_sending = false;
            // Another emulator has its own speed, loaded meanwhile.
            if page.serial != serial { return }
            match result {
                Ok(status) => {
                    page.status = status;
                    page.send_speed(cx);
                }
                Err(error) => {
                    page.error = error.to_string();
                    page.speed = saved_speed(&page.entry(SPEED)).unwrap_or(page.speed);
                }
            }
        });
    }

    /// Adds the number of packs typed.
    fn add_count(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let text = forms::text(&self.count_field, cx).trim().to_owned();
        if text.is_empty() || self.running.is_some() { return }
        self.count_error = match text.parse() {
            Ok(value) => count_problem(value, &self.counts).or_else(|| { self.counts.push(value); self.counts.sort_unstable(); self.notice = None; None }),
            Err(_) => Some(tf("gameMods.boosters.invalidCount", &[("value", &text)])),
        };
        if self.count_error.is_none() { forms::set_text(&self.count_field, "", window, cx) }
        cx.notify();
    }

    /// The number of modifications changed on the page.
    fn changes(&self) -> usize { self.status.settings.modifications.keys().filter(|id| self.changed(id)).count() }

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
                let Some((name, sha)) = &self.ai_model else {
                    self.error = t("gameMods.customBattleAI.noModel");
                    cx.notify();
                    return;
                };
                entry.settings = json!({ "model": name, "sha256": sha });
            }
            if id == SPEED && entry.enabled { entry.settings = json!({ "speed": self.speed }) }
            if id == "boosters" && entry.enabled {
                if self.counts.is_empty() {
                    self.count_error = Some(t("gameMods.boosters.noCount"));
                    cx.notify();
                    return;
                }
                entry.settings = self.boosters();
            }
        }
        if !self.start(Action::Apply, cx) { return }
        spawn_api(cx, &self.api, move |api| {
            api.save_game_mods(&settings)?;
            api.apply_game_mods()
        }, |page, result, cx| page.finish(result, "gameMods.applied", cx));
    }

    /// Drops the changes made on the page.
    fn cancel(&mut self, cx: &mut Context<Self>) {
        let status = self.status.clone();
        self.set_status(status);
        self.error.clear();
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

    /// Off, on in local mode or, when the catalog allows it, on everywhere.
    fn mode_choice(&self, id: &'static str, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        const MODES: [Mode; 3] = [Mode::Off, Mode::Local, Mode::Online];
        let everywhere = self.status.catalog.iter().any(|d| d.id == id && d.official);
        let labels = [(t("gameMods.off"), None), (t("gameMods.local"), None), (t("gameMods.online"), Some(t("gameMods.onlineHint")))];
        let selected = MODES.iter().position(|mode| *mode == self.mode(id)).unwrap_or(0);
        segments(id, &labels[..if everywhere { 3 } else { 2 }], selected, self.running.is_none() && self.loaded, look, p, cx, move |this: &mut Self, i, cx| {
            this.modes.insert(id.into(), MODES[i]);
            this.notice = None;
            cx.notify();
        })
    }

    /// A modification: what it does and where it is on.
    fn mod_card(&self, id: &'static str, sign: AnyElement, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let report = self.status.modifications.iter().find(|m| m.id == id && m.status != "applied");
        let failed = report.filter(|_| self.status.applied && Mode::of(&self.entry(id)) != Mode::Off);
        let waiting = self.changed(id) || (self.status.pending && self.mode(id) != Mode::Off && failed.is_none());
        let on = self.mode(id) != Mode::Off;
        panel(p).relative().px(px(16.)).py(px(14.)).gap(px(12.)).children(self.spotlight.glow(id, 11.))
            .child(div().flex().flex_wrap().items_center().gap(px(12.))
                .child(div().size(px(46.)).flex().flex_none().items_center().justify_center().rounded_full().bg(look.panel).shadow(Scale(0.6).raised(look, 7.)).child(div().when(!on, |d| d.opacity(0.5)).child(sign)))
                .child(div().flex_1().min_w(px(180.))
                    .child(div().flex().flex_wrap().items_center().gap(px(8.))
                        .child(div().relative().text_size(px(14.5)).font_weight(FontWeight::SEMIBOLD).child(self.title(id)).children(self.spotlight.wave(id)))
                        .when_some(failed, |d, r| d.child(kit::badge(t(if r.status == "incompatible" { "gameMods.state.incompatible" } else { "gameMods.state.failed" }), p.danger_soft, p.danger)))
                        .when(waiting, |d| d.child(tag(t("gameMods.state.waiting"), false, p))))
                    .child(div().mt(px(2.)).text_size(px(12.)).line_height(px(16.)).text_color(p.muted).child(t(&format!("gameMods.{id}.description")))))
                .child(self.mode_choice(id, look, p, cx)))
            .children(report.filter(|r| !r.message.is_empty()).map(|r| div().text_size(px(12.)).text_color(p.danger).child(r.message.clone())))
    }

    fn boosters_card(&self, sign: AnyElement, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let busy = self.running.is_some();
        let name = |key: &str| div().flex_none().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).child(t(key));
        let hidden = hidden_counts(&self.counts);
        let chips = self.counts.iter().map(|count| {
            let count = *count;
            div().id(("count", count as usize)).h(px(28.)).pl(px(11.)).pr(px(8.)).flex().flex_none().items_center().gap(px(6.)).rounded_full().bg(p.surface_raised).font_family(look.font).text_size(px(14.)).font_weight(FontWeight::BOLD)
                .child(format!("x{count}")).child(icon("x", 11., p.muted))
                .when(!busy, |d| d.cursor_pointer().hover({ let c = p.surface_hover; move |s| s.bg(c) }).on_click(cx.listener(move |this, _, _, cx| {
                    this.counts.retain(|c| *c != count);
                    (this.notice, this.count_error) = (None, None);
                    cx.notify();
                })))
        }).collect::<Vec<_>>();
        let add = div().flex().flex_none().items_center().gap(px(6.))
            .child(div().w(px(92.)).child(Input::new(&self.count_field).h(px(30.)).rounded_full().text_size(px(12.5))))
            .child(round_button("add-count", "plus", t("gameMods.boosters.add"), 28., !busy, look).when(!busy, |d| d.on_click(cx.listener(|this, _, window, cx| this.add_count(window, cx)))));
        self.mod_card("boosters", sign, look, p, cx).when(self.mode("boosters") != Mode::Off, |d| d
            .child(div().flex().flex_wrap().items_center().gap_x(px(28.)).gap_y(px(10.))
                .child(div().flex().flex_none().items_center().gap(px(12.)).child(name("gameMods.boosters.cards")).child(self.cards_field.clone()))
                .child(div().flex().flex_wrap().items_center().gap(px(7.)).child(name("gameMods.boosters.counts").mr(px(4.))).children(chips).child(add)))
            .children(self.count_error.clone().map(|error| div().text_size(px(12.)).text_color(p.danger).child(error)))
            .when(!hidden.is_empty(), |d| d.child(div().text_size(px(12.)).text_color(p.warning).child(tf("gameMods.boosters.hidden", &[("counts", &join(&hidden))])))))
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
                spawn_api(cx, &page.api, move |api| api.import_game_model(&path), move |page: &mut Self, result, _| {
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
        cx.notify();
        spawn_api(cx, &self.api, { let name = name.clone(); move |api| api.delete_game_model(&name) }, move |page: &mut Self, result, _| {
            page.models_busy = false;
            match result {
                Ok(status) => {
                    if page.ai_model.as_ref().is_some_and(|(n, _)| *n == name) { page.ai_model = None }
                    page.status.models = status.models;
                }
                Err(error) => page.error = error.to_string(),
            }
        });
    }

    fn model_row(&self, index: usize, model: &GameModel, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Stateful<Div> {
        let busy = self.running.is_some() || self.models_busy;
        let pick = (model.name.clone(), model.sha256.clone());
        let chosen = self.ai_model.as_ref() == Some(&pick);
        let name = model.name.clone();
        let size = tf("gameMods.customBattleAI.size", &[("mb", &format!("{:.1}", model.size as f64 / 1_048_576.0)), ("id", &&model.sha256[..12.min(model.sha256.len())])]);
        div().id(("game-model", index)).flex().items_center().gap(px(11.)).px(px(12.)).py(px(7.)).rounded(px(11.)).border_1()
            .border_color(if chosen { p.brand } else { p.line })
            .when(!busy, |d| d.cursor_pointer().on_click(cx.listener(move |this, _, _, cx| {
                this.ai_model = Some(pick.clone());
                this.notice = None;
                cx.notify();
            })))
            .child(div().size(px(20.)).flex().flex_none().items_center().justify_center().rounded_full()
                .map(|d| if chosen { d.bg(cyan()).child(icon("check", 13., white())) } else { d.border_1().border_color(p.control_border) }))
            .child(div().flex_1().min_w_0()
                .child(div().truncate().text_size(px(13.)).font_weight(FontWeight::SEMIBOLD).child(model.name.clone()))
                .child(div().truncate().text_size(px(11.5)).text_color(p.muted).child(size)))
            .child(round_button(SharedString::from(format!("game-model-delete-{index}")), "trash", t("gameMods.customBattleAI.delete"), 28., !busy, look)
                .when(!busy, |d| d.on_click(cx.listener(move |this, _, _, cx| { cx.stop_propagation(); this.delete_model(name.clone(), cx) }))))
    }

    /// The custom battle AI: the models imported and the one the game gets.
    fn custom_ai_card(&self, sign: AnyElement, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        let busy = self.running.is_some() || self.models_busy;
        let models = &self.status.models;
        let missing = self.ai_model.as_ref().is_some_and(|(n, s)| !models.iter().any(|m| m.name == *n && m.sha256 == *s));
        let rows: Vec<_> = models.iter().enumerate().map(|(i, m)| self.model_row(i, m, look, p, cx)).collect();
        self.mod_card(CUSTOM_AI, sign, look, p, cx).when(self.mode(CUSTOM_AI) != Mode::Off, |d| d
            .child(div().flex().flex_col().gap(px(8.)).children(rows)
                .when(models.is_empty(), |d| d.child(div().text_size(px(12.5)).text_color(p.muted).child(t("gameMods.customBattleAI.none"))))
                .when(missing, |d| d.child(div().text_size(px(12.)).text_color(p.warning).child(t("gameMods.customBattleAI.missing")))))
            .child(div().flex().items_center().gap(px(12.))
                .child(kit::button("game-model-import", Kind::Secondary, t("gameMods.customBattleAI.import"), Some("upload"), busy, p)
                    .when(!busy, |b| b.on_click(cx.listener(|this, _, _, cx| this.import_model(cx)))))
                .when(self.models_busy, |d| d.child(kit::spinner(16., p.muted)))
                .child(div().flex_1().min_w_0().text_size(px(12.)).text_color(p.muted).child(t("gameMods.customBattleAI.hint")))))
    }

    /// The game speed: the number the game's pace is multiplied by.
    fn speed_card(&self, sign: AnyElement, look: &Look, p: &Palette, cx: &mut Context<Self>) -> Div {
        self.mod_card(SPEED, sign, look, p, cx).when(self.mode(SPEED) != Mode::Off, |d| d
            .child(div().flex().flex_wrap().items_center().gap(px(12.))
                .child(div().flex_none().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).child(t("gameMods.gameSpeed.speed")))
                .child(self.speed_field.clone())
                .child(div().flex_1().min_w(px(180.)).text_size(px(12.)).text_color(p.muted).child(t(if self.speed_live() { "gameMods.gameSpeed.live" } else { "gameMods.gameSpeed.hint" })))))
    }

    /// What there is to install, what is being installed, or how it went.
    fn render_changes(&self, p: &Palette, cx: &mut Context<Self>) -> Option<Div> {
        let bar = || panel(p).flex_row().flex_wrap().items_center().gap(px(12.)).px(px(16.)).py(px(14.));
        if let Some(action) = self.running {
            let text = self.step.clone().unwrap_or_else(|| t(if action == Action::Apply { "gameMods.applying" } else { "gameMods.restoring" }));
            return Some(bar().border_color(p.brand).text_size(px(13.5)).font_weight(FontWeight::SEMIBOLD).child(kit::spinner(18., p.brand)).child(text));
        }
        let changes = self.changes();
        if changes == 0 && !self.status.pending {
            return self.notice.clone().map(|notice| bar().text_size(px(13.)).child(div().size(px(20.)).flex().flex_none().items_center().justify_center().rounded_full().bg(cyan()).child(icon("check", 13., white()))).child(div().flex_1().min_w_0().child(notice)));
        }
        let device = self.device_name(&self.status.serial);
        let title = match changes {
            0 => tf("gameMods.bar.pending", &[("device", &device)]),
            1 => tf("gameMods.bar.one", &[("device", &device)]),
            n => tf("gameMods.bar.many", &[("count", &n), ("device", &device)]),
        };
        Some(bar().border_color(p.brand)
            .child(div().flex_1().min_w(px(220.))
                .child(div().text_size(px(14.)).font_weight(FontWeight::SEMIBOLD).child(title))
                .child(div().text_size(px(12.)).text_color(p.muted).child(t("gameMods.bar.note"))))
            .when(changes > 0, |d| d.child(kit::button("game-mods-cancel", Kind::Quiet, t("gameMods.cancel"), None, false, p).on_click(cx.listener(|this, _, _, cx| this.cancel(cx)))))
            .child(kit::button("game-mods-apply", Kind::Primary, t("gameMods.apply"), Some("download"), !self.loaded, p).on_click(cx.listener(|this, _, _, cx| this.apply(cx)))))
    }
}

/// The model chosen in saved custom battle AI settings.
fn saved_model(entry: &GameModEntry) -> Option<(String, String)> {
    let text = |key: &str| entry.settings.get(key).and_then(Value::as_str).unwrap_or_default().to_owned();
    Some((text("model"), text("sha256"))).filter(|(name, _)| !name.is_empty())
}

/// The speed in saved game speed settings.
fn saved_speed(entry: &GameModEntry) -> Option<i64> { entry.settings.get("speed").and_then(Value::as_i64) }

impl Render for GameModsPage {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let p = pal(cx);
        let look = Look::new(&p, game_icons::font(cx));
        if self.loaded { self.spotlight.advance(window) }
        let cards = self.cards;
        self.cards_field.update(cx, |field, cx| field.show(cards, CARD_STEPS, cx));
        let speed = self.speed;
        self.speed_field.update(cx, |field, cx| field.show(speed, SPEED_STEPS, cx));
        let modified = self.status.applied || self.status.device.is_some();
        let page = div().size_full().flex().flex_col().bg(p.paper).text_color(p.ink).child(plain_header(t("gameMods.title"), TITLE, div(), &look, &p));

        let width = (kit::width(cx) - kit::sidebar_width(cx) - 56.).clamp(600., 900.);

        let sprite = |name: &str, stand_in: &str| emblem(name, stand_in, 34., &self.api.base, &look).into_any_element();
        let mods: Vec<Div> = self.status.catalog.iter().filter_map(|d| match d.id.as_str() {
            "boosters" => Some(self.boosters_card(icon("pack-studio", 24., look.soft).into_any_element(), &look, &p, cx)),
            "darkMode" => Some(self.mod_card("darkMode", icon("moon", 22., look.soft).into_any_element(), &look, &p, cx)),
            "autoBattle" => Some(self.mod_card("autoBattle", sprite("home_icn_battle_single", "swords"), &look, &p, cx)),
            CUSTOM_AI => Some(self.custom_ai_card(icon("brain", 22., look.soft).into_any_element(), &look, &p, cx)),
            SPEED => Some(self.speed_card(icon("gauge", 22., look.soft).into_any_element(), &look, &p, cx)),
            _ => None,
        }).collect();
        let restore = (modified && self.running.is_none()).then(|| div().id("game-mods-restore").self_end().text_size(px(12.)).text_color(p.muted).underline().cursor_pointer()
            .hover({ let c = p.danger; move |s| s.text_color(c) }).child(t("gameMods.restore")).on_click(cx.listener(|this, _, _, cx| this.restore(cx))));
        let list = div().w(px(width)).mx_auto().py(px(PAGE_MARGIN)).flex().flex_col().gap(px(12.))
            .when(!self.error.is_empty(), |d| d.child(error_box(&self.error)))
            .when(self.loaded && self.status.serial.is_empty(), |d| d.child(panel(&p).text_size(px(13.)).text_color(p.muted).child(t("gameMods.device.none"))))
            .when(!self.loaded && self.error.is_empty(), |d| d.child(div().py(px(40.)).flex().justify_center().child(kit::spinner(18., p.muted))))
            .children(mods).children(self.render_changes(&p, cx)).children(restore);
        page.child(div().id("game-mods").flex_1().min_h_0().overflow_y_scroll().track_scroll(&self.spotlight.scroll).child(list))
    }
}

#[cfg(test)]
mod tests {
    use super::{count_problem, hidden_counts};

    #[test]
    fn only_counts_the_game_tells_apart_are_added() {
        assert_eq!(count_problem(50, &[15]), None);
        // Up to 10 is the game's own, 10x and a number that starts another would
        // play the wrong animation.
        for value in [0, 10, 100, 15, 1, 155, 10_000] { assert!(count_problem(value, &[15]).is_some(), "{value}") }
        assert!(count_problem(15, &[150]).is_some());
    }

    #[test]
    fn a_count_hides_the_official_one_it_starts_with() {
        assert_eq!(hidden_counts(&[15, 50, 250]), [2, 5]);
    }
}
