// Package battle runs local PvP: matchmaking shared by every device served
// by this process, the lettuce.battle_server Battle/Connect stream, and the
// link to the engine hosts that run the game's own battle engine on the
// devices (see native/android/mods/pvp).
package battle

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mode is the PvP mode a player asked for.
type Mode int

const (
	ModeCasualRandom Mode = iota + 1
	ModeCasualPrivate
	ModeRank
	ModeEvent
)

func (m Mode) String() string {
	switch m {
	case ModeCasualRandom:
		return "random"
	case ModeCasualPrivate:
		return "private"
	case ModeRank:
		return "ranked"
	case ModeEvent:
		return "event"
	}
	return "unknown"
}

// MatchStatus mirrors takasho.schema.lettuce_server.resource.pvp.MatchingStatus.
type MatchStatus int32

const (
	StatusUnspecified MatchStatus = 0
	StatusReady       MatchStatus = 1 // still waiting for an opponent
	StatusEstablished MatchStatus = 2
	StatusExpired     MatchStatus = 3
)

// Result mirrors takasho.schema.lettuce_server.resource.pvp.PvPResult.
type Result int32

const (
	ResultDraw Result = 0
	ResultWin  Result = 1
	ResultLose Result = 2
)

// Battle result states, as lettuce.battle_engine.schema.BattleResultState.
const (
	stateCompleted    byte = 1
	stateOutOfTime    byte = 2
	stateForceEnd     byte = 3
	stateDisconnected byte = 4
)

// Deck is the engine setup of one player's deck.
type Deck struct {
	Name                        string
	CaseType, PublicSetting     int32
	DisplayOrder                int64
	MainCards                   map[string]int32
	Cards                       []string
	Energies                    []int32
	ShieldID, PlayMatID, CoinID string
	MyDeckID                    int64
	RentalDeckID                string
}

// Player is what matchmaking knows about a participant.
type Player struct {
	PlayerID  string
	Nickname  string
	IconID    string
	MessageID string
	Level     uint64
	EmblemIDs []string
	Stance    int32
	// MainRank and SubRank are the ranked season rank shown to the opponent.
	MainRank, SubRank int32
	// Serial is the device the player plays on; its engine host is
	// preferred to run the battle.
	Serial string
	Deck   Deck
}

// Bot is a ranked opponent played by the client itself.
type Bot struct {
	BotID, DeckID string
}

// Options tune matchmaking and battles.
type Options struct {
	Timers          Timers
	BotsEnabled     bool
	BotDelay        time.Duration
	TicketIdle      time.Duration
	TicketLifetime  time.Duration
	JoinTimeout     time.Duration
	DisconnectGrace time.Duration
	PollInterval    time.Duration
	// PickBot chooses a ranked bot for a player; nil disables bots.
	PickBot func(Player) (Bot, bool)
}

// DefaultOptions are used until the panel configures the hub.
func DefaultOptions() Options {
	return Options{
		Timers:          DefaultTimers,
		BotsEnabled:     true,
		BotDelay:        15 * time.Second,
		TicketIdle:      30 * time.Second,
		TicketLifetime:  10 * time.Minute,
		JoinTimeout:     90 * time.Second,
		DisconnectGrace: 45 * time.Second,
		PollInterval:    time.Second,
	}
}

var (
	ErrNoMatch      = errors.New("no established battle for this player")
	ErrNoEngine     = errors.New("neither player's game can host the battle")
	ErrUnknownToken = errors.New("unknown battle token")
	ErrNotFinished  = errors.New("the battle is not finished yet")
)

type ticket struct {
	player   Player
	mode     Mode
	key      string
	created  time.Time
	lastPoll time.Time
	seat     *Seat
	expired  bool
}

// Outcome is how a battle ended.
type Outcome struct {
	State    byte
	Winner   int // battle player 1 or 2; 0 for a draw
	Conceded int
	Record   []byte
	Reason   string
}

