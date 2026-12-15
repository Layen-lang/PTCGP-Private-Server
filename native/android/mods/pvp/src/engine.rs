//! Battles hosted on this device with the game's own engine.
//!
//! For each battle the local server sends both decks and a seed. The host
//! builds the game with `GameBuilder`, wraps it in the game's
//! `LocalBattleServer` (the in-process battle server used for solo and
//! ranked-bot battles) and relays its per-player responses: hidden game
//! state, progress, action results and the final record. Every call here runs
//! on the game's main thread, like the game's own local battles.

use alloc::string::String;
use alloc::vec::Vec;
use core::ptr::null_mut;

use crate::il2cpp::{self, Method, Ptr};
use crate::net::{Connection, Event};
use crate::wire::{self, Reader, Writer};
use crate::call;

const ENGINE: &str = "Lettuce.BattleEngine.Core.Runtime";
const SCHEMA: &str = "Lettuce.BattleEngine.Serialization.Runtime";
const MASTER: &str = "Lettuce.BattleEngine.MasterData.Runtime";
const INTEGRATION: &str = "Lettuce.Infrastructure.BattleEngineIntegration";
const TICKS_PER_SECOND: i64 = 10_000_000;

struct Api {
    master_card_id: Ptr,
    master_card_id_ctor: Method,
    deck_builder: Ptr,
    deck_builder_ctor: Method,
    add_cards: Method,
    add_energy: Method,
    set_shield: Method,
    set_playmat: Method,
    set_coin: Method,
    build_deck: Method,
    game_builder: Ptr,
    game_builder_ctor: Method,
    player1: Method,
    player2: Method,
    add_player: Method,
    set_seed: Method,
    set_regulation: Method,
    build_game: Method,
    game_origin: Method,
    game_store: Method,
    game_context: Ptr,
    game_context_ctor: Method,
    game_context_store: usize,
    convert_game: Method,
    convert_store: Method,
    convert_action: Method,
    game_record: Ptr,
    game_record_ctor: Method,
    game_record_set_game: Method,
    time_rule: Ptr,
    time_rule_fields: [usize; 6],
    hub: Ptr,
    hub_ctor: Method,
    hub_receive: Method,
    hub_send: Method,
    battle_engine: Ptr,
    battle_engine_ctor: Method,
    server: Ptr,
    server_ctor: Method,
    server_run: Method,
    server_game: usize,
    server_record: Method,
    request: Ptr,
    request_ctor: Method,
    action_proto: Ptr,
    action_proto_ctor: Method,
    action_interface: Ptr,
    merge_from: Method,
    to_byte_array: Method,
    byte: Ptr,
    store_result: Method,
    result_state: Method,
    result_winner: Method,
    result_conceded: Method,
    player_id_value: Method,
    cancellation_source: Ptr,
    cancellation_ctor: Method,
    cancel: Method,
    data_context: Ptr,
}

macro_rules! need {
    ($value:expr, $what:expr) => {
        match $value {
            Some(value) => value,
            None => return Err(alloc::format!("missing {}", $what)),
        }
    };
}

fn class(assembly: &str, name: &str) -> Result<Ptr, String> {
    il2cpp::class(assembly, name).ok_or_else(|| alloc::format!("missing class {}", name))
}

fn method(klass: Ptr, name: &str, params: &[&str]) -> Result<Method, String> {
    il2cpp::method(klass, name, params).ok_or_else(|| alloc::format!("missing method {}.{}", il2cpp::class_name(klass), name))
}

fn field(klass: Ptr, name: &str) -> Result<usize, String> {
    il2cpp::field_offset(klass, name).ok_or_else(|| alloc::format!("missing field {}.{}", il2cpp::class_name(klass), name))
}

