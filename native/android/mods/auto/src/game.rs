//! The versus auto-battle, answering the game's Auto loop as solo battles
//! do.
//!
//! In every battle, the Auto loop (`BattleInputAutoBattlePresenter`) asks
//! `BattleActivity` for a move; `BattleActivity` sends a
//! `BattleDetermineAutoBattleActionMessage` to its child activities and
//! waits for its answer, then the loop plays the move, checks the result and
//! asks again. In solo battles `BattleAutoBattleActivity` answers it, with
//! the full game the device runs. A versus client only has the player's view
//! and no such activity: this module answers in its place (see `hooks`).
//!
//! The answer is made as `BattleAutoBattleActivity` makes it: the player's
//! view becomes a full game (see `hidden`), the game's `AutoBattleAI` (its
//! ML AI with the auto-battle settings and its rule-based fallback) decides,
//! at most four times, and the decision goes back to the loop. No move is
//! ever forced: without a decision the loop gets "no move" and asks again.
//!
//! The one thing solo battles have that versus cannot: the AI's input says
//! where each of the opponent's cards is, hand or deck (`cardStatus`), and
//! the server never tells. The module guesses it the way a player following
//! the battle would: the view is read every `WATCH_MS` and the cards seen
//! going into the hand or back into the deck are remembered (`Knowledge`);
//! the rest of the hand is drawn at random among the cards not seen.
//!
//! An effect being resolved keeps its saved values on the server; they are
//! taken from our copy of the game, where the last move is replayed, as
//! `BattleAutoBattleActivity.TryGetSequentialActions` plays it on a copy.
//!
//! Every call into the game goes through `il2cpp_runtime_invoke`, which
//! catches managed exceptions: none may unwind through this library.

use alloc::collections::BTreeMap;
use alloc::string::String;
use alloc::vec;
use alloc::vec::Vec;
use core::ptr::null_mut;

use crate::hidden::{self, HiddenToGame, Knowledge, Picker, Snapshot};
use crate::il2cpp::{self, GcHandle, Method, Ptr, OBJECT_HEADER};
use crate::pb::{self, all, bytes, encode, get, num, parse, sub, text, Field};
use crate::schema::{FieldDef, Schema};
use crate::sys;

type Result<T> = core::result::Result<T, String>;

pub fn class(name: &str) -> Result<Ptr> {
    il2cpp::class_any(name).ok_or_else(|| alloc::format!("missing class {}", name))
}

pub fn method(klass: Ptr, name: &str, params: &[&str]) -> Result<Method> {
    il2cpp::method(klass, name, params).ok_or_else(|| alloc::format!("missing method {}.{}", il2cpp::class_name(klass), name))
}

fn method_in(klass: Ptr, name: &str, count: i32) -> Result<Method> {
    il2cpp::method_in_hierarchy(klass, name, count).ok_or_else(|| alloc::format!("missing method {}.{}", il2cpp::class_name(klass), name))
}

const STUDY_LIMIT: u32 = 6;
/// Decisions tried per request, as `BattleAutoBattleActivity` does.
const MAX_ATTEMPTS: u32 = 4;
/// A decision still running after this long is given up (logged): the
/// loop then asks again.
const DECISION_TIMEOUT_MS: i64 = 60_000;
/// `UniTaskStatus`.
const TASK_PENDING: i32 = 0;
const TASK_SUCCEEDED: i32 = 1;
/// How often the player's view is read to follow the battle.
const WATCH_MS: i64 = 200;
const STUDY_DIR: &str = "/storage/emulated/0/Android/data/jp.pokemon.pokemontcgp/files";

/// The exception and the first game frame of an error, on one line.
fn short_error(e: &str) -> String {
    let head = e.split(" | ").next().unwrap_or(e);
    let head = head.split(": System.").next().unwrap_or(head);
    let frames: Vec<&str> = e
        .split(" | stack: ")
        .nth(1)
        .unwrap_or("")
        .split(" | ")
        .take(3)
        .map(|f| f.trim().trim_start_matches("at ").split(" (").next().unwrap_or(""))
        .collect();
    alloc::format!("{} at {}", head, frames.join(" < "))
}


/// A field's offset; an auto-property's name finds its backing field.
fn field(klass: Ptr, name: &str) -> Result<usize> {
    il2cpp::field_offset(klass, name)
        .or_else(|| il2cpp::field_offset(klass, &alloc::format!("<{}>k__BackingField", name)))
        .ok_or_else(|| alloc::format!("missing field {}.{}", il2cpp::class_name(klass), name))
}

fn enum_value(klass: Ptr, name: &str) -> Result<i32> {
    il2cpp::enum_value(klass, name).ok_or_else(|| alloc::format!("missing value {}.{}", il2cpp::class_name(klass), name))
}

fn read<T: Copy>(base: Ptr, offset: usize) -> T {
    unsafe { il2cpp::read(base, offset) }
}

fn unboxed_i32(boxed: Ptr) -> i32 {
    if boxed.is_null() {
        0
    } else {
        read(boxed, OBJECT_HEADER)
    }
}

fn arg<T>(value: &mut T) -> Ptr {
    value as *mut T as Ptr
}

/// What the module needs from the game, found by name. Missing pieces make
/// the modification incompatible with the installed game.
pub struct Api {
    // Presentation.
    pub activity: Ptr,
    pub activity_client_presenter: usize,
    pub presenter_client: usize,
    pub pvp_client: Ptr,
    client_app_player: usize,
    client_game_state: Method,
    action_unit: Ptr,
    action_unit_ctor: Method,
    // The Auto loop's question and its reset (see `hooks`).
    pub activity_system: Ptr,
    pub send_to_children: Method,
    pub determine_message: Ptr,
    pub reset_message: Ptr,
    message_callback: usize,
    message_list: usize,
    // The solo auto-battle AI.
    auto_ai: Ptr,
    auto_ai_ctor: Method,
    auto_determine: Method,
    auto_prepare: Method,
    auto_reset: Method,
    ml_ai: Ptr,
    ml_ai_ctor: Method,
    ml_context: Ptr,
    ml_context_ctor: Method,
    ml_context_init: Method,
    ml_context_dispose: Method,
    default_params: Method,
    params_repository: Ptr,
    auto_battle_params: Method,
    task_status: Method,
    task_awaiter: Method,
    awaiter_result: Method,
    // Serialization.
    convert_hidden: Method,
    convert_game: Method,
    convert_context: Method,
    engine_do: Method,
    to_byte_array: Method,
    merge_from: Method,
    byte: Ptr,
    game_proto: Ptr,
    game_proto_ctor: Method,
    game_origin: Method,
    game_store: Method,
    game_context: Ptr,
    game_context_ctor: Method,
    // AI model.
    model_path: Method,
    model_path_offset: usize,
    resource_service: Ptr,
    resolve_raw: Method,
    read_all_bytes: Method,
    write_all_bytes: Method,
    convert_hint: Method,
    // Replays: the battle engine and its silent frontend.
    engine_classes: [(Ptr, Method); 2],
    // Hooks.
    /// The battle services' `PresentationSpecification` getters: versus
    /// (`BattlePvPRootActivity`'s) and shared (solo, rank match PvE).
    pub spec_getters: [(Ptr, Method, usize); 2],
    pub spec_mode: usize,
    pub spec_availability: usize,
    pub versus_modes: [i32; 3],
    pub available: i32,
}