// Seat is one player's place in a battle.
type Seat struct {
	battle          *Battle
	index           int // 0 or 1; the engine's battle player id is index+1
	Player          Player
	authToken       string
	finishToken     string
	started         bool // StartBattle was called
	connected       bool
	ready           bool
	gameStarted     bool
	initialSnapshot *engineEvent // Cursor zero precedes the engine's opening progress.
	replayBase      uint32       // Cursor immediately before the retained progress messages.
	replay          []progressFrame
	joinedOnce      bool
	stream          *streamConn
	pending         [][]byte // progress held until GameStart
	reported        bool     // FinishBattle was called
	disconnect      *time.Timer
}

// Battle is one established match.
type Battle struct {
	ID        string
	Mode      Mode
	Key       string
	Seats     [2]*Seat
	Bot       *Bot
	engine    string // serial of the hosting device
	created   time.Time
	running   bool
	finished  bool
	outcome   Outcome
	remaining *RemainingTime
	joinTimer *time.Timer
}

// Opponent returns the other seat, or nil against a bot.
func (s *Seat) Opponent() *Seat {
	other := s.battle.Seats[1-s.index]
	return other
}

// Hub is the process-wide PvP registry.
type Hub struct {
	mu        sync.Mutex
	logger    *slog.Logger
	options   Options
	now       func() time.Time
	tickets   map[string]*ticket // by player ID
	battles   map[string]*Battle
	tokens    map[string]*Seat // auth tokens
	finishes  map[string]*Seat // finish tokens
	engines   map[string]*engineConn
	listeners map[string]*engineListener
	history   []HistoryEntry
	// settingsPath is where SaveSettings persists the panel's choices.
	settingsPath string
}

var (
	defaultHub     *Hub
	defaultHubOnce sync.Once
)

// Default returns the hub shared by every game server in this process.
func Default() *Hub {
	defaultHubOnce.Do(func() { defaultHub = NewHub(slog.Default(), DefaultOptions()) })
	return defaultHub
}

func NewHub(logger *slog.Logger, options Options) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		logger:    logger,
		options:   options,
		now:       time.Now,
		tickets:   map[string]*ticket{},
		battles:   map[string]*Battle{},
		tokens:    map[string]*Seat{},
		finishes:  map[string]*Seat{},
		engines:   map[string]*engineConn{},
		listeners: map[string]*engineListener{},
	}
}

// SetLogger replaces the hub logger, e.g. with the panel's.
func (h *Hub) SetLogger(logger *slog.Logger) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if logger != nil {
		h.logger = logger
	}
}

// Configure updates options; running battles keep their timers.
func (h *Hub) Configure(update func(*Options)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	update(&h.options)
}

// Options returns a copy of the current options.
func (h *Hub) Options() Options {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.options
}

// PollInterval is the matching poll interval returned to clients.
func (h *Hub) PollInterval() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.options.PollInterval
}

func token(bytes int) string {
	buffer := make([]byte, bytes)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buffer)
}

func randomSeed() uint64 {
	var buffer [8]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		panic(err)
	}
	return binary.LittleEndian.Uint64(buffer[:])
}

// RequestMatching queues a player, replacing any previous request, and pairs
// them at once with a compatible waiting player.
func (h *Hub) RequestMatching(player Player, mode Mode, key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expireLocked()
	if previous := h.tickets[player.PlayerID]; previous != nil && previous.seat != nil && !previous.seat.battle.finished && !previous.seat.started {
		// An established but unstarted battle is abandoned by a new request.
		h.abandonLocked(previous.seat, "matching requested again")
	}
	now := h.now()
	request := &ticket{player: player, mode: mode, key: key, created: now, lastPoll: now}
	h.tickets[player.PlayerID] = request
	h.logger.Info("PvP matching requested", "player_id", player.PlayerID, "mode", mode.String(), "device", player.Serial)
	h.pairLocked(request)
}

