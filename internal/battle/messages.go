package battle

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// The battle stream (lettuce.battle_server.schema.Battle/Connect) carries
// ClientMessage and ServerMessage. Their game-state fields are battle-engine
// messages that the engine host already serializes, so they are composed and
// read here at the wire level instead of through generated code for the
// whole battle-engine schema.

type clientMessageKind int

const (
	clientUnknown clientMessageKind = iota
	clientJoin
	clientDebugJoin
	clientResume
	clientReady
	clientDoAction
)

type clientMessage struct {
	kind        clientMessageKind
	token       string // Join.jwt or Resume.token
	lastID      uint32 // Resume.last_game_progress_id
	actions     [][]byte
	requirement int32
}

// fields iterates over the top-level fields of a protobuf message.
func fields(data []byte, visit func(num protowire.Number, typ protowire.Type, value []byte, varint uint64) error) error {
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return protowire.ParseError(n)
		}
		data = data[n:]
		var value []byte
		var varint uint64
		switch typ {
		case protowire.VarintType:
			varint, n = protowire.ConsumeVarint(data)
		case protowire.BytesType:
			value, n = protowire.ConsumeBytes(data)
		case protowire.Fixed32Type:
			var v uint32
			v, n = protowire.ConsumeFixed32(data)
			varint = uint64(v)
		case protowire.Fixed64Type:
			varint, n = protowire.ConsumeFixed64(data)
		default:
			n = protowire.ConsumeFieldValue(num, typ, data)
		}
		if n < 0 {
			return protowire.ParseError(n)
		}
		data = data[n:]
		if err := visit(num, typ, value, varint); err != nil {
			return err
		}
	}
	return nil
}