const ENGINE: &str = "Lettuce.BattleEngine.";

impl Api {
    pub fn resolve() -> Result<Api> {
        let activity = class("Lettuce.Presentation.Battle.Activity.BattleActivity")?;
        let client_presenter = class("Lettuce.Presentation.Battle.Presenter.BattleClientPresenter")?;
        let pvp_client = class("Lettuce.Infrastructure.BattlePvP.BattlePvPClient")?;
        let action_unit = class("Lettuce.Infrastructure.BattleEngineIntegration.ActionUnit")?;
        let activity_system = class("Sharin.Activities.ActivitySystem")?;
        let determine_message = class("Lettuce.Presentation.Battle.BattleDetermineAutoBattleActionMessage")?;
        let reset_message = class("Lettuce.Presentation.Battle.BattleResetAutoBattleAIMessage")?;
        let auto_ai = class("Lettuce.Infrastructure.BattleAIIntegration.Npc.AutoBattleAI")?;
        let ml_ai_class = class("Lettuce.Infrastructure.BattleAIIntegration.Npc.BattleMLAI")?;
        let ml_context = class("Lettuce.Infrastructure.BattleAIIntegration.Npc.BattleMLAI/Context")?;
        let integration = class("Lettuce.Infrastructure.BattleAIIntegration.Npc.BattleAIIntegrationUtil")?;
        let params_repository = class("Lettuce.Domain.Common.IMLAIParameterInfoRepository")?;
        let auto_determine = method(auto_ai, "DetermineActionAsync", &["", "", ""])?;
        let task = il2cpp::return_class(auto_determine);
        let task_awaiter = method(task, "GetAwaiter", &[])?;
        let awaiter = il2cpp::return_class(task_awaiter);
        let converter = class("Lettuce.BattleEngine.Serialization.Proto.ProtoConverter")?;
        let extensions = class("Google.Protobuf.MessageExtensions")?;
        let game_proto = class("Lettuce.BattleEngine.Schema.Game")?;
        let game = class("Lettuce.BattleEngine.Game")?;
        let game_context = class("Lettuce.BattleEngine.GameContext")?;
        let spec = class("Lettuce.Infrastructure.BattleEngineIntegration.BattlePresentationSpecification")?;
        let mode = class("Lettuce.Infrastructure.BattleEngineIntegration.BattleMode")?;
        let availability = class("Lettuce.Infrastructure.Impl.ActivityData.AutoBattleAvailability")?;
        let paths = class("Lettuce.Infrastructure.Impl.ResourcePath.Paths/AI")?;
        let resource_service = class("Sharin.Resources.IResourceService")?;
        let file = class("System.IO.File")?;

        let mut engine_classes = Vec::new();
        for name in ["Lettuce.BattleEngine.BattleEngine", "Lettuce.BattleEngine.EmptyFrontend"] {
            let k = class(name)?;
            engine_classes.push((k, method(k, ".ctor", &[])?));
        }
        let mut spec_getters = Vec::new();
        for name in ["Lettuce.Presentation.BattlePvP.BattlePvPRootActivity/RequiredService", "Lettuce.Infrastructure.BattleEngineIntegration.RequiredService"] {
            let service = class(name)?;
            spec_getters.push((service, method(service, "get_PresentationSpecification", &[])?, field(service, "PresentationSpecification")?));
        }
        let model_path = method(paths, "get_Battle", &[])?;
        let path_class = il2cpp::return_class(model_path);
        Ok(Api {
            activity,
            activity_client_presenter: field(activity, "_battleClientPresenter")?,
            presenter_client: field(client_presenter, "_battleClient")?,
            pvp_client,
            client_app_player: field(pvp_client, "_appPlayerId")?,
            client_game_state: method_in(pvp_client, "get_GameState", 0)?,
            action_unit,
            action_unit_ctor: method(action_unit, ".ctor", &["", "", ""])?,
            activity_system,
            send_to_children: method(activity_system, "SendMessageToChildrenRecursively", &["", "", "", ""])?,
            determine_message,
            reset_message,
            message_callback: field(determine_message, "OnDetermineAction")?,
            message_list: field(determine_message, "PrepareFieldCardList")?,
            auto_ai,
            auto_ai_ctor: method(auto_ai, ".ctor", &[""])?,
            auto_determine,
            auto_prepare: method(auto_ai, "DeterminePrepareFieldActionAsync", &["", "", "", ""])?,
            auto_reset: method(auto_ai, "Reset", &[])?,
            ml_ai: ml_ai_class,
            ml_ai_ctor: method(ml_ai_class, ".ctor", &["", ""])?,
            ml_context,
            ml_context_ctor: method(ml_context, ".ctor", &[])?,
            ml_context_init: method(ml_context, "Initialize", &["", "System.Byte[]"])?,
            ml_context_dispose: method(ml_context, "Dispose", &[])?,
            default_params: method(integration, "BuildDefaultMLAIParameterInfo", &[])?,
            params_repository,
            auto_battle_params: method(params_repository, "GetMLAIParameterInfoAutoBattle", &[])?,
            task_status: method(task, "get_Status", &[])?,
            task_awaiter,
            awaiter_result: method(awaiter, "GetResult", &[])?,
            convert_hidden: method(converter, "Convert", &["Lettuce.BattleEngine.HiddenGame", "System.Boolean"])?,
            convert_game: method(converter, "Convert", &["Lettuce.BattleEngine.Schema.Game", "System.Boolean"])?,
            // `in GameContext`: a by-reference parameter.
            convert_context: il2cpp::method(converter, "Convert", &["Lettuce.BattleEngine.GameContext&"])
                .or_else(|| il2cpp::method(converter, "Convert", &["Lettuce.BattleEngine.GameContext"]))
                .ok_or("missing method ProtoConverter.Convert(in GameContext)")?,
            engine_do: method(class("Lettuce.BattleEngine.BattleEngine")?, "DoAction", &["", "", ""])?,
            to_byte_array: method(extensions, "ToByteArray", &["Google.Protobuf.IMessage"])?,
            merge_from: method(extensions, "MergeFrom", &["Google.Protobuf.IMessage", "System.Byte[]"])?,
            byte: class("System.Byte")?,
            game_proto,
            game_proto_ctor: method(game_proto, ".ctor", &[])?,
            game_origin: method(game, "get_Origin", &[])?,
            game_store: method(game, "get_Store", &[])?,
            game_context,
            game_context_ctor: method(game_context, ".ctor", &["", "Lettuce.BattleEngine.Origin.Origin", "Lettuce.BattleEngine.Store.Store"])?,
            model_path,
            model_path_offset: field(path_class, "<Path>k__BackingField")? - OBJECT_HEADER,
            resource_service,
            resolve_raw: method(resource_service, "ResolveRawDataAddress", &["System.String"])?,
            read_all_bytes: method(file, "ReadAllBytes", &["System.String"])?,
            write_all_bytes: method(file, "WriteAllBytes", &["System.String", "System.Byte[]"])?,
            convert_hint: method(converter, "Convert", &["Lettuce.BattleEngine.IActionHint"])?,
            engine_classes: [engine_classes[0], engine_classes[1]],
            spec_getters: [spec_getters[0], spec_getters[1]],
            spec_mode: field(spec, "BattleMode")?,
            spec_availability: field(spec, "AutoBattleAvailability")?,
            versus_modes: [enum_value(mode, "CasualPvP")?, enum_value(mode, "RankMatchPvE")?, enum_value(mode, "RankMatchPvP")?],
            available: enum_value(availability, "Available")?,
        })
    }
}

