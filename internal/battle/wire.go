package battle

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Engine link frames, mirrored in native/android/mods/pvp/src/wire.rs. Every frame is a
// little-endian u32 length (kind byte + payload), the kind, then the
// payload. Byte strings and text are u32-length prefixed; lists are a u32
// count followed by byte strings.
const (
	engineProtocolVersion = 1

	frameCreate       byte = 1
	frameAction       byte = 2
	frameClose        byte = 3
	framePing         byte = 4
	frameHello        byte = 10
	frameCreated      byte = 11
	frameInitial      byte = 12
	frameProgress     byte = 13
	frameActionResult byte = 14
	frameFinished     byte = 15
	framePong         byte = 17

	maxFrameSize = 16 << 20
)

type frameWriter struct{ buf []byte }

func newFrame(kind byte) *frameWriter {
	return &frameWriter{buf: append(make([]byte, 4, 256), kind)}
}

func (w *frameWriter) u8(v byte) *frameWriter { w.buf = append(w.buf, v); return w }
func (w *frameWriter) u32(v uint32) *frameWriter {
	w.buf = binary.LittleEndian.AppendUint32(w.buf, v)
	return w
}
func (w *frameWriter) i32(v int32) *frameWriter { return w.u32(uint32(v)) }
func (w *frameWriter) u64(v uint64) *frameWriter {
	w.buf = binary.LittleEndian.AppendUint64(w.buf, v)
	return w
}
func (w *frameWriter) bytes(v []byte) *frameWriter {
	w.u32(uint32(len(v)))
	w.buf = append(w.buf, v...)
	return w
}
func (w *frameWriter) str(v string) *frameWriter { return w.bytes([]byte(v)) }
func (w *frameWriter) list(values [][]byte) *frameWriter {
	w.u32(uint32(len(values)))
	for _, v := range values {
		w.bytes(v)
	}
	return w
}
func (w *frameWriter) strings(values []string) *frameWriter {
	w.u32(uint32(len(values)))
	for _, v := range values {
		w.str(v)
	}
	return w
}

func (w *frameWriter) finish() []byte {
	binary.LittleEndian.PutUint32(w.buf[:4], uint32(len(w.buf)-4))
	return w.buf
}

var errShortFrame = errors.New("engine frame is truncated")

type frameReader struct {
	data []byte
	err  error
}

func (r *frameReader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || n > len(r.data) {
		r.err = errShortFrame
		return nil
	}
	v := r.data[:n]
	r.data = r.data[n:]
	return v
}

func (r *frameReader) u8() byte {
	if v := r.take(1); v != nil {
		return v[0]
	}
	return 0
}

func (r *frameReader) u32() uint32 {
	if v := r.take(4); v != nil {
		return binary.LittleEndian.Uint32(v)
	}
	return 0
}

func (r *frameReader) i32() int32 { return int32(r.u32()) }

func (r *frameReader) i64() int64 {
	if v := r.take(8); v != nil {
		return int64(binary.LittleEndian.Uint64(v))
	}
	return 0
}

func (r *frameReader) bytes() []byte {
	n := r.u32()
	if r.err != nil {
		return nil
	}
	v := r.take(int(n))
	if v == nil {
		return nil
	}
	return append([]byte(nil), v...)
}

func (r *frameReader) str() string { return string(r.bytes()) }

func (r *frameReader) list() [][]byte {
	n := r.u32()
	if r.err != nil || n > 4096 {
		if r.err == nil {
			r.err = fmt.Errorf("engine frame list too long: %d", n)
		}
		return nil
	}
	items := make([][]byte, 0, n)
	for i := uint32(0); i < n; i++ {
		items = append(items, r.bytes())
	}
	return items
}

// readFrame returns the kind and payload of the next frame.
func readFrame(conn io.Reader) (byte, []byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size == 0 || size > maxFrameSize {
		return 0, nil, fmt.Errorf("invalid engine frame size %d", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return body[0], body[1:], nil
}

// RemainingTime holds the battle clocks in 100 ns ticks, as the engine reports them.
type RemainingTime struct {
	Player1Total, Player1Action, Player2Total, Player2Action int64
}

// engineEvent is one decoded engine-to-server frame.
type engineEvent struct {
	kind       byte
	battleID   string
	target     int
	ok         bool
	message    string
	progressID uint32
	hidden     []byte
	next       []byte
	hasNext    bool
	items      [][]byte
	remaining  *RemainingTime
	status     byte
	state      byte
	winner     int32
	conceded   int32
	record     []byte
	version    uint32
}

func decodeEngineEvent(kind byte, payload []byte) (engineEvent, error) {
	r := &frameReader{data: payload}
	event := engineEvent{kind: kind}
	switch kind {
	case frameHello:
		event.version = r.u32()
		event.message = r.str()
	case frameCreated:
		event.battleID = r.str()
		event.ok = r.u8() != 0
		event.message = r.str()
	case frameInitial, frameProgress:
		event.battleID = r.str()
		event.target = int(r.u8())
		event.progressID = r.u32()
		if kind == frameInitial {
			event.hidden = r.bytes()
		}
		event.hasNext = r.u8() != 0
		event.next = r.bytes()
		event.items = r.list()
		if r.u8() != 0 {
			event.remaining = &RemainingTime{r.i64(), r.i64(), r.i64(), r.i64()}
		}
	case frameActionResult:
		event.battleID = r.str()
		event.target = int(r.u8())
		event.status = r.u8()
	case frameFinished:
		event.battleID = r.str()
		event.state = r.u8()
		event.winner = r.i32()
		event.conceded = r.i32()
		event.record = r.bytes()
	case framePong:
	default:
		return event, fmt.Errorf("unknown engine frame kind %d", kind)
	}
	return event, r.err
}

// Timers are the battle time limits in seconds, in the engine's order.
type Timers struct {
	Preparation, PreparationClient, Turn, AfkTurn, NonTurnAction, Total uint32
}

// DefaultTimers matches PvpBattleRule BT_RU_MULTI_STANDARD.
var DefaultTimers = Timers{Preparation: 99, PreparationClient: 90, Turn: 90, AfkTurn: 30, NonTurnAction: 30, Total: 20 * 60}

func encodeCreate(battleID string, seed uint64, timers Timers, players [2]*Seat) []byte {
	w := newFrame(frameCreate).str(battleID).u64(seed)
	for _, v := range []uint32{timers.Preparation, timers.PreparationClient, timers.Turn, timers.AfkTurn, timers.NonTurnAction, timers.Total} {
		w.u32(v)
	}
	for _, seat := range players {
		deck := seat.Player.Deck
		energies := make([]byte, 0, len(deck.Energies))
		for _, energy := range deck.Energies {
			energies = append(energies, byte(energy))
		}
		w.str(seat.Player.PlayerID).bytes(energies).strings(deck.Cards).str(deck.ShieldID).str(deck.PlayMatID).str(deck.CoinID)
	}
	return w.finish()
}

func encodeAction(battleID string, player int, requirement int32, timeout bool, actions [][]byte) []byte {
	flag := byte(0)
	if timeout {
		flag = 1
	}
	return newFrame(frameAction).str(battleID).u8(byte(player)).i32(requirement).u8(flag).list(actions).finish()
}

func encodeClose(battleID string) []byte { return newFrame(frameClose).str(battleID).finish() }