impl Api {
    fn resolve() -> Result<Api, String> {
        let master_card_id = class(ENGINE, "Lettuce.BattleEngine.Value.MasterCardId")?;
        let deck_builder = class(ENGINE, "Lettuce.BattleEngine.Utility.DeckBuilder")?;
        let game_builder = class(ENGINE, "Lettuce.BattleEngine.Utility.GameBuilder")?;
        let game = class(ENGINE, "Lettuce.BattleEngine.Game")?;
        let game_context = class(ENGINE, "Lettuce.BattleEngine.GameContext")?;
        let converter = class(SCHEMA, "Lettuce.BattleEngine.Serialization.Proto.ProtoConverter")?;
        let game_record = class(SCHEMA, "Lettuce.BattleEngine.Schema.GameRecord")?;
        let time_rule = class("Lettuce.Infrastructure.Impl.ActivityData", "Lettuce.Infrastructure.Impl.ActivityData.BattleTimeLimitRule")?;
        let hub = class(INTEGRATION, "Lettuce.Infrastructure.BattleEngineIntegration.LocalBattleMessageHub")?;
        let battle_engine = class(ENGINE, "Lettuce.BattleEngine.BattleEngine")?;
        let server = class(INTEGRATION, "Lettuce.Infrastructure.BattleEngineIntegration.LocalBattleServer")?;
        let request = class(INTEGRATION, "Lettuce.Infrastructure.BattleEngineIntegration.DoActionRequest")?;
        let action_proto = class(SCHEMA, "Lettuce.BattleEngine.Schema.Action")?;
        let action_interface = class(ENGINE, "Lettuce.BattleEngine.Action.IAction")?;
        let extensions = class("Google.Protobuf", "Google.Protobuf.MessageExtensions")?;
        let store_proto = class(SCHEMA, "Lettuce.BattleEngine.Schema.Store")?;
        let result_proto = class(SCHEMA, "Lettuce.BattleEngine.Schema.Result")?;
        let player_id_proto = class(SCHEMA, "Lettuce.BattleEngine.Schema.PlayerId")?;
        let cancellation_source = class("mscorlib", "System.Threading.CancellationTokenSource")?;
        let mut time_rule_fields = [0usize; 6];
        for (index, name) in ["PreparationTimeLimit", "PreparationTimeLimitClient", "TurnTimeLimit", "AfkPlayerTurnTimeLimit", "NonTurnActionLimit", "TotalTimeLimit"].iter().enumerate() {
            time_rule_fields[index] = field(time_rule, &alloc::format!("<{}>k__BackingField", name))?;
        }
        Ok(Api {
            master_card_id,
            master_card_id_ctor: method(master_card_id, ".ctor", &["System.String"])?,
            deck_builder,
            deck_builder_ctor: method(deck_builder, ".ctor", &["System.Boolean"])?,
            add_cards: method(deck_builder, "AddCards", &[""])?,
            add_energy: method(deck_builder, "AddEnergyType", &[""])?,
            set_shield: method(deck_builder, "SetDeckShield", &[""])?,
            set_playmat: method(deck_builder, "SetPlayMat", &[""])?,
            set_coin: method(deck_builder, "SetBattleCoin", &[""])?,
            build_deck: method(deck_builder, "Build", &[])?,
            game_builder,
            game_builder_ctor: method(game_builder, ".ctor", &[])?,
            player1: method(game_builder, "get_InternalPlayer1ForBuilder", &[])?,
            player2: method(game_builder, "get_InternalPlayer2ForBuilder", &[])?,
            add_player: method(game_builder, "AddPlayer", &["", "", ""])?,
            set_seed: method(game_builder, "SetRandomSeed", &[""])?,
            set_regulation: method(game_builder, "SetBattleRegulation", &[])?,
            build_game: method(game_builder, "Build", &[])?,
            game_origin: method(game, "get_Origin", &[])?,
            game_store: method(game, "get_Store", &[])?,
            game_context,
            game_context_ctor: method(game_context, ".ctor", &["", "Lettuce.BattleEngine.Origin.Origin", "Lettuce.BattleEngine.Store.Store"])?,
            game_context_store: field(game_context, "Store")? - il2cpp::OBJECT_HEADER,
            convert_game: method(converter, "Convert", &["Lettuce.BattleEngine.Game", "System.Boolean"])?,
            convert_store: method(converter, "Convert", &["Lettuce.BattleEngine.Store.Store"])?,
            convert_action: method(converter, "Convert", &["Lettuce.BattleEngine.Schema.Action"])?,
            game_record,
            game_record_ctor: method(game_record, ".ctor", &[])?,
            game_record_set_game: method(game_record, "set_Game", &[""])?,
            time_rule,
            time_rule_fields,
            hub,
            hub_ctor: method(hub, ".ctor", &[])?,
            hub_receive: method(hub, "Lettuce.Infrastructure.BattleEngineIntegration.ILocalBattleClientMessageHub.TryReceiveResponse", &[""])?,
            hub_send: method(hub, "Lettuce.Infrastructure.BattleEngineIntegration.ILocalBattleClientMessageHub.SendRequest", &[""])?,
            battle_engine,
            battle_engine_ctor: method(battle_engine, ".ctor", &[])?,
            server,
            server_ctor: need!(il2cpp::method_with_count(server, ".ctor", 6, &[]), "LocalBattleServer constructor"),
            server_run: method(server, "RunAsync", &[""])?,
            server_game: field(server, "<Game>k__BackingField")?,
            server_record: method(server, "get_GameRecord", &[])?,
            request,
            request_ctor: method(request, ".ctor", &["", "", "", ""])?,
            action_proto,
            action_proto_ctor: method(action_proto, ".ctor", &[])?,
            action_interface,
            merge_from: method(extensions, "MergeFrom", &["Google.Protobuf.IMessage", "System.Byte[]"])?,
            to_byte_array: method(extensions, "ToByteArray", &["Google.Protobuf.IMessage"])?,
            byte: class("mscorlib", "System.Byte")?,
            store_result: method(store_proto, "get_Result", &[])?,
            result_state: method(result_proto, "get_State", &[])?,
            result_winner: method(result_proto, "get_Winner", &[])?,
            result_conceded: method(result_proto, "get_ConcededPlayer", &[])?,
            player_id_value: method(player_id_proto, "get_Value", &[])?,
            cancellation_source,
            cancellation_ctor: method(cancellation_source, ".ctor", &[])?,
            cancel: method(cancellation_source, "Cancel", &[])?,
            data_context: null_mut(),
        })
    }