/// The battle protobuf messages, from the game's own descriptors.
pub fn load_schema() -> Result<Schema> {
    let message_descriptor = class("Google.Protobuf.Reflection.MessageDescriptor")?;
    let field_descriptor = class("Google.Protobuf.Reflection.FieldDescriptor")?;
    let field_type = class("Google.Protobuf.Reflection.FieldType")?;
    let message_kinds = [enum_value(field_type, "Message")?, enum_value(field_type, "Group")?];
    let name = method_in(message_descriptor, "get_Name", 0)?;
    let fields = method_in(message_descriptor, "get_Fields", 0)?;
    let field_name = method_in(field_descriptor, "get_Name", 0)?;
    let field_number = method_in(field_descriptor, "get_FieldNumber", 0)?;
    let is_repeated = method_in(field_descriptor, "get_IsRepeated", 0)?;
    let kind = method_in(field_descriptor, "get_FieldType", 0)?;
    let message_type = method_in(field_descriptor, "get_MessageType", 0)?;
    let oneof = il2cpp::method_in_hierarchy(field_descriptor, "get_RealContainingOneof", 0)
        .or_else(|| il2cpp::method_in_hierarchy(field_descriptor, "get_ContainingOneof", 0))
        .ok_or("missing ContainingOneof")?;
    let mut queue = Vec::new();
    for root in ["HiddenGame", "Game", "Action"] {
        let k = class(&alloc::format!("{}Schema.{}", ENGINE, root))?;
        queue.push(il2cpp::invoke(method_in(k, "get_Descriptor", 0)?, null_mut(), &mut [])?);
    }
    let mut schema = Schema::default();
    let mut in_order: Option<Method> = None;
    while let Some(desc) = queue.pop() {
        let type_name = il2cpp::read_string(il2cpp::invoke(name, desc, &mut [])?);
        if schema.contains(&type_name) {
            continue;
        }
        let collection = il2cpp::invoke(fields, desc, &mut [])?;
        let order = match in_order {
            Some(m) => m,
            None => *in_order.insert(method_in(il2cpp::object_class(collection), "InDeclarationOrder", 0)?),
        };
        let list = il2cpp::invoke(order, collection, &mut [])?;
        let list_class = il2cpp::object_class(list);
        let count = il2cpp::method_ending(list_class, "get_Count", 0).ok_or("missing get_Count")?;
        let item = il2cpp::method_ending(list_class, "get_Item", 1).ok_or("missing get_Item")?;
        let length = unboxed_i32(il2cpp::invoke(count, list, &mut [])?);
        let mut defs = Vec::new();
        for mut index in 0..length {
            let fd = il2cpp::invoke(item, list, &mut [arg(&mut index)])?;
            let field_kind = unboxed_i32(il2cpp::invoke(kind, fd, &mut [])?);
            let message = message_kinds.contains(&field_kind);
            let mut def = FieldDef {
                number: unboxed_i32(il2cpp::invoke(field_number, fd, &mut [])?) as u32,
                name: il2cpp::read_string(il2cpp::invoke(field_name, fd, &mut [])?),
                type_name: String::new(),
                repeated: read::<u8>(il2cpp::invoke(is_repeated, fd, &mut [])?, OBJECT_HEADER) != 0,
                message,
                oneof: !il2cpp::invoke(oneof, fd, &mut [])?.is_null(),
            };
            if message {
                let inner = il2cpp::invoke(message_type, fd, &mut [])?;
                def.type_name = il2cpp::read_string(il2cpp::invoke(name, inner, &mut [])?);
                queue.push(inner);
            }
            defs.push(def);
        }
        schema.insert(type_name, defs);
    }
    Ok(schema)
}

/// The solo auto-battle AI of one battle, made as
/// `BattleAutoBattleActivity.CreateAi` makes it for `MLAI`.
struct SoloAi {
    auto: Ptr,
    context: Ptr,
    pins: Vec<GcHandle>,
}

/// A question of the Auto loop being answered.
struct Pending {
    activity: Ptr,
    callback: Ptr,
    list: Ptr,
    req_id: u64,
    viewer: i32,
    types: Vec<i32>,
    attempts: u32,
    started: i64,
    state: Ptr,
    data: Ptr,
    hidden: Vec<u8>,
    /// The current attempt: the game decided from, its saved form, the
    /// boxed `UniTask<IAction[]>` deciding and how many cards were guessed.
    game: Vec<u8>,
    task: Ptr,
    invented: u32,
    /// Hidden hand cards placed from what following the battle showed.
    placed: u32,
    /// The state of the effect being resolved, from our copy of the game
    /// (see `effect_state`), and whether it was looked for.
    effect: Option<EffectState>,
    effect_looked: bool,
    /// Hand cards the server revealed, by owner.
    revealed: BTreeMap<u64, Vec<u64>>,
    pins: Vec<GcHandle>,
    attempt_pins: Vec<GcHandle>,
}

/// The saved values (`logic_common`) of each logic state being resolved,
/// in order: resolving effects, then attacks.
type EffectState = Vec<Vec<Option<Vec<u8>>>>;

/// The last move handed to the game, to replay on our copy of the game.
struct Played {
    req_id: u64,
    game: Vec<u8>,
    actions: Ptr,
    pin: GcHandle,
}

/// What the message hook answers the game (see `hooks`).
pub const NOT_OURS: u32 = 0;
pub const HANDLED: u32 = 1;
pub const NOT_HANDLED: u32 = 2;

/// `Action<Nullable<ActionUnit>>.Invoke` and the layout of its argument.
#[derive(Clone, Copy)]
struct Callback {
    invoke: Method,
    size: usize,
    has_value: usize,
    value: usize,
}

pub struct Auto {
    pub api: Api,
    schema: Schema,
    model: Ptr,
    repository: Ptr,
    solo: Option<SoloAi>,
    battle: Ptr,
    pending: Option<Pending>,
    callback: Option<Callback>,
    /// The last request left alone, and why: logged once each.
    skipped: (u64, &'static str),
    /// The last move handed to the game: request, actions, when.
    last_answer: (u64, String, i64),
    /// The request whose move the game played (no reset came after it).
    /// In versus the server moves on a little later: until then the game
    /// may ask that request again, and it gets no move instead of a
    /// second copy of the move.
    handed: Option<u64>,
    /// The last answer was "no move": the reset the loop sends after it
    /// does not mean a move was refused.
    answered_none: bool,
    played: Option<Played>,
    /// The battle engine and its silent frontend, to replay moves.
    engine: Option<(Ptr, Ptr)>,
    studied: u32,
    seed: u64,
    /// The battle followed (its client, kept alive) and the player.
    watched: Option<(Ptr, GcHandle)>,
    viewer: u64,
    /// When the view was last read, its fingerprint and state.
    watched_at: i64,
    view_print: u64,
    snapshot: Option<Snapshot>,
    /// What following the battle told the player.
    knowledge: Knowledge,
}

impl Auto {
    pub fn new(api: Api, schema: Schema) -> Auto {
        Auto {
            api,
            schema,
            model: null_mut(),
            repository: null_mut(),
            solo: None,
            battle: null_mut(),
            pending: None,
            callback: None,
            skipped: (u64::MAX, ""),
            last_answer: (0, String::new(), 0),
            handed: None,
            answered_none: false,
            played: None,
            engine: None,
            studied: 0,
            seed: sys::now_ms() as u64,
            watched: None,
            viewer: 0,
            watched_at: 0,
            view_print: 0,
            snapshot: None,
            knowledge: Knowledge::default(),
        }
    }