func (h *Hub) pairLocked(request *ticket) {
	var candidates []*ticket
	for _, other := range h.tickets {
		if other == request || other.seat != nil || other.expired || other.mode != request.mode || other.key != request.key || other.player.PlayerID == request.player.PlayerID {
			continue
		}
		candidates = append(candidates, other)
	}
	if len(candidates) == 0 {
		return
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].created.Before(candidates[j].created) })
	first := candidates[0]
	// A practice opponent copies its opponent's deck and profile look: the
	// client fails to load a battle whose players have no icon.
	mirror := func(practice, model *Player) {
		if !strings.HasPrefix(practice.PlayerID, SparringPrefix) {
			return
		}
		practice.Deck, practice.IconID, practice.MessageID, practice.EmblemIDs, practice.Level = model.Deck, model.IconID, model.MessageID, model.EmblemIDs, model.Level
	}
	mirror(&first.player, &request.player)
	mirror(&request.player, &first.player)
	battle := h.newBattleLocked(request.mode, request.key, first.player, &request.player, nil)
	first.seat, request.seat = battle.Seats[0], battle.Seats[1]
	h.logger.Info("PvP match established", "battle_id", battle.ID, "mode", request.mode.String(), "player1", first.player.PlayerID, "player2", request.player.PlayerID)
}

func (h *Hub) newBattleLocked(mode Mode, key string, first Player, second *Player, bot *Bot) *Battle {
	battle := &Battle{ID: token(12), Mode: mode, Key: key, Bot: bot, created: h.now()}
	players := []Player{first}
	if second != nil {
		players = append(players, *second)
	}
	for index, player := range players {
		seat := &Seat{battle: battle, index: index, Player: player, authToken: token(24), finishToken: token(24)}
		battle.Seats[index] = seat
		h.tokens[seat.authToken] = seat
		h.finishes[seat.finishToken] = seat
	}
	h.battles[battle.ID] = battle
	return battle
}

// MatchingStatus reports a player's matching state and, in ranked mode, falls
// back to a bot once the player has waited long enough.
func (h *Hub) MatchingStatus(playerID string) MatchStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expireLocked()
	request := h.tickets[playerID]
	if request == nil {
		return StatusExpired
	}
	request.lastPoll = h.now()
	if request.seat != nil {
		return StatusEstablished
	}
	if request.expired {
		delete(h.tickets, playerID)
		return StatusExpired
	}
	if request.mode == ModeRank && h.options.BotsEnabled && h.options.PickBot != nil && h.now().Sub(request.created) >= h.options.BotDelay {
		if bot, ok := h.options.PickBot(request.player); ok {
			battle := h.newBattleLocked(ModeRank, request.key, request.player, nil, &bot)
			request.seat = battle.Seats[0]
			h.logger.Info("PvP ranked bot match", "battle_id", battle.ID, "player_id", playerID, "bot_deck", bot.DeckID)
			return StatusEstablished
		}
	}
	return StatusReady
}

// CancelMatching withdraws a player's request.
func (h *Hub) CancelMatching(playerID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	request := h.tickets[playerID]
	if request == nil {
		return
	}
	if request.seat != nil && !request.seat.started && !request.seat.battle.finished {
		h.abandonLocked(request.seat, "matching cancelled")
	}
	delete(h.tickets, playerID)
	h.logger.Info("PvP matching cancelled", "player_id", playerID)
}

// abandonLocked ends an established battle that never started: the other
// player is sent back to the queue.
func (h *Hub) abandonLocked(seat *Seat, reason string) {
	battle := seat.battle
	battle.finished = true
	battle.outcome = Outcome{State: stateForceEnd, Reason: reason}
	for _, other := range battle.Seats {
		if other == nil || other == seat {
			continue
		}
		if request := h.tickets[other.Player.PlayerID]; request != nil && request.seat == other {
			request.seat = nil
			request.created = h.now()
			h.pairLocked(request)
		}
	}
	h.forgetLocked(battle)
}

func (h *Hub) forgetLocked(battle *Battle) {
	for _, seat := range battle.Seats {
		if seat == nil {
			continue
		}
		delete(h.tokens, seat.authToken)
		if seat.disconnect != nil {
			seat.disconnect.Stop()
		}
	}
	if battle.joinTimer != nil {
		battle.joinTimer.Stop()
	}
}