    /// The battle master data, taken from the game's own DataProvider.
    fn data_context(&mut self, locator: Ptr) -> Result<Ptr, String> {
        if !self.data_context.is_null() {
            return Ok(self.data_context);
        }
        if locator.is_null() {
            return Err(String::from("the game's service locator is not ready"));
        }
        let manager = class("Sharin.Portable.Foundation.Runtime", "Sharin.RuntimeTypeManager")?;
        let get = method(manager, "Get", &["System.Type"])?;
        let provider_interface = class("Lettuce.Infrastructure.DataProviding", "Lettuce.Infrastructure.DataProviding.IDataProvider")?;
        let runtime_type = il2cpp::invoke(get, null_mut(), &mut [il2cpp::type_object(provider_interface)])?;
        let id_offset = field(il2cpp::object_class(runtime_type), "Id")?;
        let mut type_id: i32 = unsafe { il2cpp::read(runtime_type, id_offset) };
        let get_service = method(il2cpp::object_class(locator), "GetService", &["Sharin.RuntimeTypeId"])?;
        let provider = il2cpp::invoke(get_service, locator, &mut [&mut type_id as *mut i32 as Ptr])?;
        if provider.is_null() {
            return Err(String::from("the game's data provider is unavailable"));
        }
        let muscle: Ptr = unsafe { il2cpp::read(provider, field(il2cpp::object_class(provider), "<MuscleContext>k__BackingField")?) };
        let master: Ptr = unsafe { il2cpp::read(muscle, field(il2cpp::object_class(muscle), "<Master>k__BackingField")?) };
        let database: Ptr = unsafe { il2cpp::read(master, field(il2cpp::object_class(master), "<Database>k__BackingField")?) };
        if database.is_null() {
            return Err(String::from("the game's master data is not loaded yet"));
        }
        let context_class = class(MASTER, "Lettuce.BattleEngine.MasterData.MuscleMasterDataContext")?;
        let activator_class = class(MASTER, "Lettuce.BattleEngine.MasterData.DataContext.DefaultLogicActivator")?;
        let activator = il2cpp::new_object(activator_class);
        il2cpp::invoke(method(activator_class, ".ctor", &[])?, activator, &mut [])?;
        let context = il2cpp::new_object(context_class);
        il2cpp::invoke(method(context_class, ".ctor", &["Lettuce.Dto.MasterData.MemoryDatabase", ""])?, context, &mut [database, activator])?;
        il2cpp::pin(context);
        self.data_context = context;
        Ok(context)
    }