    fn f(&self, kind: &str, name: &str) -> Result<u32> {
        self.schema.number(kind, name)
    }

    /// The Auto loop asks a versus battle for a move, as
    /// `BattleAutoBattleActivity.OnMessage` receives it: not handled while a
    /// decision is running, otherwise answered now or once decided.
    pub fn on_determine(&mut self, activity: Ptr, message: Ptr) -> u32 {
        if let Some(pending) = &self.pending {
            if pending.activity == activity {
                return NOT_HANDLED;
            }
            self.drop_pending("its battle is over");
        }
        if activity != self.battle {
            self.new_battle(activity);
        }
        let callback: Ptr = read(message, self.api.message_callback);
        let list: Ptr = read(message, self.api.message_list);
        if callback.is_null() {
            return NOT_HANDLED;
        }
        match self.start(activity, callback, list) {
            Ok(true) => {}
            Ok(false) => self.answer(callback, 0, None),
            Err(e) => {
                warn!("auto-battle: no decision: {}", e);
                self.answer(callback, 0, None);
            }
        }
        HANDLED
    }

    /// The Auto loop's move was refused or failed: like the solo
    /// activity, the AI starts again from a clean state.
    pub fn on_reset(&mut self, activity: Ptr) -> u32 {
        if activity == self.battle && self.answered_none {
            // The loop's own reaction to "no move": nothing was refused.
            if let Some(solo) = &self.solo {
                if let Err(e) = il2cpp::invoke(self.api.auto_reset, solo.auto, &mut []) {
                    warn!("battle AI reset failed: {}", short_error(&e));
                }
            }
        } else if activity == self.battle {
            self.handed = None;
            let (req_id, names, at) = &self.last_answer;
            if self.battle_over() {
                info!("the battle is over: the game did not confirm request {}", req_id);
            } else if names.is_empty() {
                info!("the game did not play the last move: the battle AI is reset");
            } else {
                info!("the game did not play request {} ({}, handed {} ms ago): the battle AI is reset", req_id, names, sys::now_ms() - at);
            }
            // The move is still kept for replay: a move that opens a choice
            // (an attack whose effect asks for a card) is reported as not
            // played, and the next question needs it. A move that did not
            // happen is caught by the check of the replayed copy.
            if let Some(solo) = &self.solo {
                if let Err(e) = il2cpp::invoke(self.api.auto_reset, solo.auto, &mut []) {
                    warn!("battle AI reset failed: {}", short_error(&e));
                }
            }
        }
        HANDLED
    }

    /// Follows the running decision, on the main thread at every frame.
    pub fn frame(&mut self) {
        self.watch();
        let Some(pending) = self.pending.take() else { return };
        let status = il2cpp::invoke(self.api.task_status, il2cpp::unbox(pending.task), &mut []).map(unboxed_i32);
        if status == Ok(TASK_PENDING) {
            if sys::now_ms() - pending.started > DECISION_TIMEOUT_MS {
                error!("request {}: no decision after {} s; the loop will ask again", pending.req_id, DECISION_TIMEOUT_MS / 1000);
                self.finish(pending, None);
            } else {
                self.pending = Some(pending);
            }
            return;
        }
        let result = status.and_then(|status| {
            // A faulted or cancelled decision throws its error here.
            let awaiter = il2cpp::invoke(self.api.task_awaiter, il2cpp::unbox(pending.task), &mut [])?;
            let actions = il2cpp::invoke(self.api.awaiter_result, il2cpp::unbox(awaiter), &mut [])?;
            if status != TASK_SUCCEEDED || il2cpp::array_length(actions) == 0 {
                return Err(alloc::format!("no action (decision status {})", status));
            }
            Ok(actions)
        });
        match result {
            Ok(actions) => {
                let names: Vec<String> = (0..il2cpp::array_length(actions)).map(|i| il2cpp::class_name(il2cpp::object_class(il2cpp::array_object(actions, i)))).collect();
                info!(
                    "request {}: {} in {} ms ({} guessed cards, {} hand cards from what was seen{})",
                    pending.req_id,
                    names.join(" + "),
                    sys::now_ms() - pending.started,
                    pending.invented,
                    pending.placed,
                    if pending.attempts > 0 { alloc::format!(", attempt {}", pending.attempts + 1) } else { String::new() }
                );
                self.last_answer = (pending.req_id, names.join(" + "), sys::now_ms());
                self.keep_played(pending.req_id, &pending.game, actions);
                self.finish(pending, Some(actions));
            }
            Err(e) => self.failed(pending, e),
        }
    }

    /// A decision that gave no move: tried again, as the solo activity
    /// does, then left to the loop, which asks again.
    fn failed(&mut self, mut pending: Pending, e: String) {
        pending.attempts += 1;
        if pending.attempts == 1 && pending.effect_looked && pending.effect.is_none() {
            warn!("request {}: an effect is being resolved and its state could not be rebuilt", pending.req_id);
        }
        if pending.attempts < MAX_ATTEMPTS {
            warn!("request {}: attempt {} gave no move: {}", pending.req_id, pending.attempts, short_error(&e));
            match self.begin(&mut pending) {
                Ok(()) => {
                    self.pending = Some(pending);
                    return;
                }
                Err(e) => warn!("request {}: {}", pending.req_id, e),
            }
        }
        warn!("request {} (types {:?}): no move after {} attempts: {}", pending.req_id, pending.types, pending.attempts, e);
        let (hidden, game, state, types) = (pending.hidden.clone(), pending.game.clone(), pending.state, pending.types.clone());
        self.keep_for_study(pending.req_id, &hidden, &game, state, &types);
        self.finish(pending, None);
    }

    /// Answers the question and forgets it.
    fn finish(&mut self, mut pending: Pending, actions: Option<Ptr>) {
        if actions.is_some() {
            self.handed = Some(pending.req_id);
        }
        self.answer(pending.callback, pending.req_id, actions);
        for pin in pending.pins.drain(..).chain(pending.attempt_pins.drain(..)) {
            il2cpp::unpin(pin);
        }
    }

    fn drop_pending(&mut self, why: &str) {
        if let Some(mut pending) = self.pending.take() {
            info!("request {}: decision dropped ({})", pending.req_id, why);
            for pin in pending.pins.drain(..).chain(pending.attempt_pins.drain(..)) {
                il2cpp::unpin(pin);
            }
        }
    }

