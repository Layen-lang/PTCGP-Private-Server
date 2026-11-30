package battle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Settings are the PvP options the panel lets users change.
type Settings struct {
	BotsEnabled     bool `json:"botsEnabled"`
	BotDelaySeconds int  `json:"botDelaySeconds"`
}

const (
	minBotDelay = 3
	maxBotDelay = 120
)

// Validate checks the ranges the panel accepts.
func (s Settings) Validate() error {
	if s.BotDelaySeconds < minBotDelay || s.BotDelaySeconds > maxBotDelay {
		return fmt.Errorf("the bot delay must be between %d and %d seconds", minBotDelay, maxBotDelay)
	}
	return nil
}

// Settings returns the current PvP settings.
func (h *Hub) Settings() Settings {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Settings{BotsEnabled: h.options.BotsEnabled, BotDelaySeconds: int(h.options.BotDelay / time.Second)}
}

// LoadSettings applies the settings saved at path; a missing file keeps the defaults.
func (h *Hub) LoadSettings(path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.settingsPath = path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return fmt.Errorf("read PvP settings: %w", err)
	}
	if settings.Validate() != nil {
		return nil
	}
	h.applySettingsLocked(settings)
	return nil
}

// SaveSettings applies and persists new settings.
func (h *Hub) SaveSettings(settings Settings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	path := h.settingsPath
	if path == "" {
		h.applySettingsLocked(settings)
		return nil
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".next"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	h.applySettingsLocked(settings)
	return nil
}

func (h *Hub) applySettingsLocked(settings Settings) {
	h.options.BotsEnabled = settings.BotsEnabled
	h.options.BotDelay = time.Duration(settings.BotDelaySeconds) * time.Second
}