    fn to_bytes(&self, message: Ptr) -> Vec<u8> {
        if message.is_null() {
            return Vec::new();
        }
        let array = unsafe { call!(self.to_byte_array, fn(Ptr) -> Ptr, message) };
        il2cpp::byte_array_data(array)
    }
}

pub struct PlayerSetup {
    pub app_player_id: String,
    pub energies: Vec<u8>,
    pub cards: Vec<String>,
    pub deck_shield: String,
    pub play_mat: String,
    pub battle_coin: String,
}

struct Battle {
    id: String,
    server: Ptr,
    hub: Ptr,
    cancellation: Ptr,
    pins: Vec<il2cpp::GcHandle>,
    finished: bool,
}

struct ResponseLayout {
    class: Ptr,
    kind: u8,
    target: usize,
    hidden: usize,
    next: usize,
    remaining: usize,
    logs: usize,
    progresses: usize,
    progress_id: usize,
    status: usize,
}

pub struct Host {
    connection: Connection,
    api: Option<Api>,
    api_error: Option<String>,
    battles: Vec<Battle>,
    layouts: Vec<ResponseLayout>,
    locator: LocatorWatch,
}

/// The game's service locator, as `RuntimeHelper._locator` holds it. The
/// game only writes that field: when the game restarts its services, the old
/// ones clearing it can land after the new ones set it, which leaves it empty
/// for the rest of the session. The last locator the game set is kept.
struct LocatorWatch {
    field: Ptr,
    seen: Ptr,
    kept: Ptr,
    pin: il2cpp::GcHandle,
}

impl LocatorWatch {
    fn new() -> LocatorWatch {
        let field = il2cpp::class("Lettuce.Infrastructure.Core", "Lettuce.Infrastructure.Core.RuntimeHelper")
            .map_or(null_mut(), |helper| il2cpp::static_field_info(helper, "_locator"));
        let mut watch = LocatorWatch { field, seen: null_mut(), kept: null_mut(), pin: 0 };
        watch.poll();
        if watch.kept.is_null() {
            info!("the game's service locator is empty at start");
        }
        watch
    }

    /// Called every frame, on the game's main thread.
    fn poll(&mut self) {
        if self.field.is_null() {
            return;
        }
        let value = il2cpp::static_value(self.field);
        if value == self.seen {
            return;
        }
        self.seen = value;
        if value.is_null() {
            info!("the game cleared its service locator{}", if self.kept.is_null() { "" } else { "; keeping the last one" });
            return;
        }
        info!("the game set its service locator");
        if self.pin != 0 {
            il2cpp::unpin(self.pin);
        }
        self.pin = il2cpp::pin(value);
        self.kept = value;
    }

    fn current(&mut self) -> Ptr {
        self.poll();
        if self.seen.is_null() { self.kept } else { self.seen }
    }
}

impl Host {
    pub fn new() -> Option<Host> {
        Some(Host {
            connection: Connection::new(),
            api: None,
            api_error: None,
            battles: Vec::new(),
            layouts: Vec::new(),
            locator: LocatorWatch::new(),
        })
    }

    pub fn tick(&mut self) {
        self.locator.poll();
        let mut events = Vec::new();
        let frames = self.connection.poll(&mut events);
        for event in events {
            match event {
                Event::Connected => self.hello(),
                Event::Disconnected => {
                    info!("engine link closed; ending {} battle(s)", self.battles.len());
                    let ids: Vec<String> = self.battles.iter().map(|battle| battle.id.clone()).collect();
                    for id in ids {
                        self.close(&id);
                    }
                }
            }
        }
        for frame in frames {
            self.handle(&frame);
        }
        self.drain();
        self.connection.flush_pending();
    }