    /// A new battle: the AI of the last one goes, as its activity would.
    fn new_battle(&mut self, activity: Ptr) {
        self.battle = activity;
        self.handed = None;
        if let Some((_, pin)) = self.watched.take() {
            il2cpp::unpin(pin);
        }
        self.snapshot = None;
        self.view_print = 0;
        self.knowledge = Knowledge::default();
        if let Some(played) = self.played.take() {
            il2cpp::unpin(played.pin);
        }
        self.skipped = (u64::MAX, "");
        if let Some(old) = self.solo.take() {
            if let Err(e) = il2cpp::invoke(self.api.ml_context_dispose, old.context, &mut []) {
                warn!("battle AI context not released: {}", short_error(&e));
            }
            for pin in old.pins {
                il2cpp::unpin(pin);
            }
        }
    }

    /// Hands the decision to the waiting question:
    /// `OnDetermineAction(new ActionUnit(requirement, false, actions))`, or
    /// no move.
    fn answer(&mut self, callback: Ptr, req_id: u64, actions: Option<Ptr>) {
        self.answered_none = actions.is_none();
        let result = (|| -> Result<()> {
            let layout = match self.callback {
                Some(layout) => layout,
                None => {
                    let invoke = il2cpp::method_in_hierarchy(il2cpp::object_class(callback), "Invoke", 1).ok_or("missing Invoke")?;
                    let nullable = il2cpp::param_class(invoke, 0);
                    let layout = Callback {
                        invoke,
                        size: il2cpp::value_size(nullable),
                        has_value: field(nullable, "hasValue")? - OBJECT_HEADER,
                        value: field(nullable, "value")? - OBJECT_HEADER,
                    };
                    *self.callback.insert(layout)
                }
            };
            let mut value = vec![0u8; layout.size.max(32)];
            if let Some(actions) = actions {
                let pin = il2cpp::pin(actions);
                let unit = il2cpp::new_object(self.api.action_unit);
                let mut id = req_id as i32;
                let mut timeout = 0u8;
                let made = il2cpp::invoke(self.api.action_unit_ctor, il2cpp::unbox(unit), &mut [arg(&mut id), arg(&mut timeout), actions]);
                il2cpp::unpin(pin);
                made?;
                let size = il2cpp::value_size(self.api.action_unit).min(value.len() - layout.value);
                unsafe { core::ptr::copy_nonoverlapping(il2cpp::unbox(unit) as *const u8, value.as_mut_ptr().add(layout.value), size) };
                value[layout.has_value] = 1;
            }
            il2cpp::invoke(layout.invoke, callback, &mut [value.as_mut_ptr() as Ptr])?;
            Ok(())
        })();
        if let Err(e) = result {
            error!("request {}: the answer did not reach the game: {}", req_id, e);
        }
    }

    /// Reads the player's request; when it is theirs, starts deciding it.
    /// False: nothing to decide (answered "no move").
    fn start(&mut self, activity: Ptr, callback: Ptr, list: Ptr) -> Result<bool> {
        let api = &self.api;
        let presenter: Ptr = read(activity, api.activity_client_presenter);
        let client: Ptr = read(presenter, api.presenter_client);
        let state = il2cpp::invoke(api.client_game_state, client, &mut [])?;
        if state.is_null() {
            self.skip(0, "no game state yet");
            return Ok(false);
        }
        let state_class = il2cpp::object_class(state);
        let hidden = il2cpp::invoke(method_in(state_class, "get_Game", 0)?, state, &mut [])?;
        let data = il2cpp::invoke(method_in(state_class, "get_Data", 0)?, state, &mut [])?;
        let app_player = il2cpp::read_string(read(client, api.client_app_player));
        let mut yes = 1u8;
        let proto = il2cpp::invoke(api.convert_hidden, null_mut(), &mut [hidden, arg(&mut yes)])?;
        let bytes = il2cpp::byte_array_data(il2cpp::invoke(api.to_byte_array, null_mut(), &mut [proto])?);
        let hg = parse(&bytes)?;

        // The player and the move the game expects from them.
        let matched = sub(&sub(&hg, self.f("HiddenGame", "origin")?), self.f("HiddenOrigin", "match")?);
        let mut viewer = 0u64;
        for side in ["player1", "player2"] {
            let op = sub(&matched, self.f("HiddenMatch", side)?);
            if text(&op, self.f("HiddenOriginPlayer", "app_player_id")?) == app_player {
                viewer = num(&sub(&op, self.f("HiddenOriginPlayer", "battle_player_id")?), 1);
            }
        }
        let turn = sub(&sub(&hg, self.f("HiddenGame", "store")?), self.f("HiddenStore", "turn")?);
        let req = sub(&turn, self.f("HiddenTurn", "action_requirement")?);
        let req_id = num(&req, self.f("HiddenActionRequirement", "action_requirement_id")?);
        let expected_player = self.f("ExpectedAction", "player_id")?;
        let expected_types = self.f("ExpectedAction", "action_types")?;
        let mut types: Vec<i32> = Vec::new();
        let mut mine = false;
        for e in all(&req, self.f("HiddenActionRequirement", "expected_actions")?) {
            let ea = parse(&e.data)?;
            if num(&sub(&ea, expected_player), 1) != viewer {
                continue;
            }
            mine = true;
            types.extend(pb::varints(&ea, expected_types).iter().map(|t| *t as i32));
        }
        if viewer != 0 && self.watched.map(|w| w.0) != Some(client) {
            if let Some((_, pin)) = self.watched.take() {
                il2cpp::unpin(pin);
            }
            self.watched = Some((client, il2cpp::pin(client)));
            self.viewer = viewer;
        }
        self.observe(&bytes);
        if viewer == 0 || !mine {
            self.skip(req_id, if viewer == 0 { "the player is not in the match" } else { "the move expected is the opponent's" });
            return Ok(false);
        }
        if self.handed == Some(req_id) {
            self.skip(req_id, "its move is played; the server has not moved on yet");
            return Ok(false);
        }
        self.ensure_solo_ai(data)?;
        let mut pins = vec![il2cpp::pin(callback), il2cpp::pin(state), il2cpp::pin(data)];
        if !list.is_null() {
            pins.push(il2cpp::pin(list));
        }
        let mut pending = Pending {
            activity,
            callback,
            list,
            req_id,
            viewer: viewer as i32,
            types,
            attempts: 0,
            started: sys::now_ms(),
            state,
            data,
            hidden: bytes,
            game: Vec::new(),
            task: null_mut(),
            invented: 0,
            placed: 0,
            effect: None,
            effect_looked: false,
            revealed: BTreeMap::new(),
            pins,
            attempt_pins: Vec::new(),
        };
        if let Err(e) = self.begin(&mut pending) {
            self.finish(pending, None);
            return Err(e);
        }
        self.pending = Some(pending);
        Ok(true)
    }