func (h *Hub) expireLocked() {
	now := h.now()
	for playerID, request := range h.tickets {
		if request.seat != nil {
			continue
		}
		if now.Sub(request.lastPoll) > h.options.TicketIdle {
			delete(h.tickets, playerID)
			continue
		}
		if now.Sub(request.created) > h.options.TicketLifetime {
			request.expired = true
		}
	}
	// Forget finished battles once both players reported them, or after an hour.
	for id, battle := range h.battles {
		if !battle.finished {
			continue
		}
		reported := true
		for _, seat := range battle.Seats {
			if seat != nil && !seat.reported {
				reported = false
			}
		}
		if reported || now.Sub(battle.created) > time.Hour {
			for _, seat := range battle.Seats {
				if seat != nil {
					delete(h.finishes, seat.finishToken)
					if request := h.tickets[seat.Player.PlayerID]; request != nil && request.seat == seat {
						delete(h.tickets, seat.Player.PlayerID)
					}
				}
			}
			delete(h.battles, id)
		}
	}
}

// StartInfo is what StartBattle returns to a player.
type StartInfo struct {
	BattleID  string
	AuthToken string
	Self      Player
	Opponent  Player
	Bot       *Bot
	Mode      Mode
}

// StartBattle hands an established battle's credentials to a player.
func (h *Hub) StartBattle(playerID string) (StartInfo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	request := h.tickets[playerID]
	if request == nil || request.seat == nil || request.seat.battle.finished {
		return StartInfo{}, ErrNoMatch
	}
	seat := request.seat
	battle := seat.battle
	info := StartInfo{BattleID: battle.ID, AuthToken: seat.authToken, Self: seat.Player, Bot: battle.Bot, Mode: battle.Mode}
	if battle.Bot == nil {
		if h.engineForLocked(battle) == "" {
			return StartInfo{}, ErrNoEngine
		}
		info.Opponent = seat.Opponent().Player
		if battle.joinTimer == nil {
			id := battle.ID
			battle.joinTimer = time.AfterFunc(h.options.JoinTimeout, func() { h.joinTimeout(id) })
		}
	}
	seat.started = true
	return info, nil
}

// engineForLocked picks the engine host: the game of one of the players.
func (h *Hub) engineForLocked(battle *Battle) string {
	if battle.engine != "" {
		if engine := h.engines[battle.engine]; engine != nil && engine.ready {
			return battle.engine
		}
	}
	for _, seat := range battle.Seats {
		if seat == nil {
			continue
		}
		if engine := h.engines[seat.Player.Serial]; engine != nil && engine.ready {
			return seat.Player.Serial
		}
	}
	return ""
}

func (h *Hub) joinTimeout(battleID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	battle := h.battles[battleID]
	if battle == nil || battle.finished || battle.running {
		return
	}
	// Whoever never joined loses; nobody joining is a draw.
	winner := 0
	for _, seat := range battle.Seats {
		if seat.connected {
			winner = seat.index + 1
		}
	}
	h.finishLocked(battle, Outcome{State: stateDisconnected, Winner: winner, Reason: "opponent did not join"})
}

// FinishInfo is a player's view of a finished battle.
type FinishInfo struct {
	BattleID string
	Mode     Mode
	Key      string
	Result   Result
	Self     Player
	Opponent Player
	Bot      *Bot
	Outcome  Outcome
}