    fn hello(&mut self) {
        info!("engine link connected");
        let mut frame = Writer::frame(wire::HELLO);
        frame.u32(wire::PROTOCOL_VERSION).str(env!("CARGO_PKG_VERSION"));
        self.connection.send(frame.finish());
    }

    fn api(&mut self) -> Result<&mut Api, String> {
        if self.api.is_none() && self.api_error.is_none() {
            match Api::resolve() {
                Ok(api) => self.api = Some(api),
                Err(error) => {
                    error!("engine API unavailable: {}", error);
                    self.api_error = Some(error);
                }
            }
        }
        match (&mut self.api, &self.api_error) {
            (Some(api), _) => Ok(api),
            (None, Some(error)) => Err(error.clone()),
            (None, None) => Err(String::from("engine API unavailable")),
        }
    }

    fn handle(&mut self, frame: &[u8]) {
        let Some((&kind, payload)) = frame.split_first() else { return };
        let mut reader = Reader::new(payload);
        match kind {
            wire::CREATE => {
                let Some(request) = read_create(&mut reader) else {
                    warn!("malformed create frame");
                    return;
                };
                let id = request.0.clone();
                match self.create(request) {
                    Ok(()) => self.created(&id, true, ""),
                    Err(error) => {
                        error!("cannot create battle {}: {}", id, error);
                        self.created(&id, false, &error);
                    }
                }
            }
            wire::ACTION => {
                let parsed = (|| Some((reader.str()?, reader.u8()?, reader.i32()?, reader.u8()?, reader.list()?)))();
                let Some((id, player, requirement, timeout, actions)) = parsed else {
                    warn!("malformed action frame");
                    return;
                };
                if let Err(error) = self.action(&id, player, requirement, timeout != 0, &actions) {
                    warn!("action rejected in {}: {}", id, error);
                    let mut frame = Writer::frame(wire::ACTION_RESULT);
                    frame.str(&id).u8(player).u8(1);
                    self.connection.send(frame.finish());
                }
            }
            wire::CLOSE => {
                if let Some(id) = reader.str() {
                    self.close(&id);
                }
            }
            wire::PING => {
                self.connection.send(Writer::frame(wire::PONG).finish());
            }
            _ => warn!("unknown frame kind {}", kind),
        }
    }

    fn created(&mut self, id: &str, ok: bool, message: &str) {
        let mut frame = Writer::frame(wire::CREATED);
        frame.str(id).u8(ok as u8).str(message);
        self.connection.send(frame.finish());
    }