func parseClientMessage(data []byte) (clientMessage, error) {
	var message clientMessage
	err := fields(data, func(num protowire.Number, typ protowire.Type, value []byte, _ uint64) error {
		if typ != protowire.BytesType {
			return nil
		}
		switch num {
		case 1: // login
			return fields(value, func(method protowire.Number, typ protowire.Type, body []byte, _ uint64) error {
				if typ != protowire.BytesType {
					return nil
				}
				switch method {
				case 1: // Join{jwt = 1}
					message.kind = clientJoin
					return fields(body, func(n protowire.Number, t protowire.Type, v []byte, _ uint64) error {
						if n == 1 && t == protowire.BytesType {
							message.token = string(v)
						}
						return nil
					})
				case 2: // DebugJoin{token = 1, ..., jwt = 7}
					message.kind = clientDebugJoin
					return fields(body, func(n protowire.Number, t protowire.Type, v []byte, _ uint64) error {
						if (n == 7 || (n == 1 && message.token == "")) && t == protowire.BytesType {
							message.token = string(v)
						}
						return nil
					})
				case 3: // Resume{token = 1, last_game_progress_id = 2 (fixed32)}
					message.kind = clientResume
					return fields(body, func(n protowire.Number, t protowire.Type, v []byte, x uint64) error {
						if n == 1 && t == protowire.BytesType {
							message.token = string(v)
						} else if n == 2 {
							message.lastID = uint32(x)
						}
						return nil
					})
				}
				return nil
			})
		case 2:
			message.kind = clientReady
		case 3: // DoAction{repeated Action actions = 1; int32 action_requirement_id = 2}
			message.kind = clientDoAction
			return fields(value, func(n protowire.Number, t protowire.Type, v []byte, x uint64) error {
				if n == 1 && t == protowire.BytesType {
					message.actions = append(message.actions, append([]byte(nil), v...))
				} else if n == 2 && t == protowire.VarintType {
					message.requirement = int32(x)
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return message, fmt.Errorf("invalid battle client message: %w", err)
	}
	return message, nil
}

// ServerMessage oneof field numbers.
const (
	serverLoginResult  = 1
	serverInitialData  = 2
	serverGameStart    = 3
	serverActionResult = 4
	serverGameProgress = 5
	serverBattleResult = 6
	serverDisconnected = 7
	serverReconnected  = 8
)

// Login result status codes.
const (
	loginOK                = 0
	loginAlreadyJoined     = 1
	loginInvalidatedBattle = 2
)

func appendBytes(b []byte, num protowire.Number, value []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, value)
}

func appendVarint(b []byte, num protowire.Number, value uint64) []byte {
	if value == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, value)
}

func appendFixed32(b []byte, num protowire.Number, value uint32) []byte {
	if value == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.Fixed32Type)
	return protowire.AppendFixed32(b, value)
}

func serverMessage(field protowire.Number, body []byte) []byte {
	return appendBytes(nil, field, body)
}

// duration encodes google.protobuf.Duration from 100 ns ticks.
func duration(ticks int64) []byte {
	if ticks < 0 {
		ticks = 0
	}
	seconds := ticks / 10_000_000
	nanos := (ticks % 10_000_000) * 100
	var b []byte
	b = appendVarint(b, 1, uint64(seconds))
	b = appendVarint(b, 2, uint64(nanos))
	return b
}

// remainingTime encodes lettuce.battle_server.schema.RemainingTime.
func remainingTime(t *RemainingTime) []byte {
	var b []byte
	b = appendBytes(b, 1, duration(t.Player1Total))
	b = appendBytes(b, 2, duration(t.Player1Action))
	b = appendBytes(b, 3, duration(t.Player2Total))
	b = appendBytes(b, 4, duration(t.Player2Action))
	return b
}

func loginResult(code uint64, resumeToken string) []byte {
	var b []byte
	b = appendVarint(b, 1, code)
	if resumeToken != "" {
		b = appendBytes(b, 2, []byte(resumeToken))
	}
	return serverMessage(serverLoginResult, b)
}

func initialData(event engineEvent, progresses [][]byte) []byte {
	var b []byte
	b = appendBytes(b, 1, event.hidden)
	if event.hasNext {
		b = appendBytes(b, 2, event.next)
	}
	for _, progress := range progresses {
		b = appendBytes(b, 3, progress)
	}
	if event.remaining != nil {
		b = appendBytes(b, 4, remainingTime(event.remaining))
	}
	for _, log := range event.items {
		b = appendBytes(b, 5, log)
	}
	b = appendFixed32(b, 6, event.progressID)
	return serverMessage(serverInitialData, b)
}

func gameStart(remaining *RemainingTime) []byte {
	var b []byte
	if remaining != nil {
		b = appendBytes(b, 4, remainingTime(remaining))
	}
	return serverMessage(serverGameStart, b)
}

func actionResult(status byte) []byte {
	return serverMessage(serverActionResult, appendVarint(nil, 1, uint64(status)))
}

func gameProgress(event engineEvent) []byte {
	var b []byte
	if event.hasNext {
		b = appendBytes(b, 1, event.next)
	}
	for _, progress := range event.items {
		b = appendBytes(b, 2, progress)
	}
	if event.remaining != nil {
		b = appendBytes(b, 3, remainingTime(event.remaining))
	}
	b = appendFixed32(b, 4, event.progressID)
	return serverMessage(serverGameProgress, b)
}

func battleResult(report string, record []byte, winnerAppPlayerID string) []byte {
	var b []byte
	b = appendBytes(b, 1, []byte(report))
	if len(record) > 0 {
		b = appendBytes(b, 2, record)
	}
	if winnerAppPlayerID != "" {
		b = appendBytes(b, 3, []byte(winnerAppPlayerID))
	}
	return serverMessage(serverBattleResult, b)
}

// connectionChange encodes Disconnected or Reconnected for a battle player (1 or 2).
func connectionChange(field protowire.Number, battlePlayerID int) []byte {
	playerID := appendVarint(nil, 1, uint64(battlePlayerID))
	return serverMessage(field, appendBytes(nil, 1, playerID))
}
