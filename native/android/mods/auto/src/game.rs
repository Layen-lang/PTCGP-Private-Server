//! The versus auto-battle: when the game's Auto button asks for a move, the
//! player's view of the battle becomes a full game with guessed hidden cards
//! (see `hidden`), the game's own ML battle AI (the solo "expert" one, with
//! its best settings) picks the move and the game plays it.
//!
//! Every call into the game goes through `il2cpp_runtime_invoke`, which
//! catches managed exceptions: none may unwind through this library.

use alloc::collections::BTreeSet;
use alloc::string::String;
use alloc::vec;
use alloc::vec::Vec;
use core::ptr::null_mut;

use crate::hidden::{HiddenToGame, Picker};
use crate::il2cpp::{self, GcHandle, Method, Ptr, ARRAY_DATA, OBJECT_HEADER};
use crate::pb::{self, all, bytes, encode, int, msg, num, parse, sub, text, Field};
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

/// A field's offset; an auto-property's name finds its backing field.
/// Steps tried for an effect whose current step is hidden.
const MAX_EFFECT_STEPS: i64 = 8;
const STUDY_LIMIT: u32 = 6;
/// Index of `AtomicActionHistory` among the AI's simple helper classes.
const ATOMIC_HISTORY: usize = 3;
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

/// `LogicState_CommonParameter_Type.Long` in the saved game.
const LONG_PARAMETER: u64 = 2;

fn field(klass: Ptr, name: &str) -> Result<usize> {
    il2cpp::field_offset(klass, name)
        .or_else(|| il2cpp::field_offset(klass, &alloc::format!("<{}>k__BackingField", name)))
        .ok_or_else(|| alloc::format!("missing field {}.{}", il2cpp::class_name(klass), name))
}

fn enum_value(klass: Ptr, name: &str) -> Result<i32> {
    il2cpp::enum_value(klass, name).ok_or_else(|| alloc::format!("missing value {}.{}", il2cpp::class_name(klass), name))
}

/// The first method of a class (not its parents) matching a predicate.
fn find_method(klass: Ptr, name: &str, count: usize, accept: impl Fn(Method) -> bool) -> Option<Method> {
    unsafe {
        let mut iter: Ptr = null_mut();
        loop {
            let info = (il2cpp::api().il2cpp_class_get_methods)(klass, &mut iter);
            if info.is_null() {
                return None;
            }
            let m = Method { info };
            let n = core::ffi::CStr::from_ptr((il2cpp::api().il2cpp_method_get_name)(info));
            if n.to_bytes() == name.as_bytes() && (il2cpp::api().il2cpp_method_get_param_count)(info) as usize == count && accept(m) {
                return Some(m);
            }
        }
    }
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
    activity_input_presenter: usize,
    activity_view_model: usize,
    create_prepare_list: Method,
    pub presenter_client: usize,
    pub pvp_client: Ptr,
    client_app_player: usize,
    client_game_state: Method,
    do_auto: Method,
    action_unit: Ptr,
    action_unit_ctor: Method,
    iaction: Ptr,
    // Serialization.
    convert_hidden: Method,
    convert_game: Method,
    convert_action: Method,
    to_byte_array: Method,
    merge_from: Method,
    byte: Ptr,
    game_proto: Ptr,
    game_proto_ctor: Method,
    action_proto: Ptr,
    action_proto_ctor: Method,
    game_origin: Method,
    game_store: Method,
    game_context: Ptr,
    game_context_ctor: Method,
    // Battle AI.
    create_interpreter: Method,
    interpreter: Ptr,
    session: Ptr,
    session_ctor: Method,
    determine: Method,
    engine_do: Method,
    extractor: Ptr,
    extractor_ctor: Method,
    simple: Vec<(Ptr, Method)>,
    random: Ptr,
    random_ctor: Method,
    params: Ptr,
    params_ctor: Method,
    setters: Vec<(Method, Setting)>,
    // Expected actions.
    action_type: Ptr,
    flip_coin: i32,
    prepare_types: [i32; 2],
    expected: Ptr,
    expected_ctor: Method,
    pub expected_size: usize,
    // AI model.
    model_path: Method,
    model_path_offset: usize,
    resource_service: Ptr,
    resolve_raw: Method,
    read_all_bytes: Method,
    write_all_bytes: Method,
    convert_hint: Method,
    // Hooks.
    pub determine_async: Method,
    pub facade: Ptr,
    pub get_expected: Method,
    pub create_hint: Method,
    pub validate: Method,
    pub playable: Method,
    /// The battle services' `PresentationSpecification` getters: versus
    /// (`BattlePvPRootActivity`'s) and shared (solo, rank match PvE).
    pub spec_getters: [(Ptr, Method, usize); 2],
    pub spec_mode: usize,
    pub spec_availability: usize,
    pub versus_modes: [i32; 3],
    pub available: i32,
}