    /// Starts one decision, as `BattleAutoBattleActivity.DetermineActionsAsync`
    /// does: the placement of the set-up with its card list, any other move
    /// otherwise. Each attempt guesses the hidden cards anew.
    fn begin(&mut self, pending: &mut Pending) -> Result<()> {
        for pin in pending.attempt_pins.drain(..) {
            il2cpp::unpin(pin);
        }
        self.seed = self.seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
        let mut converter = HiddenToGame::new(&self.schema, Picker::new(self.seed)).with_knowledge(self.knowledge.clone());
        pending.game = converter.convert(&pending.hidden)?;
        pending.invented = converter.invented;
        pending.placed = converter.placed;
        pending.revealed = converter.revealed_ids();
        // An effect being resolved: its saved values, hidden from the
        // player's view, come from our copy of the game.
        if !pending.effect_looked && !self.effect_lists(&pending.game)?.iter().all(|l| l.is_empty()) {
            pending.effect_looked = true;
            match self.effect_state(pending) {
                Ok(state) => {
                    info!("request {}: effect state from our copy of the game (request {} replayed)", pending.req_id, self.played.as_ref().map_or(0, |p| p.req_id));
                    pending.effect = Some(state);
                }
                Err(e) => info!("request {}: effect state not rebuilt: {}", pending.req_id, e),
            }
        }
        if let Some(state) = &pending.effect {
            pending.game = self.with_effect_state(&pending.game, state)?;
        }
        let (context, context_pin) = self.context_of(pending.data, &pending.game)?;
        pending.attempt_pins.push(context_pin);
        let solo = self.solo.as_ref().ok_or("AI not ready")?;
        let mut viewer = pending.viewer;
        let mut token = [0u8; 16];
        let task = if pending.list.is_null() {
            il2cpp::invoke(self.api.auto_determine, solo.auto, &mut [context, arg(&mut viewer), token.as_mut_ptr() as Ptr])?
        } else {
            il2cpp::invoke(self.api.auto_prepare, solo.auto, &mut [context, pending.list, arg(&mut viewer), token.as_mut_ptr() as Ptr])?
        };
        if task.is_null() {
            return Err(String::from("the battle AI gave no task"));
        }
        pending.attempt_pins.push(il2cpp::pin(task));
        pending.task = task;
        Ok(())
    }

    /// The battle's AI, made like the solo one: the ML AI on the game's
    /// model, with the auto-battle settings of the game's data (its default
    /// settings when the data has none), inside `AutoBattleAI`.
    fn ensure_solo_ai(&mut self, data: Ptr) -> Result<()> {
        if self.solo.is_some() {
            return Ok(());
        }
        let started = sys::now_ms();
        self.load_model()?;
        let api = &self.api;
        let mut pins = Vec::new();
        let mut keep = |object: Ptr| {
            pins.push(il2cpp::pin(object));
            object
        };
        let context = keep(il2cpp::new_object(api.ml_context));
        il2cpp::invoke(api.ml_context_ctor, context, &mut [])?;
        il2cpp::invoke(api.ml_context_init, context, &mut [data, self.model])?;
        let mut params: Ptr = null_mut();
        let mut origin = "default";
        if !self.repository.is_null() {
            if let Some(get) = il2cpp::virtual_method(self.repository, api.auto_battle_params) {
                match il2cpp::invoke(get, self.repository, &mut []) {
                    Ok(found) if !found.is_null() => {
                        params = found;
                        origin = "auto-battle";
                    }
                    Ok(_) => {}
                    Err(e) => warn!("auto-battle settings not readable: {}", short_error(&e)),
                }
            }
        }
        if params.is_null() {
            params = il2cpp::invoke(api.default_params, null_mut(), &mut [])?;
        }
        let params = keep(params);
        let ml = keep(il2cpp::new_object(api.ml_ai));
        il2cpp::invoke(api.ml_ai_ctor, ml, &mut [context, params])?;
        let auto = keep(il2cpp::new_object(api.auto_ai));
        il2cpp::invoke(api.auto_ai_ctor, auto, &mut [ml])?;
        self.solo = Some(SoloAi { auto, context, pins });
        info!("battle AI ready in {} ms ({} settings)", sys::now_ms() - started, origin);
        Ok(())
    }

    /// Reads the player's view now and then to follow the battle: what a
    /// player sees go by is not kept in the view itself.
    fn watch(&mut self) {
        let Some((client, _)) = self.watched else { return };
        let now = sys::now_ms();
        if now - self.watched_at < WATCH_MS {
            return;
        }
        self.watched_at = now;
        if let Ok(bytes) = self.read_view(client) {
            self.observe(&bytes);
        }
    }

    /// The player's view of the battle, as saved by the game.
    fn read_view(&self, client: Ptr) -> Result<Vec<u8>> {
        let state = il2cpp::invoke(self.api.client_game_state, client, &mut [])?;
        if state.is_null() {
            return Err(String::from("no game state"));
        }
        let hidden = il2cpp::invoke(method_in(il2cpp::object_class(state), "get_Game", 0)?, state, &mut [])?;
        if hidden.is_null() {
            return Err(String::from("no game"));
        }
        let mut yes = 1u8;
        let proto = il2cpp::invoke(self.api.convert_hidden, null_mut(), &mut [hidden, arg(&mut yes)])?;
        Ok(il2cpp::byte_array_data(il2cpp::invoke(self.api.to_byte_array, null_mut(), &mut [proto])?))
    }

    /// Learns from a new state of the player's view.
    fn observe(&mut self, bytes: &[u8]) {
        let print = fingerprint(bytes);
        if print == self.view_print {
            return;
        }
        self.view_print = print;
        let snap = match hidden::snapshot(&self.schema, bytes) {
            Ok(snap) => snap,
            Err(e) => {
                warn!("battle not followed: {}", e);
                return;
            }
        };
        if let Some(last) = &self.snapshot {
            for note in self.knowledge.learn(last, &snap, self.viewer) {
                info!("seen: {}", note);
            }
        }
        self.snapshot = Some(snap);
    }

    /// Whether the battle followed has a result.
    fn battle_over(&self) -> bool {
        let Some((client, _)) = self.watched else { return false };
        let Ok(bytes) = self.read_view(client) else { return false };
        let read = || -> Result<bool> {
            let store = sub(&parse(&bytes)?, self.f("HiddenGame", "store")?);
            let result = sub(&store, self.f("HiddenStore", "result")?);
            Ok(num(&result, self.f("Result", "state")?) != 0)
        };
        read().unwrap_or(false)
    }

    /// Notes, once, that the Auto loop asked while there was no move of the
    /// player's to play.
    fn skip(&mut self, req_id: u64, why: &'static str) {
        if self.skipped != (req_id, why) {
            self.skipped = (req_id, why);
            info!("request {}: nothing to play ({})", req_id, why);
        }
    }

    /// Keeps the move handed to the game, with the game it was decided on.
    fn keep_played(&mut self, req_id: u64, game: &[u8], actions: Ptr) {
        if let Some(old) = self.played.take() {
            il2cpp::unpin(old.pin);
        }
        self.played = Some(Played { req_id, game: game.to_vec(), actions, pin: il2cpp::pin(actions) });
    }

    fn engine(&mut self) -> Result<(Ptr, Ptr)> {
        if let Some(engine) = self.engine {
            return Ok(engine);
        }
        let mut made = Vec::new();
        for (class, ctor) in self.api.engine_classes {
            let object = il2cpp::new_object(class);
            il2cpp::pin(object);
            il2cpp::invoke(ctor, object, &mut [])?;
            made.push(object);
        }
        Ok(*self.engine.insert((made[0], made[1])))
    }

