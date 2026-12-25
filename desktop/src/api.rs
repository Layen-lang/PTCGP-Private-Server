//! Blocking client for the panel's HTTP API (same endpoints and CSRF rules as
//! the web panel it replaced). Calls run on GPUI's background executor.

use anyhow::{anyhow, Result};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::sync::{Arc, Mutex};
use std::time::Duration;


/// Go encodes empty slices as `null`; read them as empty collections.
fn null_default<'de, D: serde::Deserializer<'de>, T: Default + Deserialize<'de>>(d: D) -> Result<T, D::Error> {
    Ok(Option::<T>::deserialize(d)?.unwrap_or_default())
}

/// Pack outputs may contain `null` entries (`[[…], null]`).
fn pack_slots<'de, D: serde::Deserializer<'de>>(d: D) -> Result<Option<Vec<Vec<RuleSlot>>>, D::Error> {
    let raw = Option::<Vec<Option<Vec<RuleSlot>>>>::deserialize(d)?;
    Ok(raw.map(|packs| packs.into_iter().map(Option::unwrap_or_default).collect()))
}

/// A player's Wonder Pick list (`GET /api/players/{id}/wonder-picks`).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct WonderList {
    pub settings: WonderSettings,
    /// The settings that follow the game.
    pub game: WonderSettings,
    pub power: i64,
    pub power_limit: i64,
    /// When the next point of stamina comes back; empty when it is full.
    pub next_power_at: String,
    /// The item that restores an expired pick.
    pub restore_image: String,
    #[serde(deserialize_with = "null_default")]
    pub picks: Vec<WonderPick>,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct WonderSettings {
    pub simulated_players: bool,
    pub rare_per_mil: i64,
    pub bonus_per_mil: i64,
    pub free_picks: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct WonderPick {
    pub id: String,
    /// `player`, `rare` or `bonus`.
    pub kind: String,
    /// `account`, `simulated` or `custom`.
    pub source: String,
    pub owner: String,
    pub owner_icon: String,
    /// Identifies that icon, to compose a pick with it.
    pub owner_icon_id: String,
    pub friend: bool,
    pub pack: String,
    /// Logo of the pack's expansion.
    pub logo: String,
    pub cost: i64,
    /// Element that will be won, or that was won; -1 for none.
    pub forced: i64,
    pub picked: i64,
    pub expired: bool,
    pub created_at: String,
    pub ends_at: String,
    #[serde(deserialize_with = "null_default")]
    pub elements: Vec<WonderElement>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct WonderElement {
    pub name: String,
    pub amount: i64,
    pub item: bool,
    /// Copies the account already has.
    pub owned: i64,
    /// A promotional card.
    pub event: bool,
    pub image_url: String,
}

/// Local PvP state (`GET /api/control/pvp`).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpView {
    pub available: bool,
    pub settings: PvpSettings,
    #[serde(deserialize_with = "null_default")]
    pub engines: Vec<PvpEngine>,
    #[serde(deserialize_with = "null_default")]
    pub queue: Vec<PvpQueueEntry>,
    #[serde(deserialize_with = "null_default")]
    pub battles: Vec<PvpBattle>,
    #[serde(deserialize_with = "null_default")]
    pub history: Vec<PvpHistoryEntry>,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpSettings {
    pub bots_enabled: bool,
    pub bot_delay_seconds: i64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpEngine {
    pub serial: String,
    pub connected: bool,
    pub version: String,
    pub battles: i64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpQueueEntry {
    pub deck: String,
    pub player_id: String,
    pub nickname: String,
    pub mode: String,
    pub device: String,
    pub since: String,
    pub matched: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpBattle {
    pub battle_id: String,
    pub mode: String,
    #[serde(deserialize_with = "null_default")]
    pub players: Vec<String>,
    /// Accounts of these players; a bot has none.
    #[serde(deserialize_with = "null_default")]
    pub player_ids: Vec<String>,
    pub bot: bool,
    pub engine: String,
    pub running: bool,
    pub since: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpHistoryEntry {
    pub started_at: String,
    #[serde(deserialize_with = "null_default")]
    pub decks: Vec<String>,
    pub battle_id: String,
    pub mode: String,
    #[serde(deserialize_with = "null_default")]
    pub players: Vec<String>,
    pub winner: String,
    pub bot: bool,
    pub reason: String,
    pub finished_at: String,
}

/// A profile's PvP progress (`/api/players/{id}/pvp`).
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PlayerPvp {
    pub season: Option<PvpSeason>,
    #[serde(deserialize_with = "null_default")]
    pub events: Vec<PvpEventProgress>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpSeason {
    pub id: String,
    pub open: bool,
    pub points: i64,
    pub wins: i64,
    pub losses: i64,
    pub streak: i64,
    pub main_rank: i64,
    pub sub_rank: i64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PvpEventProgress {
    pub id: String,
    pub name: String,
    pub wins: i64,
    pub battles: i64,
    pub max_wins: i64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct PreparationState {
    pub phase: String,
    pub message: String,
    pub ready: bool,
    pub busy: bool,
    pub completed: i64,
    pub total: i64,
    pub serial: Option<String>,
    pub error: Option<String>,
    /// The previous data stays in use while an update is prepared.
    pub usable: bool,
}

/// A game revision: the installed build and the data it downloaded.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameRevision {
    pub app_version: String,
    pub version_code: i64,
    pub asset: String,
    pub master: String,
}

/// The game on the device compared with the prepared data.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameUpdate {
    pub available: bool,
    /// "content" (new data for the same build), "game" (a new build) or
    /// "first" (nothing prepared yet).
    pub kind: String,
    pub prepared: GameRevision,
    pub detected: GameRevision,
    pub error: Option<String>,
}

impl GameUpdate {
    /// Identifies the detected revision, to remember a postponed update.
    pub fn key(&self) -> String {
        format!("{}:{}:{}:{}", self.detected.app_version, self.detected.version_code, self.detected.asset, self.detected.master)
    }
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct AndroidDevice {
    pub serial: String,
    pub name: String,
    pub state: String,
    pub aliases: Option<Vec<String>>,
    /// "emulator", "usb" or "wifi".
    pub kind: String,
    pub emulator: String,
    pub instance: String,
    pub model: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "PascalCase")]
pub struct PlayerSummary {
    #[serde(rename = "ID")]
    pub id: String,
    pub display_name: String,
    #[serde(rename = "ProfileImageURL")]
    pub profile_image_url: String,
    pub level: i64,
    pub experience: i64,
    pub state_version: i64,
    pub active: bool,
    pub authorized: bool,
    pub in_use_on: Option<String>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Currency {
    #[serde(rename = "ID")]
    pub id: String,
    #[serde(rename = "Name")]
    pub name: String,
    #[serde(rename = "ImageURL")]
    pub image_url: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct Bootstrap {
    pub emulator: Option<String>,
    pub csrf_token: String,
    pub catalog_version: String,
    #[serde(deserialize_with = "null_default")]
    pub players: Vec<PlayerSummary>,
    pub currencies: Option<Vec<Currency>>,
    /// Highest level in the imported game data, and the experience it needs.
    pub max_level: i64,
    pub max_level_experience: i64,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct ServerStatus {
    pub running: bool,
    pub pid: Option<i64>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct AndroidStatus {
    pub serial: Option<String>,
    pub recovery_error: Option<String>,
    pub connected: bool,
    pub root: bool,
    pub routing: String,
    pub ca: String,
    pub native: String,
    pub game: String,
    pub running: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct ControlStatus {
    pub preparation: Option<PreparationState>,
    pub game_update: Option<GameUpdate>,
    pub csrf_token: String,
    pub busy: bool,
    pub operation: Option<String>,
    pub mode: String,
    pub server: ServerStatus,
    pub android: AndroidStatus,
    /// Latest progress message of the running operation.
    pub step: Option<String>,
    #[serde(deserialize_with = "null_default")]
    pub managed: Vec<ManagedDevice>,
}

/// Outcome of a Wi-Fi pairing or connection: the connected ADB serial, empty
/// when pairing worked but the connection address must still be entered.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct WirelessResult {
    pub serial: String,
}

/// A device the panel remembers, connected or not.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct ManagedDevice {
    pub serial: String,
    pub selected: bool,
    pub running: bool,
    pub needs_restoration: bool,
    pub pending_restoration: bool,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct LogEvent {
    pub time: String,
    pub level: String,
    pub operation: String,
    pub message: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct ControlLogs {
    #[serde(deserialize_with = "null_default")]
    pub events: Vec<LogEvent>,
    #[serde(deserialize_with = "null_default")]
    pub diagnostics: Vec<String>,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct StockAmount {
    #[serde(rename = "ID")]
    pub id: String,
    pub quantity: i64,
    pub total_quantity: Option<i64>,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct PlayerDetails {
    #[serde(rename = "ID")]
    pub id: String,
    pub display_name: String,
    pub level: i64,
    pub experience: i64,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct ProfileSettings {
    pub language: String,
    pub country: String,
    #[serde(rename = "IconID")]
    pub icon_id: String,
    #[serde(rename = "MessageID")]
    pub message_id: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct Profile {
    pub player: PlayerDetails,
    pub settings: ProfileSettings,
    #[serde(rename = "ProfileImageURL")]
    pub profile_image_url: String,
    pub required_experience: i64,
    pub card_count: i64,
    #[serde(rename = "EmblemIDs")]
    pub emblem_ids: Option<Vec<String>>,
    pub premium_pass: bool,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct VisualCatalogItem {
    #[serde(rename = "ID")]
    pub id: String,
    pub name: String,
    pub description: String,
    pub kind: String,
    pub stock_kind: String,
    #[serde(rename = "ImageURL")]
    pub image_url: String,
    pub variant: i64,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct CatalogResult {
    #[serde(rename = "ID")]
    pub id: String,
    pub name: String,
    pub kind: String,
    pub meta: String,
    pub rarity: i64,
    #[serde(rename = "ImageURL")]
    pub image_url: String,
    /// Game asset name (card browser), such as cPK_10_000010_00_FUSHIGIDANE_C.
    pub asset: String,
    /// Place in its expansion, such as "A1 115" (card browser).
    pub number: String,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "PascalCase")]
pub struct NamedId {
    #[serde(rename = "ID")]
    pub id: String,
    pub name: String,
    /// Full name and logo of an expansion (card browser).
    pub long_name: String,
    #[serde(rename = "LogoURL")]
    pub logo_url: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct CardPage {
    pub items: Option<Vec<CatalogResult>>,
    pub expansions: Option<Vec<NamedId>>,
    pub rarities: Option<Vec<i64>>,
    pub page: i64,
    pub page_size: i64,
    pub total: i64,
    pub total_pages: i64,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct Pack {
    #[serde(rename = "ID")]
    pub id: String,
    pub name: String,
    #[serde(rename = "ExpansionID")]
    pub expansion_id: String,
    #[serde(rename = "ImageURL")]
    pub image_url: String,
    /// Logo of its expansion.
    #[serde(rename = "LogoURL")]
    pub logo_url: String,
    /// Sold in the shop, unlike packs given by events.
    pub on_sale: bool,
    pub table_kinds: Option<Vec<String>>,
    pub rarities: Option<Vec<String>>,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "PascalCase")]
pub struct RuleSlot {
    #[serde(rename = "CardID")]
    pub card_id: String,
    pub locked: bool,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "PascalCase")]
pub struct IllegalPackRule {
    pub card_count: i64,
    pub allow_duplicates: bool,
    #[serde(rename = "ExpansionIDs")]
    pub expansion_ids: Option<Vec<String>>,
    pub rarities: Option<Vec<i64>>,
    pub card_kinds: Option<Vec<String>>,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "PascalCase")]
pub struct PackRule {
    pub mode: String,
    #[serde(rename = "TargetPackID")]
    pub target_pack_id: String,
    pub table_kind: String,
    pub rarity: String,
    pub return_pack_count: i64,
    pub free_openings: bool,
    pub fixed_seed: Option<i64>,
    #[serde(deserialize_with = "pack_slots")]
    pub packs: Option<Vec<Vec<RuleSlot>>>,
    pub illegal: IllegalPackRule,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub updated_at: Option<String>,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct RarityLabel {
    pub value: i64,
    pub label: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct PackFilters {
    pub expansions: Option<Vec<NamedId>>,
    pub rarities: Option<Vec<RarityLabel>>,
    pub card_kinds: Option<Vec<String>>,
}

/// A pack drawn as an unsaved rule would, and how many cards a nonstandard
/// rule can give.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub struct PackSample {
    #[serde(deserialize_with = "null_default")]
    pub cards: Vec<CatalogResult>,
    pub pool: i64,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default)]
pub struct PackStudio {
    pub rule: PackRule,
    #[serde(deserialize_with = "null_default")]
    pub packs: Vec<Pack>,
    pub filters: PackFilters,
    pub limits: PackLimits,
}

/// What the game can show when opening packs (extended by game
/// modifications).
#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct PackLimits {
    #[serde(deserialize_with = "null_default")]
    pub pack_counts: Vec<i64>,
    pub max_cards: i64,
}

impl Default for PackLimits {
    fn default() -> Self { PackLimits { pack_counts: (1..=10).collect(), max_cards: 11 } }
}

impl PackLimits {
    /// The largest count the game can show that does not exceed `count`.
    pub fn nearest(&self, count: i64) -> i64 { self.pack_counts.iter().copied().filter(|c| *c <= count).max().unwrap_or(1) }
}

/// One modification in the game modification settings.
#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModEntry {
    pub enabled: bool,
    pub settings: Value,
    /// Also on in official mode.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub official: bool,
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModSettings {
    #[serde(deserialize_with = "null_default")]
    pub modifications: std::collections::BTreeMap<String, GameModEntry>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModDefinition {
    pub id: String,
    pub defaults: Value,
    /// May be kept in official mode.
    pub official: bool,
}

/// The outcome of one modification in the applied build.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModReport {
    pub id: String,
    /// applied, incompatible, failed or unknown.
    pub status: String,
    pub message: String,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModInstallation {
    pub build: String,
    pub limits: PackLimits,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModStatus {
    /// The emulator the state is for.
    pub serial: String,
    pub settings: GameModSettings,
    #[serde(deserialize_with = "null_default")]
    pub catalog: Vec<GameModDefinition>,
    pub applied: bool,
    pub pending: bool,
    #[serde(deserialize_with = "null_default")]
    pub modifications: Vec<GameModReport>,
    pub device: Option<GameModInstallation>,
    /// Battle AI models imported for the custom battle AI.
    #[serde(deserialize_with = "null_default")]
    pub models: Vec<GameModel>,
}

/// A battle AI model imported on the panel.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct GameModel {
    pub name: String,
    pub size: i64,
    pub sha256: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "camelCase")]
pub struct TrafficPayload {
    pub encoding: String,
    pub size_bytes: i64,
    pub truncated: Option<bool>,
    pub data: Value,
}

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(default, rename_all = "camelCase")]
pub struct TrafficEvent {
    pub id: String,
    pub captured_at: String,
    pub protocol: String,
    pub method: String,
    pub player_id: Option<String>,
    pub status: String,
    pub duration_ms: f64,
    pub error: Option<String>,
    pub request: TrafficPayload,
    pub response: TrafficPayload,
}

#[derive(Default)]
struct Tokens {
    admin: String,
    control: String,
}

/// Shared HTTP client. Cloning is cheap.
#[derive(Clone)]
pub struct Api {
    pub base: Arc<str>,
    agent: ureq::Agent,
    tokens: Arc<Mutex<Tokens>>,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Csrf {
    None,
    Admin,
    Control,
}

impl Api {
    pub fn new(address: &str) -> Self {
        let agent = ureq::AgentBuilder::new()
            .timeout_connect(Duration::from_millis(800))
            // Mode switches may last up to the server's 3-minute limit.
            .timeout(Duration::from_secs(200))
            .max_idle_connections_per_host(8)
            .build();
        Api { base: format!("http://{address}").into(), agent, tokens: Arc::default() }
    }

    pub fn url(&self, path: &str) -> String {
        if path.starts_with("http://") || path.starts_with("https://") { path.to_string() } else { format!("{}{}", self.base, path) }
    }

    fn call(&self, method: &str, path: &str, body: Option<Value>, csrf: Csrf) -> Result<(u16, Value)> {
        let mut request = self.agent.request(method, &self.url(path)).set("Accept", "application/json").set("X-PTCGP-Locale", crate::i18n::locale());
        {
            let tokens = self.tokens.lock().unwrap();
            // The panel uses double-submit cookies: echo each token as cookie and header.
            let mut cookies = Vec::new();
            if !tokens.admin.is_empty() { cookies.push(format!("ptcgp_csrf={}", tokens.admin)) }
            if !tokens.control.is_empty() { cookies.push(format!("ptcgp_control_csrf={}", tokens.control)) }
            if !cookies.is_empty() { request = request.set("Cookie", &cookies.join("; ")) }
            match csrf {
                Csrf::Admin => request = request.set("X-CSRF-Token", &tokens.admin),
                Csrf::Control => request = request.set("X-Control-CSRF-Token", &tokens.control),
                Csrf::None => {}
            }
        }
        let result = match body {
            Some(body) => request.send_json(body),
            None => request.call(),
        };
        let response = match result {
            Ok(response) => response,
            Err(ureq::Error::Status(_, response)) => response,
            Err(error) => return Err(anyhow!(crate::i18n::tf("common.httpError", &[("status", &error.kind())]))),
        };
        let status = response.status();
        // `into_string` caps bodies at 10 MB, and a full traffic history exceeds it.
        let mut body = Vec::new();
        std::io::Read::read_to_end(&mut response.into_reader(), &mut body)?;
        let value: Value = serde_json::from_slice(&body).unwrap_or(Value::Null);
        Ok((status, value))
    }

    fn json<T: DeserializeOwned>(&self, method: &str, path: &str, body: Option<Value>, csrf: Csrf) -> Result<T> {
        let (status, value) = self.call(method, path, body, csrf)?;
        if !(200..300).contains(&status) {
            let message = value.get("error").and_then(Value::as_str).map(str::to_string)
                .unwrap_or_else(|| crate::i18n::tf("common.httpError", &[("status", &status)]));
            return Err(anyhow!(message));
        }
        Ok(serde_json::from_value(value)?)
    }

    fn admin<T: DeserializeOwned>(&self, method: &str, path: &str, body: Option<Value>) -> Result<T> {
        self.json(method, path, body, if method == "GET" { Csrf::None } else { Csrf::Admin })
    }

    /// Whether the panel backend answers. A program that merely listens on
    /// the same port is not the panel.
    pub fn health(&self) -> bool { crate::backend::is_panel(self.base.trim_start_matches("http://")) }

    pub fn bootstrap(&self) -> Result<Bootstrap> {
        let value: Bootstrap = self.json("GET", "/api/bootstrap", None, Csrf::None)?;
        self.tokens.lock().unwrap().admin = value.csrf_token.clone();
        Ok(value)
    }

    pub fn control_status(&self) -> Result<ControlStatus> {
        let value: ControlStatus = self.json("GET", "/api/control/status", None, Csrf::None)?;
        self.tokens.lock().unwrap().control = value.csrf_token.clone();
        Ok(value)
    }

    pub fn control_action(&self, action: &str) -> Result<ControlStatus> {
        let (status, value) = self.call("POST", &format!("/api/control/actions/{action}"), None, Csrf::Control)?;
        if status == 409 { return self.control_status() }
        if !(200..300).contains(&status) {
            return Err(anyhow!(value.get("error").and_then(Value::as_str).map(str::to_string).unwrap_or_else(|| crate::i18n::tf("common.httpError", &[("status", &status)]))));
        }
        let value: ControlStatus = serde_json::from_value(value)?;
        self.tokens.lock().unwrap().control = value.csrf_token.clone();
        Ok(value)
    }

    pub fn control_logs(&self) -> Result<ControlLogs> { self.json("GET", "/api/control/logs", None, Csrf::None) }
    pub fn control_logs_export(&self) -> Result<String> {
        Ok(self.agent.get(&self.url("/api/control/logs/export")).call()?.into_string()?)
    }
    pub fn pvp(&self) -> Result<PvpView> { self.json("GET", "/api/control/pvp", None, Csrf::None) }
    pub fn save_pvp_settings(&self, settings: &PvpSettings) -> Result<PvpSettings> {
        self.json("PUT", "/api/control/pvp/settings", Some(serde_json::to_value(settings)?), Csrf::Control)
    }
    pub fn player_pvp(&self, id: &str) -> Result<PlayerPvp> { self.admin("GET", &format!("/api/players/{id}/pvp"), None) }
    pub fn update_player_pvp(&self, id: &str, input: Value) -> Result<PlayerPvp> { self.admin("PUT", &format!("/api/players/{id}/pvp"), Some(input)) }
    pub fn wonder_picks(&self, id: &str) -> Result<WonderList> { self.admin("GET", &format!("/api/players/{id}/wonder-picks"), None) }
    /// The pick these cards give, as the list would show it. Saves nothing.
    pub fn preview_wonder_pick(&self, id: &str, cards: &[String], (owner, icon): (&str, &str)) -> Result<WonderPick> {
        self.admin("POST", &format!("/api/players/{id}/wonder-picks/preview"), Some(serde_json::json!({ "cards": cards, "forced": -1, "owner": owner, "ownerIconId": icon })))
    }
    pub fn compose_wonder_pick(&self, id: &str, cards: &[String], forced: i64, (owner, icon): (&str, &str)) -> Result<WonderList> {
        self.admin("POST", &format!("/api/players/{id}/wonder-picks"), Some(serde_json::json!({ "cards": cards, "forced": forced, "minutes": 240, "owner": owner, "ownerIconId": icon })))
    }
    /// `renew` replaces the unused simulated picks, `refill` restores stamina.
    pub fn wonder_action(&self, id: &str, action: &str) -> Result<WonderList> { self.admin("POST", &format!("/api/players/{id}/wonder-picks/{action}"), None) }
    pub fn force_wonder_pick(&self, id: &str, pick: &str, forced: i64) -> Result<WonderList> {
        self.admin("PUT", &format!("/api/players/{id}/wonder-picks/{pick}"), Some(serde_json::json!({ "forced": forced })))
    }
    pub fn remove_wonder_pick(&self, id: &str, pick: &str) -> Result<WonderList> { self.admin("DELETE", &format!("/api/players/{id}/wonder-picks/{pick}"), None) }
    /// Examples of the nicknames simulated players get.
    pub fn wonder_nicknames(&self) -> Result<Vec<String>> { self.admin("GET", "/api/wonder-picks/nicknames", None) }
    pub fn save_wonder_settings(&self, settings: &WonderSettings) -> Result<WonderSettings> { self.admin("PUT", "/api/wonder-picks/settings", Some(serde_json::to_value(settings)?)) }
    pub fn game_mods(&self) -> Result<GameModStatus> { self.json("GET", "/api/control/game-mods", None, Csrf::None) }
    pub fn save_game_mods(&self, settings: &GameModSettings) -> Result<GameModStatus> {
        self.json("PUT", "/api/control/game-mods", Some(serde_json::to_value(settings)?), Csrf::Control)
    }
    /// Builds (the first time for a game version, up to the server's
    /// 15-minute limit) and installs the modifications on the device.
    pub fn apply_game_mods(&self) -> Result<GameModStatus> { self.slow().json("POST", "/api/control/game-mods/apply", Some(serde_json::json!({})), Csrf::Control) }
    pub fn restore_game_mods(&self) -> Result<GameModStatus> { self.slow().json("POST", "/api/control/game-mods/restore", Some(serde_json::json!({})), Csrf::Control) }
    /// Changes the speed of the game where the modification is installed; a
    /// running game takes it at once.
    pub fn set_game_speed(&self, speed: i64) -> Result<GameModStatus> {
        self.json("POST", "/api/control/game-mods/speed", Some(serde_json::json!({ "speed": speed })), Csrf::Control)
    }
    /// Copies a battle AI model file of this PC into the server's models.
    pub fn import_game_model(&self, path: &str) -> Result<GameModStatus> {
        self.slow().json("POST", "/api/control/game-mods/models", Some(serde_json::json!({ "path": path })), Csrf::Control)
    }
    pub fn delete_game_model(&self, name: &str) -> Result<GameModStatus> {
        let name: String = name.bytes().map(|b| if b.is_ascii_alphanumeric() || b"._-".contains(&b) { (b as char).to_string() } else { format!("%{b:02X}") }).collect();
        self.json("DELETE", &format!("/api/control/game-mods/models/{name}"), None, Csrf::Control)
    }

    /// The same client for requests that outlast the usual timeout.
    fn slow(&self) -> Api {
        let agent = ureq::AgentBuilder::new().timeout_connect(Duration::from_millis(800)).timeout(Duration::from_secs(16 * 60)).build();
        Api { base: self.base.clone(), agent, tokens: self.tokens.clone() }
    }
    pub fn devices(&self) -> Result<Vec<AndroidDevice>> { self.json("GET", "/api/control/devices", None, Csrf::None) }
    pub fn prepare(&self, serial: &str) -> Result<Value> { self.json("POST", "/api/control/prepare", Some(serde_json::json!({ "serial": serial })), Csrf::Control) }
    pub fn select_device(&self, serial: &str) -> Result<ControlStatus> { self.json("POST", "/api/control/device", Some(serde_json::json!({ "serial": serial })), Csrf::Control) }
    pub fn forget_device(&self, serial: &str) -> Result<Value> { self.json("POST", "/api/control/forget", Some(serde_json::json!({ "serial": serial })), Csrf::Control) }
    /// Wi-Fi phone: pairs, then connects when the phone announces its port.
    pub fn pair_wireless(&self, address: &str, code: &str) -> Result<WirelessResult> { self.json("POST", "/api/control/wireless/pair", Some(serde_json::json!({ "address": address, "code": code })), Csrf::Control) }
    pub fn connect_wireless(&self, address: &str) -> Result<WirelessResult> { self.json("POST", "/api/control/wireless/connect", Some(serde_json::json!({ "address": address })), Csrf::Control) }
    /// Restores the official game and stops the backend so the program can be replaced.
    pub fn prepare_update(&self) -> Result<Value> { self.json("POST", "/api/control/update", None, Csrf::Control) }

    pub fn profile(&self, id: &str) -> Result<Profile> { self.admin("GET", &format!("/api/players/{id}/summary"), None) }
    pub fn set_premium_pass(&self, id: &str, active: bool) -> Result<Profile> {
        self.admin("PUT", &format!("/api/players/{id}/premium-pass"), Some(serde_json::json!({ "Active": active })))
    }
    pub fn inventory(&self, id: &str, section: &str, language: Option<i64>) -> Result<Vec<StockAmount>> {
        let path = match language {
            Some(language) => format!("/api/players/{id}/inventory/{section}?language={language}"),
            None => format!("/api/players/{id}/inventory/{section}"),
        };
        Ok(self.admin::<Option<Vec<StockAmount>>>("GET", &path, None)?.unwrap_or_default())
    }
    pub fn create_player(&self, input: Value) -> Result<Value> { self.admin("POST", "/api/players", Some(input)) }
    pub fn duplicate_player(&self, id: &str) -> Result<Value> { self.admin("POST", &format!("/api/players/{id}/duplicate"), None) }
    pub fn delete_player(&self, id: &str) -> Result<Value> { self.admin("DELETE", &format!("/api/players/{id}"), None) }
    pub fn reorder_players(&self, ids: &[String]) -> Result<Value> { self.admin("PUT", "/api/players/order", Some(serde_json::json!({ "PlayerIDs": ids }))) }
    pub fn update_profile(&self, id: &str, input: Value) -> Result<Profile> { self.admin("PATCH", &format!("/api/players/{id}"), Some(input)) }
    pub fn update_stock(&self, player: &str, kind: &str, id: &str, quantity: i64, language: Option<i64>) -> Result<StockAmount> {
        let mut body = serde_json::json!({ "Quantity": quantity });
        if kind == "cards" { body["Language"] = serde_json::json!(language.unwrap_or(4)) }
        self.admin("PUT", &format!("/api/players/{player}/{kind}/{}", encode(id)), Some(body))
    }
    pub fn open_player(&self, id: &str) -> Result<Value> { self.admin("POST", &format!("/api/players/{id}/open"), None) }
    pub fn cards(&self, query: &str, pack: &str) -> Result<Vec<CatalogResult>> {
        self.admin("GET", &format!("/api/catalog/cards?q={}&pack={}&limit=36", encode(query), encode(pack)), None)
    }
    pub fn card_page(&self, query: &str, expansion: &str, rarity: i64, page: i64) -> Result<CardPage> {
        let rarity = if rarity > 0 { rarity.to_string() } else { String::new() };
        self.admin("GET", &format!("/api/catalog/card-browser?q={}&expansion={}&rarity={rarity}&page={page}", encode(query), encode(expansion)), None)
    }
    /// The same page in the order of the cards' numbers.
    pub fn numbered_card_page(&self, query: &str, expansion: &str, rarity: i64, page: i64) -> Result<CardPage> {
        let rarity = if rarity > 0 { rarity.to_string() } else { String::new() };
        self.admin("GET", &format!("/api/catalog/card-browser?sort=number&q={}&expansion={}&rarity={rarity}&page={page}", encode(query), encode(expansion)), None)
    }
    pub fn catalog(&self, path: &str) -> Result<Vec<VisualCatalogItem>> { self.admin("GET", path, None) }
    pub fn pack_studio(&self) -> Result<PackStudio> { self.admin("GET", "/api/packs", None) }
    pub fn sample_pack(&self, rule: &PackRule, pack: &str) -> Result<PackSample> { self.admin("POST", "/api/packs/sample", Some(serde_json::json!({ "Rule": rule, "PackID": pack }))) }
    pub fn save_pack_rule(&self, rule: &PackRule) -> Result<PackRule> { self.admin("PUT", "/api/packs/rule", Some(serde_json::to_value(rule)?)) }
    /// Follows `/api/traffic/stream` (server-sent events, as the web panel
    /// does) and calls `on_event` for each exchange until `stop` is set or the
    /// stream ends. Heartbeats arrive every 15 seconds.
    pub fn traffic_stream(&self, after: &str, stop: &std::sync::atomic::AtomicBool, mut on_event: impl FnMut(TrafficEvent)) -> Result<()> {
        use std::io::BufRead;
        use std::sync::atomic::Ordering;
        let agent = ureq::AgentBuilder::new().timeout_connect(Duration::from_secs(2)).timeout_read(Duration::from_secs(40)).build();
        let suffix = if after.is_empty() { String::new() } else { format!("?after={}", encode(after)) };
        let response = agent.get(&self.url(&format!("/api/traffic/stream{suffix}")))
            .set("Accept", "text/event-stream").set("X-PTCGP-Locale", crate::i18n::locale()).call()?;
        let reader = std::io::BufReader::new(response.into_reader());
        let (mut event, mut data) = (String::new(), String::new());
        for line in reader.lines() {
            if stop.load(Ordering::Relaxed) { return Ok(()) }
            let line = line?;
            if line.is_empty() {
                if event == "traffic" && !data.is_empty() {
                    if let Ok(value) = serde_json::from_str::<TrafficEvent>(&data) { on_event(value) }
                }
                event.clear();
                data.clear();
            } else if let Some(value) = line.strip_prefix("event:") {
                event = value.trim().to_string();
            } else if let Some(value) = line.strip_prefix("data:") {
                if !data.is_empty() { data.push('\n') }
                data.push_str(value.trim_start());
            }
        }
        Ok(())
    }

    pub fn traffic(&self, limit: usize, after: &str) -> Result<Vec<TrafficEvent>> {
        let suffix = if after.is_empty() { String::new() } else { format!("&after={}", encode(after)) };
        Ok(self.admin::<Option<Vec<TrafficEvent>>>("GET", &format!("/api/traffic?limit={limit}{suffix}"), None)?.unwrap_or_default())
    }
}

pub fn encode(value: &str) -> String {
    let mut out = String::new();
    for byte in value.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => out.push(byte as char),
            _ => out.push_str(&format!("%{byte:02X}")),
        }
    }
    out
}
