package battle

import (
	"errors"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// SparringPrefix marks the player ID of a practice opponent.
const SparringPrefix = "sparring-"

// Spar queues a practice opponent for players who have a single device.
// It plays no cards: it joins the battle, declares itself ready and lets
// the engine take its turns when its timers run out. It copies the deck of
// the player it is paired with.
func (h *Hub) Spar(mode Mode, key string) (string, error) {
	if mode == ModeRank {
		return "", errors.New("ranked matches already offer bots")
	}
	id := SparringPrefix + token(4)
	h.RequestMatching(Player{PlayerID: id, Nickname: "Sparring", Level: 1}, mode, key)
	go h.runSparring(id)
	return id, nil
}

func (h *Hub) runSparring(id string) {
	deadline := time.Now().Add(10 * time.Minute)
	for {
		if time.Now().After(deadline) {
			h.CancelMatching(id)
			return
		}
		status := h.MatchingStatus(id)
		if status == StatusExpired {
			return
		}
		if status == StatusEstablished {
			break
		}
		time.Sleep(time.Second)
	}
	var info StartInfo
	var err error
	for attempt := 0; attempt < 60; attempt++ {
		if info, err = h.StartBattle(id); err == nil || !errors.Is(err, ErrNoEngine) {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		h.logger.Warn("sparring opponent could not start", "error", err)
		h.CancelMatching(id)
		return
	}
	conn := newStreamConn()
	seat, code := h.join(info.AuthToken, clientJoin, 0, conn)
	if code != loginOK {
		return
	}
	defer h.leave(seat, conn)
	for {
		select {
		case message := <-conn.outbox:
			if message == nil {
				return
			}
			num, _, n := protowire.ConsumeTag(message)
			if n < 0 {
				continue
			}
			switch num {
			case serverInitialData:
				h.handleClient(seat, conn, clientMessage{kind: clientReady})
			case serverBattleResult:
				body, _ := protowire.ConsumeBytes(message[n:])
				report := ""
				_ = fields(body, func(field protowire.Number, _ protowire.Type, value []byte, _ uint64) error {
					if field == 1 {
						report = string(value)
					}
					return nil
				})
				_, _ = h.Finish(id, report, false, ResultDraw)
				return
			}
		case <-conn.done:
			return
		case <-time.After(30 * time.Minute):
			return
		}
	}
}
