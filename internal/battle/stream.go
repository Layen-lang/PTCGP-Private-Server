package battle

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ConnectMethod is the battle stream's gRPC path. The client's generated
// service uses the package "lettuce.battle_server" even though its messages
// live in "lettuce.battle_server.schema".
const ConnectMethod = "/lettuce.battle_server.Battle/Connect"

// IsBattlePath reports whether an HTTP/2 path belongs to the battle stream.
func IsBattlePath(path string) bool {
	return path == ConnectMethod || path == "/lettuce.battle_server.schema.Battle/Connect"
}

// rawCodec passes protobuf bytes through untouched: the battle stream is
// plain protobuf (not the Takasho packer) and is composed by messages.go.
type rawCodec struct{}

func (rawCodec) Name() string { return "proto" }

func (rawCodec) Marshal(v any) ([]byte, error) {
	switch value := v.(type) {
	case []byte:
		return value, nil
	case *[]byte:
		return *value, nil
	}
	return nil, fmt.Errorf("battle codec: unexpected %T", v)
}

func (rawCodec) Unmarshal(data []byte, v any) error {
	target, ok := v.(*[]byte)
	if !ok {
		return fmt.Errorf("battle codec: unexpected %T", v)
	}
	*target = append((*target)[:0], data...)
	return nil
}

// NewGRPCServer serves Battle/Connect for this hub.
func (h *Hub) NewGRPCServer() *grpc.Server {
	return grpc.NewServer(
		grpc.ForceServerCodec(rawCodec{}),
		grpc.MaxRecvMsgSize(16<<20),
		grpc.MaxSendMsgSize(16<<20),
		grpc.UnknownServiceHandler(h.serveStream),
	)
}

// streamConn writes server messages to one client stream in order.
type streamConn struct {
	outbox chan []byte
	done   chan struct{}
	once   sync.Once
}

type progressFrame struct {
	id      uint32
	message []byte
}

// Keep a bounded, player-specific replay window. Each frame can contain
// private game state and must only be sent back to its original seat.
func (s *Seat) rememberProgress(id uint32, message []byte) {
	const limit = 128
	if len(s.replay) == limit {
		s.replayBase = s.replay[0].id
		s.replay[0] = progressFrame{}
		s.replay = s.replay[1:]
	}
	s.replay = append(s.replay, progressFrame{id, message})
}

func (s *Seat) afterProgress(id uint32) ([]progressFrame, bool) {
	if id == s.replayBase {
		return s.replay, true
	}
	for i, frame := range s.replay {
		if frame.id == id {
			return s.replay[i+1:], true
		}
	}
	return nil, false
}

func newStreamConn() *streamConn {
	return &streamConn{outbox: make(chan []byte, 512), done: make(chan struct{})}
}

func (c *streamConn) close() { c.once.Do(func() { close(c.done) }) }

func (s *Seat) send(message []byte) {
	if s.stream == nil {
		return
	}
	select {
	case s.stream.outbox <- message:
	default:
		// A client that cannot keep up is disconnected rather than blocking the hub.
		s.stream.close()
	}
}

// closeStream ends the stream after the queued messages are written.
func (s *Seat) closeStream() {
	if s.stream != nil {
		select {
		case s.stream.outbox <- nil:
		default:
			s.stream.close()
		}
	}
}