#[derive(Clone, Copy)]
enum Setting {
    F64(f64),
    I32(i32),
    Bool(bool),
}

const ENGINE: &str = "Lettuce.BattleEngine.";

impl Api {
    pub fn resolve() -> Result<Api> {
        let activity = class("Lettuce.Presentation.Battle.Activity.BattleActivity")?;
        let client_presenter = class("Lettuce.Presentation.Battle.Presenter.BattleClientPresenter")?;
        let pvp_client = class("Lettuce.Infrastructure.BattlePvP.BattlePvPClient")?;
        let input = class("Lettuce.Presentation.Battle.Presenter.Input.BattleInputPresenter")?;
        let action_unit = class("Lettuce.Infrastructure.BattleEngineIntegration.ActionUnit")?;
        let converter = class("Lettuce.BattleEngine.Serialization.Proto.ProtoConverter")?;
        let extensions = class("Google.Protobuf.MessageExtensions")?;
        let game_proto = class("Lettuce.BattleEngine.Schema.Game")?;
        let action_proto = class("Lettuce.BattleEngine.Schema.Action")?;
        let game = class("Lettuce.BattleEngine.Game")?;
        let game_context = class("Lettuce.BattleEngine.GameContext")?;
        let ml_ai = class("Lettuce.BattleAI.ML.MlAi")?;
        let session = class("Lettuce.BattleAI.ML.Session")?;
        let extractor = class("Lettuce.BattleAI.Common.ML.FeatureExtractor")?;
        let random = class("Lettuce.BattleEngine.BtRandom")?;
        let params = class("Lettuce.BattleAI.Common.MlAiParameterInfo")?;
        let action_type = class("Lettuce.BattleEngine.Value.ActionType")?;
        let expected = class("Lettuce.BattleEngine.Action.LocalExpectedAction")?;
        let facade = class("Lettuce.BattleEngine.Executor.Process.GameProcessFacade")?;
        let spec = class("Lettuce.Infrastructure.BattleEngineIntegration.BattlePresentationSpecification")?;
        let mode = class("Lettuce.Infrastructure.BattleEngineIntegration.BattleMode")?;
        let availability = class("Lettuce.Infrastructure.Impl.ActivityData.AutoBattleAvailability")?;
        let paths = class("Lettuce.Infrastructure.Impl.ResourcePath.Paths/AI")?;
        let resource_service = class("Sharin.Resources.IResourceService")?;
        let file = class("System.IO.File")?;

        let mut simple = Vec::new();
        for name in [
            "Lettuce.BattleAI.Common.Action.AtomicActionConverter",
            "Lettuce.BattleEngine.BattleEngine",
            "Lettuce.BattleAI.Common.Action.ActionHistory",
            "Lettuce.BattleAI.Common.Action.AtomicActionHistory",
            "Lettuce.BattleAI.ML.Timer",
            "Lettuce.BattleEngine.EmptyFrontend",
        ] {
            let k = class(name)?;
            simple.push((k, method(k, ".ctor", &[])?));
        }
        let mut setters = Vec::new();
        for (name, value) in [
            ("Temperature", Setting::F64(0.0)),
            ("ProbabilityThreshold", Setting::F64(0.2)),
            ("TopK", Setting::I32(999)),
            ("TopP", Setting::F64(1.0)),
            ("BestActionProbabilityCoefficient", Setting::F64(1.0)),
            ("BestActionProbabilityCoefficientForActionType", Setting::F64(1.0)),
            ("MaxActionCount", Setting::I32(18)),
            ("UseRuleBasedReroll", Setting::Bool(true)),
            ("MaxAtomicActionCount", Setting::I32(30)),
            ("MaxInputCardCount", Setting::I32(80)),
        ] {
            setters.push((method(params, &alloc::format!("set_{}", name), &[""])?, value));
        }
        let expected_ctor = find_method(expected, ".ctor", 4, |m| il2cpp::param_type_name(m, 2).starts_with("System.Collections.Generic.IReadOnlyList"))
            .ok_or("missing LocalExpectedAction constructor")?;
        let mut spec_getters = Vec::new();
        for name in ["Lettuce.Presentation.BattlePvP.BattlePvPRootActivity/RequiredService", "Lettuce.Infrastructure.BattleEngineIntegration.RequiredService"] {
            let service = class(name)?;
            spec_getters.push((service, method(service, "get_PresentationSpecification", &[])?, field(service, "PresentationSpecification")?));
        }
        let get_expected = il2cpp::method_ending(facade, "IActionDispatcher.GetExpectedAction", 1).ok_or("missing GetExpectedAction")?;
        let model_path = method(paths, "get_Battle", &[])?;
        let path_class = il2cpp::return_class(model_path);
        let determine_async = il2cpp::method_ending(activity, "IAutoBattleActionRequester.DetermineActionAsync", 1).ok_or("missing DetermineActionAsync")?;
        let element = il2cpp::element_size(action_type);
        if element != 4 {
            return Err(alloc::format!("unexpected ActionType size {}", element));
        }
        Ok(Api {
            activity,
            activity_client_presenter: field(activity, "_battleClientPresenter")?,
            activity_input_presenter: field(activity, "_battleInputPresenter")?,
            activity_view_model: field(activity, "_battleViewModel")?,
            create_prepare_list: method(activity, "CreatePrepareFieldCardList", &[""])?,
            presenter_client: field(client_presenter, "_battleClient")?,
            pvp_client,
            client_app_player: field(pvp_client, "_appPlayerId")?,
            client_game_state: method_in(pvp_client, "get_GameState", 0)?,
            do_auto: method(input, "DoAutoActionsAsync", &["", ""])?,
            action_unit,
            action_unit_ctor: method(action_unit, ".ctor", &["", "", ""])?,
            iaction: class("Lettuce.BattleEngine.Action.IAction")?,
            convert_hidden: method(converter, "Convert", &["Lettuce.BattleEngine.HiddenGame", "System.Boolean"])?,
            convert_game: method(converter, "Convert", &["Lettuce.BattleEngine.Schema.Game", "System.Boolean"])?,
            convert_action: method(converter, "Convert", &["Lettuce.BattleEngine.Schema.Action"])?,
            to_byte_array: method(extensions, "ToByteArray", &["Google.Protobuf.IMessage"])?,
            merge_from: method(extensions, "MergeFrom", &["Google.Protobuf.IMessage", "System.Byte[]"])?,
            byte: class("System.Byte")?,
            game_proto,
            game_proto_ctor: method(game_proto, ".ctor", &[])?,
            action_proto,
            action_proto_ctor: method(action_proto, ".ctor", &[])?,
            game_origin: method(game, "get_Origin", &[])?,
            game_store: method(game, "get_Store", &[])?,
            game_context,
            game_context_ctor: method(game_context, ".ctor", &["", "Lettuce.BattleEngine.Origin.Origin", "Lettuce.BattleEngine.Store.Store"])?,
            create_interpreter: method(ml_ai, "CreateInterpreter", &["System.Byte[]", "", ""])?,
            interpreter: class("Lettuce.BattleAI.ML.SafeInterpreter")?,
            session,
            session_ctor: method(session, ".ctor", &[""])?,
            determine: method(session, "DetermineAction", &["", "", "", "", "", "", "", "", "", "", ""])?,
            engine_do: method(class("Lettuce.BattleEngine.BattleEngine")?, "DoAction", &["", "", ""])?,
            extractor,
            extractor_ctor: method(extractor, ".ctor", &[""])?,
            simple,
            random,
            random_ctor: method(random, ".ctor", &[""])?,
            params,
            params_ctor: method(params, ".ctor", &[])?,
            setters,
            action_type,
            flip_coin: enum_value(action_type, "FlipCoin")?,
            prepare_types: [enum_value(action_type, "PrepareActiveField")?, enum_value(action_type, "PrepareBenchField")?],
            expected,
            expected_ctor,
            expected_size: il2cpp::value_size(il2cpp::return_class(get_expected)),
            model_path,
            model_path_offset: field(path_class, "<Path>k__BackingField")? - OBJECT_HEADER,
            resource_service,
            resolve_raw: method(resource_service, "ResolveRawDataAddress", &["System.String"])?,
            read_all_bytes: method(file, "ReadAllBytes", &["System.String"])?,
            write_all_bytes: method(file, "WriteAllBytes", &["System.String", "System.Byte[]"])?,
            convert_hint: method(converter, "Convert", &["Lettuce.BattleEngine.IActionHint"])?,
            determine_async,
            facade,
            get_expected,
            create_hint: il2cpp::method_ending(facade, "IActionDispatcher.CreateHint", 3).ok_or("missing CreateHint")?,
            validate: il2cpp::method_ending(facade, "IActionValidator.Validate", 2).ok_or("missing Validate")?,
            playable: method(class("Lettuce.BattleEngine.ActionValidationResult")?, "Playable", &[])?,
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

/// The battle AI, built once per master data context.
struct Ai {
    data: Ptr,
    session: Ptr,
    history: Ptr,
    converter: Ptr,
    engine: Ptr,
    extractor: Ptr,
    random: Ptr,
    params: Ptr,
    timer: Ptr,
    frontend: Ptr,
    pins: Vec<GcHandle>,
}

pub struct Auto {
    pub api: Api,
    schema: Schema,
    model: Ptr,
    session: Ptr,
    ai: Option<Ai>,
    battle: Ptr,
    played: BTreeSet<u64>,
    /// The last request left alone, and why: logged once each.
    skipped: (u64, &'static str),
    studied: u32,
    seed: u64,
}

/// The effect-step override: while set, the battle engine's "what is
/// expected" and "what are the options" answers come from what the server
/// sent the player (see `hooks`).
pub struct Override {
    pub viewer: i32,
    pub expected: Vec<u8>,
    pub hints: Vec<(i32, Ptr)>,
}

impl Auto {
    pub fn new(api: Api, schema: Schema) -> Auto {
        Auto { api, schema, model: null_mut(), session: null_mut(), ai: None, battle: null_mut(), played: BTreeSet::new(), skipped: (u64::MAX, ""), studied: 0, seed: sys::now_ms() as u64 }
    }

    fn f(&self, kind: &str, name: &str) -> Result<u32> {
        self.schema.number(kind, name)
    }

    /// Answers the Auto button of a versus battle: decides and plays the
    /// move for the player's current request, if any.
    pub fn request(&mut self, activity: Ptr) -> Result<()> {
        let api = &self.api;
        if activity != self.battle {
            self.battle = activity;
            self.played.clear();
            // A new battle: the AI's memory of the last one must go.
            if let Some(old) = self.ai.take() {
                for pin in old.pins {
                    il2cpp::unpin(pin);
                }
            }
        }
        let presenter: Ptr = read(activity, api.activity_client_presenter);
        let client: Ptr = read(presenter, api.presenter_client);
        let state = il2cpp::invoke(api.client_game_state, client, &mut [])?;
        if state.is_null() {
            self.skip(0, "no game state yet");
            return Ok(());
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
        if viewer == 0 || !mine || self.played.contains(&req_id) {
            let why = if viewer == 0 {
                "the player is not in the match"
            } else if !mine {
                "the move expected is the opponent's"
            } else {
                "already played"
            };
            self.skip(req_id, why);
            return Ok(());
        }
        let started = sys::now_ms();

        if types.len() == 1 && types[0] == self.api.flip_coin {
            let action = self.simple_action(viewer, "flip_coin")?;
            self.play(activity, req_id, &[action])?;
            info!("request {}: coin flip", req_id);
            return Ok(());
        }

        // The full game the AI plays from.
        self.seed = self.seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
        let mut converter = HiddenToGame::new(&self.schema, Picker::new(self.seed));
        let game_bytes = converter.convert(&bytes)?;
        let invented = converter.invented;
        let (context, context_pin) = self.context_of(data, &game_bytes)?;
        let result = (|| -> Result<()> {
            self.ensure_ai(data)?;
            // The placement list, while the battle is being set up.
            let mut list: Ptr = null_mut();
            if types.iter().any(|t| self.api.prepare_types.contains(t)) {
                let mut view_model: Ptr = read(activity, self.api.activity_view_model);
                list = il2cpp::invoke(self.api.create_prepare_list, activity, &mut [arg(&mut view_model)])?;
            }
            let mut action = match self.decide(context, viewer as i32, list) {
                Ok(action) => action,
                Err(first) => {
                    // An effect step the player's view cannot replay: the
                    // effect's saved values, its current step among them,
                    // are hidden. Try each step, with the options the server
                    // sent the player.
                    let mut chosen = None;
                    let mut last = first.clone();
                    let mut tried = Vec::new();
                    for step in 0..MAX_EFFECT_STEPS {
                        let Some(step_bytes) = self.with_effect_step(&game_bytes, step)? else { break };
                        let (step_context, pin) = self.context_of(data, &step_bytes)?;
                        let ov = self.effect_override(state, viewer as i32, &types)?;
                        let result = crate::hooks::with_override(ov, || self.decide(step_context, viewer as i32, list));
                        il2cpp::unpin(pin);
                        match result {
                            Ok(action) => {
                                info!("request {}: effect step {}", req_id, step);
                                chosen = Some(action);
                                break;
                            }
                            Err(e) => {
                                tried.push(alloc::format!("step {}: {}", step, short_error(&e)));
                                last = e;
                            }
                        }
                    }
                    if chosen.is_none() {
                        // Kept for study: what the player saw and what the
                        // server offered, at most a few per game session.
                        warn!("request {}: no effect step worked ({}; first: {})", req_id, tried.join("; "), short_error(&first));
                        self.keep_for_study(req_id, &bytes, &game_bytes, state, &types);
                    }
                    chosen.ok_or(last)?
                }
            };
            // Set-up: every placement goes at once. Each choice joins the
            // placement list, like the game's own auto does, until the AI
            // says it is done.
            let mut setup = Vec::new();
            // The player's view only expects the Active Pokémon: each choice
            // is played on a copy of the game, so the AI then sees the Bench
            // Pokémon and the end of the set-up as the next moves.
            let mut later: Option<(Ptr, il2cpp::GcHandle)> = None;
            if !list.is_null() {
                later = Some(self.context_of(data, &game_bytes)?);
            }
            for _ in 0..8 {
                if list.is_null() {
                    break;
                }
                let k = il2cpp::object_class(action);
                let name = il2cpp::class_name(k);
                let (add, value) = if name.contains("PrepareActiveField") {
                    ("AddActiveFieldCard", "Active")
                } else if name.contains("PrepareBenchField") {
                    ("AddBenchFieldCard", "Bench")
                } else {
                    break;
                };
                setup.push(action);
                if let Some((copy, _)) = later {
                    self.apply(copy, action)?;
                }
                let card = (action as usize + field(k, value)?) as Ptr;
                list = il2cpp::invoke(method_in(il2cpp::object_class(list), add, 1)?, list, &mut [card])?;
                let step_context = later.map_or(context, |(c, _)| c);
                match self.decide(step_context, viewer as i32, list) {
                    Ok(next) => action = next,
                    Err(e) => {
                        // No choice left: the placements so far, then done.
                        warn!("request {}: set-up step {}: {}; ending the set-up", req_id, setup.len() + 1, e);
                        action = self.simple_action(viewer, "end_prepare_field")?;
                        break;
                    }
                }
            }
            if let Some((_, pin)) = later {
                il2cpp::unpin(pin);
            }
            setup.push(action);
            self.play(activity, req_id, &setup)?;
            info!(
                "request {}: {} in {} ms ({} guessed cards)",
                req_id,
                il2cpp::class_name(il2cpp::object_class(action)),
                sys::now_ms() - started,
                invented
            );
            Ok(())
        })();
        il2cpp::unpin(context_pin);
        result.map_err(|e| alloc::format!("request {} (types {:?}, {} guessed cards): {}", req_id, types, invented, e))
    }

    /// Notes, once, that the Auto button asked while there was no move of
    /// the player's to play: a battle that stops playing shows why.
    fn skip(&mut self, req_id: u64, why: &'static str) {
        if self.skipped != (req_id, why) {
            self.skipped = (req_id, why);
            info!("request {}: nothing to play ({})", req_id, why);
        }
    }

    fn decide(&self, context: Ptr, viewer: i32, list: Ptr) -> Result<Ptr> {
        let ai = self.ai.as_ref().ok_or("AI not ready")?;
        let mut viewer = viewer;
        // Each decision starts from an empty move in progress: a failed
        // attempt must not leave its half-made choices behind.
        let (class, ctor) = self.api.simple[ATOMIC_HISTORY];
        let atomic_history = il2cpp::new_object(class);
        let pin = il2cpp::pin(atomic_history);
        let result = il2cpp::invoke(ctor, atomic_history, &mut []).and_then(|_| {
            il2cpp::invoke(
                self.api.determine,
                ai.session,
                &mut [ai.history, atomic_history, ai.converter, ai.engine, context, arg(&mut viewer), ai.extractor, ai.random, ai.params, list, ai.timer],
            )
        });
        il2cpp::unpin(pin);
        let boxed = result?;
        let action: Ptr = read(boxed, OBJECT_HEADER);
        if action.is_null() {
            return Err(String::from("no action"));
        }
        Ok(action)
    }

    /// The expected action and the options of the current request, as the
    /// server sent them to the player.
    fn effect_override(&self, state: Ptr, viewer: i32, types: &[i32]) -> Result<Override> {
        let api = &self.api;
        let hints_dictionary = il2cpp::invoke(method_in(il2cpp::object_class(state), "get_Hints", 0)?, state, &mut [])?;
        let mut hints = Vec::new();
        if !hints_dictionary.is_null() {
            let get_item = il2cpp::method_ending(il2cpp::object_class(hints_dictionary), "get_Item", 1).ok_or("missing get_Item")?;
            for t in types {
                let mut key = *t;
                // A missing key throws, caught by the runtime: no option.
                if let Ok(hint) = il2cpp::invoke(get_item, hints_dictionary, &mut [arg(&mut key)]) {
                    if !hint.is_null() {
                        il2cpp::pin(hint);
                        hints.push((*t, hint));
                    }
                }
            }
        }
        let array = il2cpp::new_array(api.action_type, types.len());
        for (i, t) in types.iter().enumerate() {
            unsafe { il2cpp::write::<i32>(array, ARRAY_DATA + i * 4, *t) };
        }
        let boxed = il2cpp::new_object(api.expected);
        let mut player = viewer;
        let mut cause = vec![0u8; il2cpp::value_size(il2cpp::param_class(api.expected_ctor, 1)).max(16)];
        let mut keep = 0u8;
        il2cpp::invoke(api.expected_ctor, il2cpp::unbox(boxed), &mut [arg(&mut player), cause.as_mut_ptr() as Ptr, array, arg(&mut keep)])?;
        // Kept alive while the copy is in use; the few bytes per effect step
        // are not worth tracking.
        il2cpp::pin(boxed);
        il2cpp::pin(array);
        let size = api.expected_size;
        let expected = unsafe { core::slice::from_raw_parts(il2cpp::unbox(boxed) as *const u8, size).to_vec() };
        Ok(Override { viewer, expected, hints })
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

    /// An action without parameters, such as flipping a coin.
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

    /// Plays a move on a copy of the game.
    fn apply(&self, context: Ptr, action: Ptr) -> Result<()> {
        let ai = self.ai.as_ref().ok_or("AI not ready")?;
        il2cpp::invoke(self.api.engine_do, ai.engine, &mut [context, action, ai.frontend])?;
        Ok(())
    }

    /// The saved game with the current step of the effect being resolved
    /// set to `step`; None when no effect is being resolved.
    fn with_effect_step(&self, game_bytes: &[u8], step: i64) -> Result<Option<Vec<u8>>> {
        let game_store = self.f("Game", "store")?;
        let logic_store = self.f("Store", "logic_store")?;
        let common = self.f("LogicState", "logic_common")?;
        let values = self.f("LogicState_Common", "values")?;
        let parameter = [
            bytes(self.f("LogicState_CommonParameter", "key")?, b"#step".to_vec()),
            int(self.f("LogicState_CommonParameter", "type")?, LONG_PARAMETER),
            int(self.f("LogicState_CommonParameter", "long_value")?, step as u64),
            // The game's converter reads the energy value of every parameter.
            msg(self.f("LogicState_CommonParameter", "energy_set_value")?, &[]),
        ];
        let mut game = parse(game_bytes)?;
        let mut found = false;
        for g in game.iter_mut().filter(|x| x.n == game_store && x.wt == 2) {
            let mut store = parse(&g.data)?;
            for st in store.iter_mut().filter(|x| x.n == logic_store && x.wt == 2) {
                let mut logic = parse(&st.data)?;
                // The effect being resolved is the last state holding saved
                // values, resolving effects first, then attacks.
                for list in [self.f("LogicStore", "resolving_states")?, self.f("LogicStore", "attack_states")?] {
                    if found {
                        break;
                    }
                    let Some(state) = logic.iter_mut().filter(|x| x.n == list && x.wt == 2).rev().find(|x| {
                        parse(&x.data).map(|f| f.iter().any(|y| y.n == common)).unwrap_or(false)
                    }) else {
                        continue;
                    };
                    let mut fields = parse(&state.data)?;
                    for c in fields.iter_mut().filter(|y| y.n == common) {
                        let mut saved: Vec<Field> = parse(&c.data)?.into_iter().filter(|v| v.n != values).collect();
                        saved.push(msg(values, &parameter));
                        c.data = encode(&saved);
                    }
                    state.data = encode(&fields);
                    found = true;
                }
                st.data = encode(&logic);
            }
            g.data = encode(&store);
        }
        Ok(found.then(|| encode(&game)))
    }

    fn simple_action(&self, viewer: u64, name: &str) -> Result<Ptr> {
        let bytes = encode(&[
            msg(self.f("Action", "player_id")?, &[int(self.f("PlayerId", "value")?, viewer)]),
            msg(self.f("Action", name)?, &[]),
        ]);
        let api = &self.api;
        let proto = il2cpp::new_object(api.action_proto);
        il2cpp::invoke(api.action_proto_ctor, proto, &mut [])?;
        il2cpp::invoke(api.merge_from, null_mut(), &mut [proto, il2cpp::byte_array(api.byte, &bytes)])?;
        il2cpp::invoke(api.convert_action, null_mut(), &mut [proto])
    }

    /// Plays actions as the game's own auto mode does.
    fn play(&mut self, activity: Ptr, req_id: u64, actions: &[Ptr]) -> Result<()> {
        let api = &self.api;
        let input: Ptr = read(activity, api.activity_input_presenter);
        let array = il2cpp::new_array(api.iaction, actions.len());
        for (i, a) in actions.iter().enumerate() {
            il2cpp::set_array_object(array, i, *a);
        }
        let unit = il2cpp::new_object(api.action_unit);
        let mut id = req_id as i32;
        let mut no = 0u8;
        il2cpp::invoke(api.action_unit_ctor, il2cpp::unbox(unit), &mut [arg(&mut id), arg(&mut no), array])?;
        let mut token = [0u8; 16];
        il2cpp::invoke(api.do_auto, input, &mut [il2cpp::unbox(unit), token.as_mut_ptr() as Ptr])?;
        self.played.insert(req_id);
        Ok(())
    }

    fn ensure_ai(&mut self, data: Ptr) -> Result<()> {
        if self.ai.as_ref().is_some_and(|ai| ai.data == data) {
            return Ok(());
        }
        if self.session.is_null() {
            let started = sys::now_ms();
            self.load_model()?;
            let api = &self.api;
            let mut zero = 0i32;
            let mut one = 1i32;
            let interpreter = il2cpp::invoke(api.create_interpreter, null_mut(), &mut [self.model, arg(&mut zero), arg(&mut one)])?;
            il2cpp::pin(interpreter);
            let interpreters = il2cpp::new_array(api.interpreter, 1);
            il2cpp::set_array_object(interpreters, 0, interpreter);
            let session = il2cpp::new_object(api.session);
            il2cpp::invoke(api.session_ctor, session, &mut [interpreters])?;
            il2cpp::pin(session);
            self.session = session;
            info!("battle AI ready in {} ms", sys::now_ms() - started);
        }
        if let Some(old) = self.ai.take() {
            for pin in old.pins {
                il2cpp::unpin(pin);
            }
        }
        let api = &self.api;
        let mut pins = Vec::new();
        let mut keep = |object: Ptr| {
            pins.push(il2cpp::pin(object));
            object
        };
        let extractor = keep(il2cpp::new_object(api.extractor));
        let mut data_slot = data;
        il2cpp::invoke(api.extractor_ctor, extractor, &mut [arg(&mut data_slot)])?;
        let mut simple = Vec::new();
        for (k, ctor) in &api.simple {
            let object = keep(il2cpp::new_object(*k));
            il2cpp::invoke(*ctor, object, &mut [])?;
            simple.push(object);
        }
        let random = keep(il2cpp::new_object(api.random));
        let mut seed = self.seed;
        il2cpp::invoke(api.random_ctor, random, &mut [arg(&mut seed)])?;
        let params = keep(il2cpp::new_object(api.params));
        il2cpp::invoke(api.params_ctor, params, &mut [])?;
        for (setter, value) in &api.setters {
            let mut storage = [0u8; 8];
            match *value {
                Setting::F64(v) => storage = v.to_ne_bytes(),
                Setting::I32(v) => storage[..4].copy_from_slice(&v.to_ne_bytes()),
                Setting::Bool(v) => storage[0] = v as u8,
            }
            il2cpp::invoke(*setter, params, &mut [storage.as_mut_ptr() as Ptr])?;
        }
        self.ai = Some(Ai {
            data,
            session: self.session,
            converter: simple[0],
            engine: simple[1],
            history: simple[2],
            timer: simple[4],
            frontend: simple[5],
            extractor,
            random,
            params,
            pins,
        });
        Ok(())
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
    }

    /// The game's battle AI model, read like the solo battles read it.
    fn load_model(&mut self) -> Result<()> {
        if !self.model.is_null() {
            return Ok(());
        }
        let api = &self.api;
        let path = il2cpp::invoke(api.model_path, null_mut(), &mut [])?;
        let address: Ptr = read(il2cpp::unbox(path), api.model_path_offset);
        let service = resource_service(api.resource_service)?;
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
fn resource_service(interface: Ptr) -> Result<Ptr> {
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
        return Err(String::from("the game's resource service is unavailable"));
    }
    Ok(service)
}