// Finish reports a battle's result to one of its players, identified by the
// finish token they received in BattleResult. A lose declaration ends an
// unfinished battle with this player as the loser. Bot battles take the
// client's own result.
func (h *Hub) Finish(playerID, finishToken string, loseDeclaration bool, botResult Result) (FinishInfo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	seat := h.finishes[finishToken]
	if seat == nil {
		// Bot battles and lose declarations may come without a token.
		if request := h.tickets[playerID]; request != nil && request.seat != nil && (finishToken == "" || request.seat.battle.Bot != nil || loseDeclaration) {
			seat = request.seat
		}
	}
	if seat != nil && seat.Player.PlayerID != playerID {
		return FinishInfo{}, ErrUnknownToken
	}
	if seat == nil {
		// The battle is gone (the server restarted or it was forgotten): close
		// it on the client's side instead of blocking it on an error.
		result := ResultDraw
		if loseDeclaration {
			result = ResultLose
		}
		h.logger.Info("PvP finish for an unknown battle", "player_id", playerID, "lose_declaration", loseDeclaration)
		return FinishInfo{Result: result, Self: Player{PlayerID: playerID}}, nil
	}
	battle := seat.battle
	if battle.Bot != nil && !battle.finished {
		winner := 0
		switch botResult {
		case ResultWin:
			winner = 1
		case ResultLose:
			winner = 2
		}
		if loseDeclaration {
			winner = 2
		}
		battle.finished = true
		battle.outcome = Outcome{State: stateCompleted, Winner: winner}
		h.recordLocked(battle)
	}
	if !battle.finished {
		if !loseDeclaration {
			return FinishInfo{}, ErrNotFinished
		}
		h.finishLocked(battle, Outcome{State: stateForceEnd, Winner: 2 - seat.index, Conceded: seat.index + 1, Reason: "lose declaration"})
	}
	seat.reported = true
	info := FinishInfo{BattleID: battle.ID, Mode: battle.Mode, Key: battle.Key, Self: seat.Player, Bot: battle.Bot, Outcome: battle.outcome}
	if opponent := seat.Opponent(); opponent != nil {
		info.Opponent = opponent.Player
	}
	switch battle.outcome.Winner {
	case 0:
		info.Result = ResultDraw
	case seat.index + 1:
		info.Result = ResultWin
	default:
		info.Result = ResultLose
	}
	if request := h.tickets[playerID]; request != nil && request.seat == seat {
		delete(h.tickets, playerID)
	}
	return info, nil
}

// finishLocked ends a battle, tells the connected players and closes it on
// its engine host.
func (h *Hub) finishLocked(battle *Battle, outcome Outcome) {
	if battle.finished {
		return
	}
	battle.finished = true
	battle.running = false
	battle.outcome = outcome
	if battle.joinTimer != nil {
		battle.joinTimer.Stop()
	}
	for _, seat := range battle.Seats {
		if seat == nil {
			continue
		}
		if seat.disconnect != nil {
			seat.disconnect.Stop()
		}
		winner := ""
		if outcome.Winner == 1 || outcome.Winner == 2 {
			winner = battle.Seats[outcome.Winner-1].Player.PlayerID
		}
		seat.send(battleResult(seat.finishToken, outcome.Record, winner))
		// The client closes the stream once it has shown the result; closing
		// it here first reads as a disconnection mid-game.
		if stream := seat.stream; stream != nil {
			time.AfterFunc(2*time.Minute, stream.close)
		}
	}
	if engine := h.engines[battle.engine]; engine != nil {
		engine.send(encodeClose(battle.ID))
	}
	h.logger.Info("PvP battle finished", "battle_id", battle.ID, "mode", battle.Mode.String(), "winner", outcome.Winner, "state", outcome.State, "reason", outcome.Reason)
	h.recordLocked(battle)
}

// HistoryEntry is one finished battle, for the panel.
type HistoryEntry struct {
	BattleID   string    `json:"battleId"`
	Mode       string    `json:"mode"`
	Players    []string  `json:"players"`
	Decks      []string  `json:"decks"`
	Winner     string    `json:"winner,omitempty"`
	Bot        bool      `json:"bot"`
	Reason     string    `json:"reason,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
}

func (h *Hub) recordLocked(battle *Battle) {
	entry := HistoryEntry{BattleID: battle.ID, Mode: battle.Mode.String(), Bot: battle.Bot != nil, Reason: battle.outcome.Reason, StartedAt: battle.created, FinishedAt: h.now()}
	for _, seat := range battle.Seats {
		if seat != nil {
			entry.Players = append(entry.Players, seat.Player.PlayerID)
			entry.Decks = append(entry.Decks, seat.Player.Deck.label())
		}
	}
	if battle.Bot != nil {
		entry.Players = append(entry.Players, "bot:"+battle.Bot.DeckID)
		entry.Decks = append(entry.Decks, battle.Bot.DeckID)
		if battle.outcome.Winner == 2 {
			entry.Winner = "bot:" + battle.Bot.DeckID
		}
	}
	if battle.outcome.Winner == 1 || (battle.outcome.Winner == 2 && battle.Bot == nil) {
		entry.Winner = battle.Seats[battle.outcome.Winner-1].Player.PlayerID
	}
	h.history = append(h.history, entry)
	if len(h.history) > 100 {
		h.history = h.history[len(h.history)-100:]
	}
}