    /// The state of the effect the server asks about, as solo battles have
    /// it: our last move replayed on the game it was decided on (as
    /// `BattleAutoBattleActivity.TryGetSequentialActions` plays it on a copy),
    /// when the move our copy then expects is the one the server asks.
    fn effect_state(&mut self, pending: &Pending) -> Result<EffectState> {
        let (engine, frontend) = self.engine()?;
        let played = self.played.as_ref().ok_or("no move of ours before it")?;
        if played.req_id >= pending.req_id {
            return Err(String::from("our last move is not before it"));
        }
        // What the server revealed since (an opponent's hand shown by the
        // move) is placed in the copy the move is replayed on.
        let base = self.place_revealed(&played.game, &pending.revealed)?;
        let (context, pin) = self.context_of(pending.data, &base)?;
        let replayed = (|| -> Result<Vec<u8>> {
            for i in 0..il2cpp::array_length(played.actions) {
                il2cpp::invoke(self.api.engine_do, engine, &mut [context, il2cpp::array_object(played.actions, i), frontend])?;
            }
            let proto = il2cpp::invoke(self.api.convert_context, null_mut(), &mut [context])?;
            Ok(il2cpp::byte_array_data(il2cpp::invoke(self.api.to_byte_array, null_mut(), &mut [proto])?))
        })();
        il2cpp::unpin(pin);
        let replayed = replayed.map_err(|e| alloc::format!("request {} not replayed: {}", played.req_id, short_error(&e)))?;
        let mut ours = self.expected_types(&replayed, pending.viewer)?;
        let mut asked = pending.types.clone();
        ours.sort_unstable();
        asked.sort_unstable();
        if ours != asked {
            return Err(alloc::format!("our copy expects {:?}, the server asks {:?}", ours, asked));
        }
        let lists = self.effect_lists(&replayed)?;
        let mine = self.effect_lists(&pending.game)?;
        if lists.iter().map(|l| l.len()).ne(mine.iter().map(|l| l.len())) {
            return Err(String::from("the effects being resolved differ"));
        }
        Ok(lists)
    }

    /// A saved game whose hands hold the cards revealed to be there: each
    /// card guessed elsewhere changes place with a guessed card of that hand
    /// (a guessed card is a real card of the player, only its place is
    /// guessed).
    fn place_revealed(&self, game: &[u8], revealed: &BTreeMap<u64, Vec<u64>>) -> Result<Vec<u8>> {
        if revealed.is_empty() {
            return Ok(game.to_vec());
        }
        let mut cards = Vec::new();
        self.cards_in(game, "Game", false, &mut cards)?;
        let bytes_of = |id: u64| cards.iter().find(|c| c.0 == id).map(|c| c.3.clone());
        let mut swaps: BTreeMap<u64, Vec<u8>> = BTreeMap::new();
        for (owner, ids) in revealed {
            let hand: Vec<u64> = cards.iter().filter(|c| c.2 && c.1 == *owner).map(|c| c.0).collect();
            let mut free: Vec<u64> = hand.iter().copied().filter(|id| !ids.contains(id)).collect();
            for id in ids.iter().filter(|id| !hand.contains(id)) {
                let (Some(card), Some(other)) = (bytes_of(*id), free.pop()) else { continue };
                swaps.insert(other, card);
                swaps.insert(*id, bytes_of(other).unwrap_or_default());
            }
        }
        if swaps.is_empty() {
            return Ok(game.to_vec());
        }
        self.rewrite_cards(game, "Game", &swaps)
    }

    /// Every card of a saved game: id, controller, whether it is in a hand,
    /// its message.
    fn cards_in(&self, buf: &[u8], kind: &str, in_hand: bool, out: &mut Vec<(u64, u64, bool, Vec<u8>)>) -> Result<()> {
        let fields = parse(buf)?;
        if kind == "Card" {
            let id = num(&sub(&fields, self.f("Card", "id")?), 1);
            let controller = num(&sub(&fields, self.f("Card", "controller")?), 1);
            out.push((id, controller, in_hand, buf.to_vec()));
            return Ok(());
        }
        let Some(defs) = self.schema.fields(kind) else { return Ok(()) };
        for fld in &fields {
            if let Some(d) = defs.iter().find(|d| d.number == fld.n) {
                if d.message && fld.wt == 2 {
                    self.cards_in(&fld.data, &d.type_name, in_hand || kind == "Hand", out)?;
                }
            }
        }
        Ok(())
    }

    /// A saved game with the cards of `swaps` (by id) replaced.
    fn rewrite_cards(&self, buf: &[u8], kind: &str, swaps: &BTreeMap<u64, Vec<u8>>) -> Result<Vec<u8>> {
        let mut fields = parse(buf)?;
        if kind == "Card" {
            let id = num(&sub(&fields, self.f("Card", "id")?), 1);
            return Ok(swaps.get(&id).cloned().unwrap_or_else(|| buf.to_vec()));
        }
        let Some(defs) = self.schema.fields(kind) else { return Ok(buf.to_vec()) };
        for fld in fields.iter_mut() {
            if let Some(d) = defs.iter().find(|d| d.number == fld.n) {
                if d.message && fld.wt == 2 {
                    fld.data = self.rewrite_cards(&fld.data, &d.type_name, swaps)?;
                }
            }
        }
        Ok(encode(&fields))
    }

    /// The move types a saved game expects from the player.
    fn expected_types(&self, game: &[u8], viewer: i32) -> Result<Vec<i32>> {
        let store = sub(&parse(game)?, self.f("Game", "store")?);
        let turn = sub(&store, self.f("Store", "turn")?);
        let req = sub(&turn, self.f("Turn", "action_requirement")?);
        let player = self.f("ExpectedAction", "player_id")?;
        let kinds = self.f("ExpectedAction", "action_types")?;
        let mut types = Vec::new();
        for e in all(&req, self.f("ActionRequirement", "expected_actions")?) {
            let ea = parse(&e.data)?;
            if num(&sub(&ea, player), 1) == viewer as u64 {
                types.extend(pb::varints(&ea, kinds).iter().map(|t| *t as i32));
            }
        }
        Ok(types)
    }

    /// The saved values of each logic state being resolved.
    fn effect_lists(&self, game: &[u8]) -> Result<EffectState> {
        let common = self.f("LogicState", "logic_common")?;
        let logic = sub(&sub(&parse(game)?, self.f("Game", "store")?), self.f("Store", "logic_store")?);
        let mut out = Vec::new();
        for list in [self.f("LogicStore", "resolving_states")?, self.f("LogicStore", "attack_states")?] {
            let mut states = Vec::new();
            for state in all(&logic, list) {
                states.push(get(&parse(&state.data)?, common).map(|c| c.data.clone()));
            }
            out.push(states);
        }
        Ok(out)
    }

