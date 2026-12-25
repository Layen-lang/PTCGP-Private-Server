package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamemods"
)

// SetGameMods sets the configuration whose game version the game
// modifications are built for. Configure it before serving requests, and
// again once data preparation completes.
func (h *Handler) SetGameMods(cfg configuration.Config) {
	h.adminMu.Lock()
	defer h.adminMu.Unlock()
	h.gameModsConfig = &cfg
}

func (h *Handler) gameModsSetup() (configuration.Config, *gamemods.Store, bool) {
	h.adminMu.RLock()
	defer h.adminMu.RUnlock()
	if h.gameModsConfig == nil {
		return configuration.Config{}, nil, false
	}
	cfg := *h.gameModsConfig
	return cfg, gamemods.ForConfig(cfg), true
}

// currentSerial is the device the panel shows.
func (h *Handler) currentSerial() string {
	if devices, ok := h.runner.(interface{ Routing() (string, string) }); ok {
		if serial, _ := devices.Routing(); serial != "" {
			return serial
		}
	}
	status, _ := h.cachedStatus()
	return status.Android.Serial
}

// gameMods serves the game modification endpoints:
//
//	GET  /api/control/game-mods          catalog, settings and status
//	PUT  /api/control/game-mods          {"modifications": {id: {"enabled", "official", "settings"}}}
//	POST /api/control/game-mods/apply    build and install on the current device
//	POST /api/control/game-mods/restore  restore the original game on it
//	POST /api/control/game-mods/speed    {"speed"}: change the installed game speed at once
//	POST /api/control/game-mods/models   {"path"}: import a battle AI model file of this PC
//	DELETE /api/control/game-mods/models/NAME  remove an imported model
func (h *Handler) gameMods(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg, store, ok := h.gameModsSetup()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Game modifications are unavailable."})
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/control/game-mods"), "/")
	switch {
	case r.Method == http.MethodGet && path == "":
		writeJSON(w, http.StatusOK, store.Status(r.Context(), cfg, h.currentSerial()))
	case r.Method == http.MethodPut && path == "":
		if !h.validateMutation(w, r) {
			return
		}
		var settings gamemods.Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&settings); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid game modification settings."})
			return
		}
		if err := store.SaveSettings(h.currentSerial(), settings); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, store.Status(r.Context(), cfg, h.currentSerial()))
	case r.Method == http.MethodPost && (path == "apply" || path == "restore"):
		if !h.validateMutation(w, r) {
			return
		}
		h.gameModsAction(w, r, cfg, store, path)
	case r.Method == http.MethodPost && path == "speed":
		if !h.validateMutation(w, r) {
			return
		}
		h.gameSpeed(w, r, cfg, store)
	case r.Method == http.MethodPost && path == "models":
		if !h.validateMutation(w, r) {
			return
		}
		var body struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil || body.Path == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Choose a model file."})
			return
		}
		if _, err := store.ImportModel(body.Path); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, store.Status(r.Context(), cfg, h.currentSerial()))
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "models/"):
		if !h.validateMutation(w, r) {
			return
		}
		name, err := url.PathUnescape(strings.TrimPrefix(path, "models/"))
		if err == nil {
			err = store.DeleteModel(name)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, store.Status(r.Context(), cfg, h.currentSerial()))
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found."})
	}
}

// errModsGameUpdate refuses to apply game modifications while the game runs
// other data than the prepared one. Like ErrGameUpdate, the application
// recognizes it and asks to update.
var errModsGameUpdate = errors.New("game update detected: update the game data before applying game mods")

// syncGameCode installs or removes the game code of the applied
// modifications: code modifications are game code rather than game files.
func (h *Handler) syncGameCode(ctx context.Context, serial string, local bool) error {
	devices, ok := h.runner.(interface {
		SyncGameCode(context.Context, string, bool) error
	})
	if !ok {
		return nil
	}
	if err := devices.SyncGameCode(ctx, serial, local); err != nil {
		return fmt.Errorf("game code not installed: %w", err)
	}
	return nil
}

// gameSpeed changes the speed of the current device's game, which may be
// running.
func (h *Handler) gameSpeed(w http.ResponseWriter, r *http.Request, cfg configuration.Config, store *gamemods.Store) {
	var body gamemods.GameSpeedSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid game speed."})
		return
	}
	// Not while the device switches modes: official mode clears the speed.
	if !h.tryStartOperation("game-mods") {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Another operation is already in progress."})
		return
	}
	defer h.finishOperation()
	serial := h.currentSerial()
	if err := store.SetGameSpeed(serial, body.Speed); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	status, _ := h.cachedStatus()
	devices, ok := h.runner.(interface {
		SyncGameSpeed(context.Context, string, bool) error
	})
	if local := status.Server.Running && status.Mode == "local"; ok && local {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		defer cancel()
		if err := devices.SyncGameSpeed(ctx, serial, true); err != nil {
			h.journal.Record("game-mods", "error", err.Error())
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	h.journal.Record("game-mods", "success", fmt.Sprintf("Game speed x%d", body.Speed))
	writeJSON(w, http.StatusOK, store.Status(r.Context(), cfg, serial))
}

func (h *Handler) gameModsAction(w http.ResponseWriter, r *http.Request, cfg configuration.Config, store *gamemods.Store, action string) {
	operation := "game-mods"
	if !h.tryStartOperation(operation) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Another operation is already in progress."})
		return
	}
	defer h.finishOperation()
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	step := func(message string) { h.journal.Record(operation, "info", message) }
	serial := h.currentSerial()
	if serial == "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Connect a device with the game first."})
		return
	}
	// Builds are made for the prepared game data: a device running other
	// data would get files of another revision.
	if action == "apply" && h.pendingGameUpdate() != nil {
		h.journal.Record(operation, "error", errModsGameUpdate.Error())
		writeJSON(w, http.StatusConflict, map[string]string{"error": errModsGameUpdate.Error()})
		return
	}
	step("Checking the game on " + serial)
	check := cfg
	check.Android.Serial = serial
	source, err := android.Inspect(ctx, android.SystemRunner(), check)
	if err != nil {
		h.journal.Record(operation, "error", err.Error())
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	var result gamemods.Result
	status, _ := h.cachedStatus()
	local := status.Server.Running && status.Mode == "local"
	if action == "apply" {
		result, err = store.Apply(ctx, android.SystemRunner(), check, source, local, step)
	} else {
		err = store.Restore(ctx, android.SystemRunner(), check, source, step)
	}
	if err != nil {
		h.journal.Record(operation, "error", err.Error()+" ("+elapsed(started)+")")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Without its game code a modification does nothing in the game: a
	// failure here must not pass for a success.
	if err := h.syncGameCode(ctx, serial, local); err != nil {
		h.journal.Record(operation, "error", err.Error()+" ("+elapsed(started)+")")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for _, m := range result.Modifications {
		if m.Status != "applied" {
			h.journal.Record(operation, "warning", m.ID+": "+m.Status+" "+m.Message)
		}
	}
	h.journal.Record(operation, "success", "Game modifications "+map[string]string{"apply": "applied", "restore": "removed"}[action]+" in "+elapsed(started))
	writeJSON(w, http.StatusOK, store.Status(ctx, cfg, serial))
}