func (h *Hub) serveStream(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	if !IsBattlePath(method) {
		return status.Error(codes.Unimplemented, "unknown battle method")
	}
	var first []byte
	if err := stream.RecvMsg(&first); err != nil {
		return err
	}
	login, err := parseClientMessage(first)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	authToken := login.token
	if authToken == "" {
		if md, ok := metadata.FromIncomingContext(stream.Context()); ok {
			for _, value := range md.Get("authorization") {
				authToken = strings.TrimSpace(strings.TrimPrefix(value, "Bearer "))
			}
		}
	}
	conn := newStreamConn()
	seat, code := h.join(authToken, login.kind, login.lastID, conn)
	if code != loginOK {
		h.logger.Info("PvP battle login refused", "code", code, "kind", login.kind)
		_ = stream.SendMsg(loginResult(uint64(code), ""))
		return nil
	}
	defer h.leave(seat, conn)

	writerDone := make(chan error, 1)
	go func() {
		for {
			select {
			case message := <-conn.outbox:
				if message == nil {
					writerDone <- nil
					return
				}
				if err := stream.SendMsg(message); err != nil {
					writerDone <- err
					return
				}
			case <-conn.done:
				writerDone <- nil
				return
			case <-stream.Context().Done():
				writerDone <- stream.Context().Err()
				return
			}
		}
	}()
	readerDone := make(chan error, 1)
	go func() {
		for {
			var data []byte
			if err := stream.RecvMsg(&data); err != nil {
				readerDone <- err
				return
			}
			message, err := parseClientMessage(data)
			if err != nil {
				h.logger.Warn("invalid PvP client message", "error", err)
				continue
			}
			h.handleClient(seat, conn, message)
		}
	}()
	select {
	case err := <-writerDone:
		return err
	case <-readerDone:
		// The client stopped sending; finish writing what is queued.
		select {
		case err := <-writerDone:
			return err
		case <-time.After(2 * time.Second):
			return nil
		}
	}
}

func (h *Hub) join(authToken string, kind clientMessageKind, lastID uint32, conn *streamConn) (*Seat, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	seat := h.tokens[authToken]
	if kind != clientJoin && kind != clientDebugJoin && kind != clientResume {
		return nil, loginInvalidatedBattle
	}
	if seat == nil || seat.battle.finished || seat.battle.Bot != nil {
		return nil, loginInvalidatedBattle
	}
	if seat.connected {
		return nil, loginAlreadyJoined
	}
	battle := seat.battle
	returning := seat.joinedOnce
	var missed []progressFrame
	if returning && battle.running {
		var ok bool
		missed, ok = seat.afterProgress(lastID)
		if kind != clientResume || !seat.gameStarted || !ok {
			return nil, loginInvalidatedBattle
		}
	} else if !returning && kind == clientResume {
		return nil, loginInvalidatedBattle
	}
	seat.connected = true
	seat.joinedOnce = true
	seat.stream = conn
	if seat.disconnect != nil {
		seat.disconnect.Stop()
		seat.disconnect = nil
	}
	seat.send(loginResult(loginOK, seat.authToken))
	for _, frame := range missed {
		seat.send(frame.message)
	}
	if returning {
		if opponent := seat.Opponent(); opponent != nil {
			opponent.send(connectionChange(serverReconnected, seat.index+1))
		}
	}
	h.logger.Info("PvP player joined the battle", "battle_id", battle.ID, "player_id", seat.Player.PlayerID, "kind", kind)
	if battle.Seats[0].connected && battle.Seats[1].connected {
		h.startEngineLocked(battle)
	}
	return seat, loginOK
}

func (h *Hub) handleClient(seat *Seat, conn *streamConn, message clientMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	battle := seat.battle
	if battle.finished || seat.stream != conn {
		return
	}
	switch message.kind {
	case clientReady:
		seat.ready = true
		if !battle.Seats[0].ready || !battle.Seats[1].ready {
			return
		}
		for _, each := range battle.Seats {
			if each.gameStarted {
				continue
			}
			each.gameStarted = true
			each.send(gameStart(battle.remaining))
			for _, pending := range each.pending {
				each.send(pending)
			}
			each.pending = nil
		}
	case clientDoAction:
		if engine := h.engines[battle.engine]; engine != nil && battle.running {
			engine.send(encodeAction(battle.ID, seat.index+1, message.requirement, false, message.actions))
		} else {
			seat.send(actionResult(1))
		}
	}
}

func (h *Hub) leave(seat *Seat, conn *streamConn) {
	conn.close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if seat.stream != conn {
		return
	}
	seat.stream = nil
	seat.connected = false
	battle := seat.battle
	if battle.finished {
		return
	}
	h.logger.Info("PvP player left the battle stream", "battle_id", battle.ID, "player_id", seat.Player.PlayerID)
	if opponent := seat.Opponent(); opponent != nil {
		opponent.send(connectionChange(serverDisconnected, seat.index+1))
	}
	id := battle.ID
	var timer *time.Timer
	timer = time.AfterFunc(h.options.DisconnectGrace, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		current := h.battles[id]
		if current == nil || current.finished || seat.connected || seat.disconnect != timer {
			return
		}
		h.finishLocked(current, Outcome{State: stateDisconnected, Winner: 2 - seat.index, Reason: "player disconnected"})
	})
	seat.disconnect = timer
}

