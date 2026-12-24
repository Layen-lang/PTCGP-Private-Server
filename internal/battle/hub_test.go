package battle

import (
	"bytes"
	"net"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func testHub(t *testing.T) (*Hub, *time.Time) {
	t.Helper()
	options := DefaultOptions()
	options.PickBot = func(Player) (Bot, bool) { return Bot{BotID: "BOT_DECK_00010", DeckID: "BOT_DECK_00010"}, true }
	hub := NewHub(nil, options)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	hub.now = func() time.Time { return now }
	return hub, &now
}

func testPlayer(id, serial string) Player {
	return Player{PlayerID: id, Nickname: id, Serial: serial, Deck: Deck{Cards: []string{"PK_10_000010_00"}, Energies: []int32{2}}}
}

// fakeEngine attaches a connected engine host to the hub and returns the
// frames the hub sends it.
func fakeEngine(t *testing.T, hub *Hub, serial string) <-chan []byte {
	t.Helper()
	server, client := net.Pipe()
	hub.mu.Lock()
	hub.engines[serial] = &engineConn{serial: serial, conn: server, ready: true}
	hub.mu.Unlock()
	frames := make(chan []byte, 16)
	go func() {
		for {
			kind, payload, err := readFrame(client)
			if err != nil {
				close(frames)
				return
			}
			frames <- append([]byte{kind}, payload...)
		}
	}()
	t.Cleanup(func() { server.Close(); client.Close() })
	return frames
}

func TestRandomMatchingPairsTwoPlayers(t *testing.T) {
	hub, _ := testHub(t)
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeCasualRandom, "")
	if got := hub.MatchingStatus("a"); got != StatusReady {
		t.Fatalf("first player status = %v, want ready", got)
	}
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeCasualRandom, "")
	for _, id := range []string{"a", "b"} {
		if got := hub.MatchingStatus(id); got != StatusEstablished {
			t.Fatalf("%s status = %v, want established", id, got)
		}
	}
}

// The panel shows the accounts of a battle; a bot has none.
func TestStatusNamesTheAccountsOfABattle(t *testing.T) {
	hub, now := testHub(t)
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeCasualRandom, "")
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeCasualRandom, "")
	battles := hub.Status().Battles
	if len(battles) != 1 || !slices.Equal(battles[0].PlayerIDs, []string{"a", "b"}) || len(battles[0].Players) != 2 {
		t.Fatalf("battles = %+v, want one between a and b", battles)
	}
	hub, now = testHub(t)
	hub.RequestMatching(testPlayer("c", "dev-c"), ModeRank, "")
	*now = now.Add(hub.options.BotDelay)
	hub.MatchingStatus("c")
	battles = hub.Status().Battles
	if len(battles) != 1 || !battles[0].Bot || !slices.Equal(battles[0].PlayerIDs, []string{"c"}) || len(battles[0].Players) != 2 {
		t.Fatalf("battles = %+v, want one between c and a bot", battles)
	}
}

func TestPrivateMatchingNeedsTheSamePassword(t *testing.T) {
	hub, _ := testHub(t)
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeCasualPrivate, "1234")
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeCasualPrivate, "9999")
	if got := hub.MatchingStatus("b"); got != StatusReady {
		t.Fatalf("different passwords matched: %v", got)
	}
	hub.RequestMatching(testPlayer("c", "dev-c"), ModeCasualPrivate, "1234")
	if got := hub.MatchingStatus("c"); got != StatusEstablished {
		t.Fatalf("same password did not match: %v", got)
	}
	if got := hub.MatchingStatus("a"); got != StatusEstablished {
		t.Fatalf("room owner not matched: %v", got)
	}
}

func TestRankedFallsBackToABot(t *testing.T) {
	hub, now := testHub(t)
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeRank, "")
	if got := hub.MatchingStatus("a"); got != StatusReady {
		t.Fatalf("status = %v, want ready before the bot delay", got)
	}
	*now = now.Add(hub.options.BotDelay)
	if got := hub.MatchingStatus("a"); got != StatusEstablished {
		t.Fatalf("status = %v, want a bot match", got)
	}
	info, err := hub.StartBattle("a")
	if err != nil {
		t.Fatal(err)
	}
	if info.Bot == nil || info.Bot.DeckID != "BOT_DECK_00010" {
		t.Fatalf("bot = %+v", info.Bot)
	}
	result, err := hub.Finish("a", "", false, ResultWin)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result != ResultWin || result.Bot == nil {
		t.Fatalf("finish = %+v", result)
	}
}

func TestStartBattleNeedsAnEngine(t *testing.T) {
	hub, _ := testHub(t)
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeCasualRandom, "")
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeCasualRandom, "")
	if _, err := hub.StartBattle("a"); err != ErrNoEngine {
		t.Fatalf("err = %v, want ErrNoEngine", err)
	}
}