    fn create(&mut self, (id, seed, timers, players): (String, u64, [u32; 6], [PlayerSetup; 2])) -> Result<(), String> {
        if self.battles.iter().any(|battle| battle.id == id) {
            return Err(String::from("battle already exists"));
        }
        let locator = self.locator.current();
        let api = self.api()?;
        let data = api.data_context(locator)?;
        let mut pins = Vec::new();
        unsafe {
            let builder = il2cpp::new_object(api.game_builder);
            il2cpp::invoke(api.game_builder_ctor, builder, &mut [])?;
            let player_ids = [call!(api.player1, fn() -> i32,), call!(api.player2, fn() -> i32,)];
            for (index, setup) in players.iter().enumerate() {
                let deck = build_deck(api, index == 0, setup)?;
                let mut player = player_ids[index];
                let app_id = il2cpp::new_string(&setup.app_player_id);
                il2cpp::invoke(api.add_player, builder, &mut [&mut player as *mut i32 as Ptr, deck, app_id])?;
            }
            let mut seed = seed;
            il2cpp::invoke(api.set_seed, builder, &mut [&mut seed as *mut u64 as Ptr])?;
            il2cpp::invoke(api.set_regulation, builder, &mut [])?;
            let game = il2cpp::invoke(api.build_game, builder, &mut [])?;
            pins.push(il2cpp::pin(game));

            // A boxed GameContext keeps its references visible to the GC.
            let context = il2cpp::new_object(api.game_context);
            pins.push(il2cpp::pin(context));
            let origin = call!(api.game_origin, fn(Ptr) -> Ptr, game);
            let store = call!(api.game_store, fn(Ptr) -> Ptr, game);
            call!(api.game_context_ctor, fn(Ptr, Ptr, Ptr, Ptr) -> (), il2cpp::unbox(context), data, origin, store);

            let mut keep_version = 0u8;
            let proto_game = il2cpp::invoke(api.convert_game, null_mut(), &mut [game, &mut keep_version as *mut u8 as Ptr])?;
            let record = il2cpp::new_object(api.game_record);
            il2cpp::invoke(api.game_record_ctor, record, &mut [])?;
            il2cpp::invoke(api.game_record_set_game, record, &mut [proto_game])?;
            pins.push(il2cpp::pin(record));

            let rule = il2cpp::new_object(api.time_rule);
            for (index, offset) in api.time_rule_fields.iter().enumerate() {
                il2cpp::write::<i64>(rule, *offset, timers[index] as i64 * TICKS_PER_SECOND);
            }
            pins.push(il2cpp::pin(rule));

            let hub = il2cpp::new_object(api.hub);
            il2cpp::invoke(api.hub_ctor, hub, &mut [])?;
            pins.push(il2cpp::pin(hub));
            let engine = il2cpp::new_object(api.battle_engine);
            il2cpp::invoke(api.battle_engine_ctor, engine, &mut [])?;
            pins.push(il2cpp::pin(engine));

            // Nullable<RemainingTime> without a value: the timers start full.
            let mut no_remaining_time = [0u64; 8];
            let server = il2cpp::new_object(api.server);
            pins.push(il2cpp::pin(server));
            il2cpp::invoke(api.server_ctor, server, &mut [hub, engine, il2cpp::unbox(context), record, rule, no_remaining_time.as_mut_ptr() as Ptr])?;

            let cancellation = il2cpp::new_object(api.cancellation_source);
            il2cpp::invoke(api.cancellation_ctor, cancellation, &mut [])?;
            pins.push(il2cpp::pin(cancellation));
            // CancellationToken wraps its source; RunAsync returns a UniTask we do not await.
            let mut token = cancellation;
            il2cpp::invoke(api.server_run, server, &mut [&mut token as *mut Ptr as Ptr])?;

            info!("battle {} started", id);
            self.battles.push(Battle { id, server, hub, cancellation, pins, finished: false });
        }
        Ok(())
    }

    fn action(&mut self, id: &str, player: u8, requirement: i32, timeout: bool, actions: &[&[u8]]) -> Result<(), String> {
        let Some(index) = self.battles.iter().position(|battle| battle.id == id) else {
            return Err(String::from("unknown battle"));
        };
        let hub = self.battles[index].hub;
        let api = self.api()?;
        let array = il2cpp::new_array(api.action_interface, actions.len());
        for (position, bytes) in actions.iter().enumerate() {
            let message = il2cpp::new_object(api.action_proto);
            il2cpp::invoke(api.action_proto_ctor, message, &mut [])?;
            let data = il2cpp::byte_array(api.byte, bytes);
            il2cpp::invoke(api.merge_from, null_mut(), &mut [message, data])?;
            let action = il2cpp::invoke(api.convert_action, null_mut(), &mut [message])?;
            il2cpp::set_array_object(array, position, action);
        }
        let request = il2cpp::new_object(api.request);
        let mut sender = player as i32;
        let mut requirement = requirement;
        let mut timeout = timeout as u8;
        il2cpp::invoke(api.request_ctor, request, &mut [&mut sender as *mut i32 as Ptr, array, &mut requirement as *mut i32 as Ptr, &mut timeout as *mut u8 as Ptr])?;
        il2cpp::invoke(api.hub_send, hub, &mut [request])?;
        Ok(())
    }

