package control

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

// GameUpdate is the latest comparison of the device's game with the
// prepared data. The application asks to update when Available is set.
type GameUpdate struct {
	provision.Update
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked"`
}

// gameUpdateInterval spaces the background checks: the game only changes
// revision after a download in official mode.
const gameUpdateInterval = 30 * time.Second

type gameUpdates struct {
	mu      sync.Mutex
	last    *GameUpdate
	running bool
	wake    chan struct{}
}

// watchGameUpdates checks the device in the background while the device is
// idle, until the preparation is closed.
func (h *Handler) watchGameUpdates() {
	h.updates.wake = make(chan struct{}, 1)
	go func() {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
			case <-h.updates.wake:
			}
			h.preparationMu.Lock()
			closed := h.preparationClosed
			h.preparationMu.Unlock()
			if closed {
				return
			}
			h.checkGameUpdate()
			timer.Reset(gameUpdateInterval)
		}
	}()
}

func (h *Handler) checkGameUpdate() {
	if h.preparation == nil || h.currentOperation() != "" {
		return
	}
	state := h.preparation.Status()
	if state.Busy || !state.Ready && state.Phase != "blocked" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	update, err := provision.Check(ctx, h.preparation.Config())
	result := &GameUpdate{Update: update, Checked: time.Now()}
	if err != nil {
		result.Error = err.Error()
	}
	h.updates.mu.Lock()
	h.updates.last = result
	h.updates.mu.Unlock()
}

// ErrGameUpdate refuses Local mode while the game runs other data than the
// prepared one: the server would announce older revisions than the game's.
// The application recognizes it and asks to update instead.
var ErrGameUpdate = errors.New("game update detected: update the game data before enabling local mode")

func (h *Handler) pendingGameUpdate() error {
	if update := h.gameUpdate(); update != nil && update.Available && update.Kind != "first" {
		return ErrGameUpdate
	}
	return nil
}

// gameUpdate returns the latest check.
func (h *Handler) gameUpdate() *GameUpdate {
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	if h.updates.last == nil {
		return nil
	}
	copy := *h.updates.last
	return &copy
}

// forgetGameUpdate checks the device again soon, after a preparation changed
// the prepared revision.
func (h *Handler) forgetGameUpdate() {
	h.updates.mu.Lock()
	h.updates.last = nil
	h.updates.mu.Unlock()
	select {
	case h.updates.wake <- struct{}{}:
	default:
	}
}