    /// A saved game whose logic states being resolved carry `state`.
    fn with_effect_state(&self, game_bytes: &[u8], state: &EffectState) -> Result<Vec<u8>> {
        let game_store = self.f("Game", "store")?;
        let logic_store = self.f("Store", "logic_store")?;
        let common = self.f("LogicState", "logic_common")?;
        let lists = [self.f("LogicStore", "resolving_states")?, self.f("LogicStore", "attack_states")?];
        let mut game = parse(game_bytes)?;
        for g in game.iter_mut().filter(|x| x.n == game_store && x.wt == 2) {
            let mut store = parse(&g.data)?;
            for st in store.iter_mut().filter(|x| x.n == logic_store && x.wt == 2) {
                let mut logic = parse(&st.data)?;
                for (list, saved) in lists.iter().zip(state) {
                    let mut index = 0;
                    for x in logic.iter_mut().filter(|x| x.n == *list && x.wt == 2) {
                        let values = saved.get(index).ok_or("the effects being resolved differ")?;
                        index += 1;
                        let mut fields: Vec<Field> = parse(&x.data)?.into_iter().filter(|y| y.n != common).collect();
                        if let Some(values) = values {
                            fields.push(bytes(common, values.clone()));
                        }
                        x.data = encode(&fields);
                    }
                }
                st.data = encode(&logic);
            }
            g.data = encode(&store);
        }
        Ok(encode(&game))
    }

    /// Saves a failed request's view, rebuilt game and server options in the
    /// game's files folder, at most `STUDY_LIMIT` times per session.
    fn keep_for_study(&mut self, req_id: u64, hidden: &[u8], game: &[u8], state: Ptr, types: &[i32]) {
        if self.studied >= STUDY_LIMIT {
            return;
        }
        self.studied += 1;
        let api = &self.api;
        let write = |suffix: &str, data: &[u8]| {
            let path = alloc::format!("{}/ptcgp-auto-{}.{}", STUDY_DIR, req_id, suffix);
            let _ = il2cpp::invoke(api.write_all_bytes, null_mut(), &mut [il2cpp::new_string(&path), il2cpp::byte_array(api.byte, data)]);
        };
        write("hidden", hidden);
        write("game", game);
        let Ok(hints) = il2cpp::invoke(method_in(il2cpp::object_class(state), "get_Hints", 0).unwrap_or(api.write_all_bytes), state, &mut []) else { return };
        if hints.is_null() {
            return;
        }
        let Some(get_item) = il2cpp::method_ending(il2cpp::object_class(hints), "get_Item", 1) else { return };
        for t in types {
            let mut key = *t;
            if let Ok(hint) = il2cpp::invoke(get_item, hints, &mut [arg(&mut key)]) {
                if hint.is_null() {
                    continue;
                }
                if let Ok(proto) = il2cpp::invoke(api.convert_hint, null_mut(), &mut [hint]) {
                    if let Ok(array) = il2cpp::invoke(api.to_byte_array, null_mut(), &mut [proto]) {
                        write(&alloc::format!("hint{}", t), &il2cpp::byte_array_data(array));
                    }
                }
            }
        }
        info!("request {}: kept for study in {}", req_id, STUDY_DIR);
    }

    /// The game rebuilt from its saved form, as the AI's context.
    fn context_of(&self, data: Ptr, game_bytes: &[u8]) -> Result<(Ptr, il2cpp::GcHandle)> {
        let api = &self.api;
        let mut yes = 1u8;
        let game_proto = il2cpp::new_object(api.game_proto);
        il2cpp::invoke(api.game_proto_ctor, game_proto, &mut [])?;
        il2cpp::invoke(api.merge_from, null_mut(), &mut [game_proto, il2cpp::byte_array(api.byte, game_bytes)])?;
        let game = il2cpp::invoke(api.convert_game, null_mut(), &mut [game_proto, arg(&mut yes)])?;
        let origin = il2cpp::invoke(api.game_origin, game, &mut [])?;
        let store = il2cpp::invoke(api.game_store, game, &mut [])?;
        let boxed = il2cpp::new_object(api.game_context);
        let pin = il2cpp::pin(boxed);
        let context = il2cpp::unbox(boxed);
        if let Err(e) = il2cpp::invoke(api.game_context_ctor, context, &mut [data, origin, store]) {
            il2cpp::unpin(pin);
            return Err(e);
        }
        Ok((context, pin))
    }

    /// Reads the battle AI model while the game's service locator is set:
    /// the game can leave it empty for the rest of the session after
    /// restarting its services (seen on a real phone at every start), and
    /// battles only need the model it gives access to. When the model is not
    /// readable yet, the first move reads it, as before.
    pub fn preload(&mut self) {
        let started = sys::now_ms();
        match self.load_model() {
            Ok(()) => info!("battle AI model kept in {} ms", sys::now_ms() - started),
            Err(e) => info!("battle AI model not read at start ({}); the first move reads it", e),
        }
        // The auto-battle settings come from the same locator: their
        // repository is kept now, read in the first battle (the game's data
        // is loaded by then).
        match service(self.api.params_repository) {
            Ok(repository) => {
                il2cpp::pin(repository);
                self.repository = repository;
            }
            Err(e) => info!("auto-battle settings not reachable at start ({}); the AI uses its default settings", e),
        }
    }

    /// The game's battle AI model, read like the solo battles read it.
    fn load_model(&mut self) -> Result<()> {
        if !self.model.is_null() {
            return Ok(());
        }
        let api = &self.api;
        let path = il2cpp::invoke(api.model_path, null_mut(), &mut [])?;
        let address: Ptr = read(il2cpp::unbox(path), api.model_path_offset);
        let service = service(api.resource_service)?;
        let resolve = il2cpp::virtual_method(service, api.resolve_raw).ok_or("missing ResolveRawDataAddress")?;
        let file = il2cpp::invoke(resolve, service, &mut [address])?;
        let bytes = il2cpp::invoke(api.read_all_bytes, null_mut(), &mut [file])?;
        if il2cpp::array_length(bytes) == 0 {
            return Err(String::from("the battle AI model is empty"));
        }
        il2cpp::pin(bytes);
        info!("battle AI model: {} bytes from {}", il2cpp::array_length(bytes), il2cpp::read_string(file));
        self.model = bytes;
        Ok(())
    }
}

/// A game service, from the game's service locator.
fn service(interface: Ptr) -> Result<Ptr> {
    let helper = class("Lettuce.Infrastructure.Core.RuntimeHelper")?;
    let locator = il2cpp::static_field(helper, "_locator").ok_or("missing service locator")?;
    if locator.is_null() {
        return Err(String::from("the game's service locator is not ready"));
    }
    let manager = class("Sharin.RuntimeTypeManager")?;
    let get = method(manager, "Get", &["System.Type"])?;
    let runtime_type = il2cpp::invoke(get, null_mut(), &mut [il2cpp::type_object(interface)])?;
    let mut type_id: i32 = read(runtime_type, field(il2cpp::object_class(runtime_type), "Id")?);
    let get_service = method(il2cpp::object_class(locator), "GetService", &["Sharin.RuntimeTypeId"])?;
    let service = il2cpp::invoke(get_service, locator, &mut [arg(&mut type_id)])?;
    if service.is_null() {
        return Err(alloc::format!("the game's {} is unavailable", il2cpp::class_name(interface)));
    }
    Ok(service)
}

/// FNV-1a of a saved view, to read each new state once.
fn fingerprint(data: &[u8]) -> u64 {
    data.iter().fold(0xcbf2_9ce4_8422_2325u64, |h, b| (h ^ *b as u64).wrapping_mul(0x100_0000_01b3))
}