    fn close(&mut self, id: &str) {
        let Some(index) = self.battles.iter().position(|battle| battle.id == id) else { return };
        let battle = self.battles.remove(index);
        if let Some(api) = self.api.as_ref() {
            let _ = il2cpp::invoke(api.cancel, battle.cancellation, &mut []);
        }
        for pin in battle.pins {
            il2cpp::unpin(pin);
        }
        info!("battle {} closed", battle.id);
    }

    fn layout(&mut self, klass: Ptr) -> Option<usize> {
        if let Some(index) = self.layouts.iter().position(|layout| layout.class == klass) {
            return Some(index);
        }
        let name = il2cpp::class_name(klass);
        let offset = |field: &str| il2cpp::field_offset(klass, field).unwrap_or(usize::MAX);
        let kind = match name.as_str() {
            "InitialDataResponse" => wire::INITIAL,
            "ProgressResponse" => wire::PROGRESS,
            "ActionResponse" => wire::ACTION_RESULT,
            _ => {
                warn!("unknown battle response {}", name);
                return None;
            }
        };
        self.layouts.push(ResponseLayout {
            class: klass,
            kind,
            target: offset("<TargetPlayerId>k__BackingField"),
            hidden: offset("HiddenGame"),
            next: offset("NextActionInfo"),
            remaining: offset("RemainingTime"),
            logs: offset("BattleLogs"),
            progresses: offset("GameProgresses"),
            progress_id: offset("GameProgressId"),
            status: offset("Status"),
        });
        Some(self.layouts.len() - 1)
    }

    fn drain(&mut self) {
        if self.api.is_none() {
            return;
        }
        for index in 0..self.battles.len() {
            let mut progressed = false;
            loop {
                let (hub, receive) = (self.battles[index].hub, self.api.as_ref().unwrap().hub_receive);
                let mut response: Ptr = null_mut();
                let received = unsafe { call!(receive, fn(Ptr, *mut Ptr) -> bool, hub, &mut response) };
                if !received || response.is_null() {
                    break;
                }
                let Some(layout) = self.layout(il2cpp::object_class(response)) else { continue };
                let frame = self.encode(&self.battles[index].id, &self.layouts[layout], response);
                progressed |= self.layouts[layout].kind != wire::ACTION_RESULT;
                self.connection.send(frame);
            }
            if progressed && !self.battles[index].finished {
                self.check_finished(index);
            }
        }
    }

    fn encode(&self, id: &str, layout: &ResponseLayout, response: Ptr) -> Vec<u8> {
        let api = self.api.as_ref().unwrap();
        let mut frame = Writer::frame(layout.kind);
        unsafe {
            let target: i32 = il2cpp::read(response, layout.target);
            frame.str(id).u8(target as u8);
            if layout.kind == wire::ACTION_RESULT {
                frame.u8(il2cpp::read::<i32>(response, layout.status) as u8);
                return frame.finish();
            }
            frame.u32(il2cpp::read::<u32>(response, layout.progress_id));
            if layout.kind == wire::INITIAL {
                frame.bytes(&api.to_bytes(il2cpp::read(response, layout.hidden)));
            }
            let next: Ptr = il2cpp::read(response, layout.next);
            frame.u8(!next.is_null() as u8).bytes(&api.to_bytes(next));
            let list: Ptr = il2cpp::read(response, if layout.kind == wire::INITIAL { layout.logs } else { layout.progresses });
            let items: Vec<Vec<u8>> = (0..il2cpp::array_length(list)).map(|item| api.to_bytes(il2cpp::array_object(list, item))).collect();
            frame.list(&items);
            // Nullable<RemainingTime>: HasValue, then Player1 {Total, Action, flags} and Player2.
            let base = layout.remaining;
            let present = il2cpp::read::<u8>(response, base) != 0;
            frame.u8(present as u8);
            if present {
                for offset in [0x08usize, 0x10, 0x20, 0x28] {
                    frame.i64(il2cpp::read::<i64>(response, base + offset));
                }
            }
        }
        frame.finish()
    }

