package gamemods

import (
	"encoding/json"
	"errors"
	"fmt"
)

// GameSpeed is the id of the modification that plays the whole game faster
// (game module nativemods.Speed). The module reads the speed from a system
// property of the device, so it changes while the game runs.
const GameSpeed = "gameSpeed"

// MaxGameSpeed bounds the speed: the engine takes a time scale up to 100,
// and battles have a x3 of their own on top of the chosen speed.
const MaxGameSpeed = 30

// GameSpeedSettings are the settings of the GameSpeed modification.
type GameSpeedSettings struct {
	Speed int `json:"speed"`
}

func normalizeGameSpeed(raw json.RawMessage) (json.RawMessage, error) {
	var s GameSpeedSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("invalid settings")
	}
	if s.Speed < 1 || s.Speed > MaxGameSpeed {
		return nil, fmt.Errorf("game speed: x1 to x%d", MaxGameSpeed)
	}
	return json.Marshal(s)
}

// GameSpeed is the speed the game of serial runs at in its mode (local, or
// official): 1 unless the applied settings change it.
func (s *Store) GameSpeed(serial string, local bool) int {
	applied := s.applied(serial)
	if applied == nil || !local {
		return 1
	}
	e := applied.Modifications[GameSpeed]
	var settings GameSpeedSettings
	if !e.Enabled || json.Unmarshal(e.Settings, &settings) != nil {
		return 1
	}
	return min(max(settings.Speed, 1), MaxGameSpeed)
}

// SetGameSpeed changes the speed of serial, where the modification is
// applied already: it needs no installation.
func (s *Store) SetGameSpeed(serial string, speed int) error {
	raw, err := json.Marshal(GameSpeedSettings{Speed: speed})
	if err != nil {
		return err
	}
	if raw, err = normalizeGameSpeed(raw); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.device(serial)
	if d.Applied == nil || !d.Applied.Modifications[GameSpeed].Enabled || !d.Settings.Modifications[GameSpeed].Enabled {
		return errors.New("install the game speed modification first")
	}
	// device returned copies: the stored state changes with setDevices.
	for _, settings := range []Settings{d.Settings, *d.Applied} {
		e := settings.Modifications[GameSpeed]
		e.Settings = raw
		settings.Modifications[GameSpeed] = e
	}
	return s.setDevices(map[string]deviceState{serial: d})
}