func TestOnlyAPlayersDeviceHosts(t *testing.T) {
	hub, _ := testHub(t)
	fakeEngine(t, hub, "spectator")
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeEvent, "emblem")
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeEvent, "emblem")
	if _, err := hub.StartBattle("a"); err != ErrNoEngine {
		t.Fatalf("a third device hosted the battle: %v", err)
	}
	fakeEngine(t, hub, "dev-b")
	if _, err := hub.StartBattle("a"); err != nil {
		t.Fatalf("the second player's device should host: %v", err)
	}
}

// readMessage returns the next queued server message's oneof field.
func readMessage(t *testing.T, seat *Seat) (protowire.Number, []byte) {
	t.Helper()
	select {
	case message := <-seat.stream.outbox:
		if message == nil {
			return 0, nil
		}
		num, typ, n := protowire.ConsumeTag(message)
		if n < 0 || typ != protowire.BytesType {
			t.Fatalf("bad server message %x", message)
		}
		body, _ := protowire.ConsumeBytes(message[n:])
		return num, body
	case <-time.After(time.Second):
		t.Fatal("no server message")
	}
	return 0, nil
}

func TestBattleFlowWithAnEngine(t *testing.T) {
	hub, _ := testHub(t)
	frames := fakeEngine(t, hub, "dev-a")
	hub.RequestMatching(testPlayer("a", "dev-a"), ModeCasualRandom, "")
	hub.RequestMatching(testPlayer("b", "dev-b"), ModeCasualRandom, "")
	a, err := hub.StartBattle("a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := hub.StartBattle("b")
	if err != nil {
		t.Fatal(err)
	}
	seatA, code := hub.join(a.AuthToken, clientJoin, 0, newStreamConn())
	if code != loginOK {
		t.Fatalf("join a = %d", code)
	}
	if num, _ := readMessage(t, seatA); num != serverLoginResult {
		t.Fatalf("first message = %d, want login result", num)
	}
	seatB, _ := hub.join(b.AuthToken, clientJoin, 0, newStreamConn())
	readMessage(t, seatB)

	create := <-frames
	if create[0] != frameCreate || !bytes.Contains(create, []byte(a.BattleID)) {
		t.Fatalf("engine did not receive the battle: %x", create[:8])
	}

	remaining := &RemainingTime{Player1Total: 12000000000, Player1Action: 990000000, Player2Total: 12000000000, Player2Action: 990000000}
	hub.handleEngineEvent("dev-a", engineEvent{kind: frameInitial, battleID: a.BattleID, target: 1, hidden: []byte{1}, hasNext: true, next: []byte{2}, remaining: remaining})
	hub.handleEngineEvent("dev-a", engineEvent{kind: frameInitial, battleID: a.BattleID, target: 2, hidden: []byte{1}, remaining: remaining})
	hub.handleEngineEvent("dev-a", engineEvent{kind: frameProgress, battleID: a.BattleID, target: 1, progressID: 1, hasNext: true, next: []byte{3}, items: [][]byte{{9}}, remaining: remaining})
	hub.handleEngineEvent("dev-a", engineEvent{kind: frameProgress, battleID: a.BattleID, target: 2, progressID: 1, hasNext: true, next: []byte{4}, items: [][]byte{{8}}, remaining: remaining})
	for _, check := range []struct {
		seat           *Seat
		hint, progress byte
	}{{seatA, 3, 9}, {seatB, 4, 8}} {
		num, body := readMessage(t, check.seat)
		if num != serverInitialData {
			t.Fatalf("got %d, want initial data", num)
		}
		var hint, progress []byte
		var cursor uint64
		if err := fields(body, func(n protowire.Number, _ protowire.Type, value []byte, scalar uint64) error {
			switch n {
			case 2:
				hint = value
			case 3:
				progress = value
			case 6:
				cursor = scalar
			}
			return nil
		}); err != nil || !bytes.Equal(hint, []byte{check.hint}) || !bytes.Equal(progress, []byte{check.progress}) || cursor != 1 {
			t.Fatalf("opening hint=%x progress=%x cursor=%d err=%v", hint, progress, cursor, err)
		}
	}
	hub.handleEngineEvent("dev-a", engineEvent{kind: frameProgress, battleID: a.BattleID, target: 1, progressID: 3, items: [][]byte{{10}}})
	// Progress waits for both players to be ready.
	hub.handleClient(seatA, seatA.stream, clientMessage{kind: clientReady})
	select {
	case <-seatA.stream.outbox:
		t.Fatal("game started before both players were ready")
	default:
	}
	hub.handleClient(seatB, seatB.stream, clientMessage{kind: clientReady})
	if num, _ := readMessage(t, seatA); num != serverGameStart {
		t.Fatalf("a got %d, want game start", num)
	}
	if num, _ := readMessage(t, seatA); num != serverGameProgress {
		t.Fatalf("a got %d, want the held progress", num)
	}
	if num, _ := readMessage(t, seatB); num != serverGameStart {
		t.Fatalf("b got %d, want game start", num)
	}

	hub.handleClient(seatB, seatB.stream, clientMessage{kind: clientDoAction, requirement: 7, actions: [][]byte{{1, 2}}})
	action := <-frames
	if action[0] != frameAction {
		t.Fatalf("engine got %d, want an action", action[0])
	}

	hub.leave(seatA, seatA.stream)
	if num, _ := readMessage(t, seatB); num != serverDisconnected {
		t.Fatalf("opponent got %d, want disconnected", num)
	}
	missed := engineEvent{kind: frameProgress, battleID: a.BattleID, target: 1, progressID: 4, items: [][]byte{{12}}}
	hub.handleEngineEvent("dev-a", missed)
	if _, code := hub.join(a.AuthToken, clientResume, 2, newStreamConn()); code != loginInvalidatedBattle {
		t.Fatalf("accepted an unknown progress cursor: %d", code)
	}
	resumed, code := hub.join(a.AuthToken, clientResume, 3, newStreamConn())
	if code != loginOK || resumed != seatA {
		t.Fatalf("resume at delivered cursor: code %d", code)
	}
	if num, _ := readMessage(t, seatA); num != serverLoginResult {
		t.Fatalf("resumed client got %d before login result", num)
	}
	if replay := <-seatA.stream.outbox; !bytes.Equal(replay, gameProgress(missed)) {
		t.Fatal("resume did not deliver the missing progress")
	}
	if num, _ := readMessage(t, seatB); num != serverReconnected {
		t.Fatalf("opponent got %d, want reconnected", num)
	}

	hub.handleEngineEvent("dev-a", engineEvent{kind: frameFinished, battleID: a.BattleID, state: stateCompleted, winner: 2, record: []byte{5}})
	num, body := readMessage(t, seatA)
	if num != serverBattleResult {
		t.Fatalf("a got %d, want battle result", num)
	}
	var report, winner string
	_ = fields(body, func(n protowire.Number, _ protowire.Type, v []byte, _ uint64) error {
		switch n {
		case 1:
			report = string(v)
		case 3:
			winner = string(v)
		}
		return nil
	})
	if winner != "b" || report == "" {
		t.Fatalf("result winner %q report %q", winner, report)
	}
	finish, err := hub.Finish("a", report, false, ResultDraw)
	if err != nil {
		t.Fatal(err)
	}
	if finish.Result != ResultLose || finish.Opponent.PlayerID != "b" {
		t.Fatalf("a finish = %+v", finish)
	}
	if _, err := hub.Finish("b", report, false, ResultDraw); err != ErrUnknownToken {
		t.Fatalf("another player's token: err = %v", err)
	}
	if unknown, err := hub.Finish("a", "forgotten", true, ResultDraw); err != nil || unknown.Result != ResultLose {
		t.Fatalf("unknown battle with a lose declaration = %+v, %v", unknown, err)
	}
}

func TestClientMessagesParse(t *testing.T) {
	join := appendBytes(nil, 1, appendBytes(nil, 1, appendBytes(nil, 1, []byte("token"))))
	message, err := parseClientMessage(join)
	if err != nil || message.kind != clientJoin || message.token != "token" {
		t.Fatalf("join = %+v, %v", message, err)
	}
	action := appendBytes(nil, 3, appendVarint(appendBytes(appendBytes(nil, 1, []byte{1}), 1, []byte{2}), 2, 42))
	message, err = parseClientMessage(action)
	if err != nil || message.kind != clientDoAction || message.requirement != 42 || len(message.actions) != 2 {
		t.Fatalf("action = %+v, %v", message, err)
	}
	ready := appendBytes(nil, 2, nil)
	if message, _ := parseClientMessage(ready); message.kind != clientReady {
		t.Fatalf("ready = %+v", message)
	}
}

func TestEngineEventsRoundTrip(t *testing.T) {
	frame := newFrame(frameProgress).str("battle").u8(2).u32(3).u8(1).bytes([]byte{7}).list([][]byte{{1}, {2}}).u8(1)
	for _, v := range []int64{1, 2, 3, 4} {
		frame.u32(uint32(v)).u32(0)
	}
	data := frame.finish()
	kind, payload, err := readFrame(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	event, err := decodeEngineEvent(kind, payload)
	if err != nil {
		t.Fatal(err)
	}
	if event.battleID != "battle" || event.target != 2 || event.progressID != 3 || !event.hasNext || len(event.items) != 2 || event.remaining == nil || event.remaining.Player2Action != 4 {
		t.Fatalf("event = %+v", event)
	}
}