    fn check_finished(&mut self, index: usize) {
        let api = self.api.as_ref().unwrap();
        let battle = &self.battles[index];
        let outcome = (|| -> Result<Option<(i32, i32, i32)>, String> {
            let store: Ptr = unsafe { il2cpp::read(battle.server, api.server_game + api.game_context_store) };
            let proto_store = il2cpp::invoke(api.convert_store, null_mut(), &mut [store])?;
            let result = il2cpp::invoke(api.store_result, proto_store, &mut [])?;
            if result.is_null() {
                return Ok(None);
            }
            let state = unsafe { *(il2cpp::unbox(il2cpp::invoke(api.result_state, result, &mut [])?) as *const i32) };
            if state == 0 {
                return Ok(None);
            }
            let player = |getter: Method| -> Result<i32, String> {
                let id = il2cpp::invoke(getter, result, &mut [])?;
                if id.is_null() {
                    return Ok(0);
                }
                Ok(unsafe { *(il2cpp::unbox(il2cpp::invoke(api.player_id_value, id, &mut [])?) as *const i32) })
            };
            Ok(Some((state, player(api.result_winner)?, player(api.result_conceded)?)))
        })();
        match outcome {
            Ok(Some((state, winner, conceded))) => {
                let record = il2cpp::invoke(api.server_record, battle.server, &mut []).map(|record| api.to_bytes(record)).unwrap_or_default();
                let mut frame = Writer::frame(wire::FINISHED);
                frame.str(&battle.id).u8(state as u8).i32(winner).i32(conceded).bytes(&record);
                let id = battle.id.clone();
                self.battles[index].finished = true;
                self.connection.send(frame.finish());
                info!("battle {} finished: state {} winner {}", id, state, winner);
            }
            Ok(None) => {}
            Err(error) => warn!("cannot read the result of {}: {}", battle.id, error),
        }
    }
}

fn build_deck(api: &Api, is_player1: bool, setup: &PlayerSetup) -> Result<Ptr, String> {
    let cards = il2cpp::new_array(api.master_card_id, setup.cards.len());
    let element = il2cpp::element_size(api.master_card_id);
    for (index, card) in setup.cards.iter().enumerate() {
        // Value-type constructor: `this` is the element's storage.
        let slot = (cards as usize + il2cpp::ARRAY_DATA + index * element) as Ptr;
        unsafe { call!(api.master_card_id_ctor, fn(Ptr, Ptr) -> (), slot, il2cpp::new_string(card)) };
    }
    let builder = il2cpp::new_object(api.deck_builder);
    let mut first = is_player1 as u8;
    il2cpp::invoke(api.deck_builder_ctor, builder, &mut [&mut first as *mut u8 as Ptr])?;
    il2cpp::invoke(api.add_cards, builder, &mut [cards])?;
    for energy in &setup.energies {
        let mut value = *energy as i32;
        il2cpp::invoke(api.add_energy, builder, &mut [&mut value as *mut i32 as Ptr])?;
    }
    for (setter, value) in [(api.set_shield, &setup.deck_shield), (api.set_playmat, &setup.play_mat), (api.set_coin, &setup.battle_coin)] {
        if !value.is_empty() {
            il2cpp::invoke(setter, builder, &mut [il2cpp::new_string(value)])?;
        }
    }
    il2cpp::invoke(api.build_deck, builder, &mut [])
}

fn read_player(reader: &mut Reader) -> Option<PlayerSetup> {
    let app_player_id = reader.str()?;
    let energies = reader.bytes()?.to_vec();
    let cards = reader.list()?.iter().map(|card| core::str::from_utf8(card).map(String::from)).collect::<Result<Vec<_>, _>>().ok()?;
    Some(PlayerSetup { app_player_id, energies, cards, deck_shield: reader.str()?, play_mat: reader.str()?, battle_coin: reader.str()? })
}

fn read_create(reader: &mut Reader) -> Option<(String, u64, [u32; 6], [PlayerSetup; 2])> {
    let id = reader.str()?;
    let seed = reader.u64()?;
    let mut timers = [0u32; 6];
    for timer in timers.iter_mut() {
        *timer = reader.u32()?;
    }
    let first = read_player(reader)?;
    let second = read_player(reader)?;
    Some((id, seed, timers, [first, second]))
}