// Status is a snapshot for the panel.
type Status struct {
	Engines []EngineStatus  `json:"engines"`
	Queue   []QueueEntry    `json:"queue"`
	Battles []BattleStatus  `json:"battles"`
	History []HistoryEntry  `json:"history"`
	Options OptionsSnapshot `json:"options"`
}

type QueueEntry struct {
	Deck     string    `json:"deck"`
	PlayerID string    `json:"playerId"`
	Nickname string    `json:"nickname"`
	Mode     string    `json:"mode"`
	Device   string    `json:"device"`
	Since    time.Time `json:"since"`
	Matched  bool      `json:"matched"`
}

func (d Deck) label() string {
	if d.Name != "" {
		return d.Name
	}
	if d.MyDeckID != 0 {
		return fmt.Sprintf("#%d", d.MyDeckID)
	}
	return d.RentalDeckID
}

type BattleStatus struct {
	BattleID string   `json:"battleId"`
	Mode     string   `json:"mode"`
	Players  []string `json:"players"`
	// PlayerIDs are the same players' accounts; a bot has none.
	PlayerIDs []string  `json:"playerIds"`
	Bot       bool      `json:"bot"`
	Engine    string    `json:"engine,omitempty"`
	Running   bool      `json:"running"`
	Since     time.Time `json:"since"`
}

type OptionsSnapshot struct {
	BotsEnabled     bool `json:"botsEnabled"`
	BotDelaySeconds int  `json:"botDelaySeconds"`
}

// Status returns the hub state for the panel.
func (h *Hub) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expireLocked()
	result := Status{History: append([]HistoryEntry(nil), h.history...), Options: OptionsSnapshot{BotsEnabled: h.options.BotsEnabled, BotDelaySeconds: int(h.options.BotDelay / time.Second)}}
	for serial, listener := range h.listeners {
		entry := EngineStatus{Serial: serial, Port: listener.port}
		if engine := h.engines[serial]; engine != nil {
			entry.Connected, entry.Version, entry.Since = engine.ready, engine.version, engine.since
		}
		for _, battle := range h.battles {
			if battle.engine == serial && battle.running && !battle.finished {
				entry.Battles++
			}
		}
		result.Engines = append(result.Engines, entry)
	}
	for _, request := range h.tickets {
		if request.expired || (request.seat != nil && request.seat.battle.finished) {
			continue
		}
		result.Queue = append(result.Queue, QueueEntry{PlayerID: request.player.PlayerID, Nickname: request.player.Nickname, Deck: request.player.Deck.label(), Mode: request.mode.String(), Device: request.player.Serial, Since: request.created, Matched: request.seat != nil})
	}
	for _, battle := range h.battles {
		if battle.finished {
			continue
		}
		entry := BattleStatus{BattleID: battle.ID, Mode: battle.Mode.String(), Bot: battle.Bot != nil, Engine: battle.engine, Running: battle.running, Since: battle.created}
		for _, seat := range battle.Seats {
			if seat != nil {
				entry.Players = append(entry.Players, seat.Player.Nickname)
				entry.PlayerIDs = append(entry.PlayerIDs, seat.Player.PlayerID)
			}
		}
		if battle.Bot != nil {
			entry.Running = battle.Seats[0].started
			entry.Players = append(entry.Players, battle.Bot.DeckID)
		}
		result.Battles = append(result.Battles, entry)
	}
	sort.Slice(result.Engines, func(i, j int) bool { return result.Engines[i].Serial < result.Engines[j].Serial })
	sort.Slice(result.Queue, func(i, j int) bool { return result.Queue[i].PlayerID < result.Queue[j].PlayerID })
	sort.Slice(result.Battles, func(i, j int) bool { return result.Battles[i].BattleID < result.Battles[j].BattleID })
	return result
}
