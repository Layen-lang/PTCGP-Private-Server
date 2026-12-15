package control

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

// pvpView is the Versus page's state.
type pvpView struct {
	Available bool            `json:"available"`
	Settings  battle.Settings `json:"settings"`
	battle.Status
}

// pvp serves the panel's local PvP endpoints:
//
//	GET  /api/control/pvp           hub state, engine hosts and history
//	PUT  /api/control/pvp/settings  {"botsEnabled", "botDelaySeconds"}
//	POST /api/control/pvp/sparring  {"mode": "random"|"private", "password"}
func (h *Handler) pvp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	hub := battle.Default()
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/control/pvp"), "/")
	switch {
	case r.Method == http.MethodGet && path == "":
		writeJSON(w, http.StatusOK, pvpView{Available: nativemods.Available(nativemods.PvP) && HostServer != nil, Settings: hub.Settings(), Status: hub.Status()})
	case r.Method == http.MethodPut && path == "settings":
		if !h.validateMutation(w, r) {
			return
		}
		var settings battle.Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&settings); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid PvP settings."})
			return
		}
		if err := hub.SaveSettings(settings); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, hub.Settings())
	case r.Method == http.MethodPost && path == "sparring":
		if !h.validateMutation(w, r) {
			return
		}
		var request struct {
			Mode     string `json:"mode"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid sparring request."})
			return
		}
		mode := battle.ModeCasualRandom
		switch request.Mode {
		case "", "random":
		case "private":
			mode = battle.ModeCasualPrivate
			if strings.TrimSpace(request.Password) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "A private match needs its password."})
				return
			}
		case "event":
			mode = battle.ModeEvent
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Unknown versus mode."})
			return
		}
		id, err := hub.Spar(mode, strings.TrimSpace(request.Password))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"playerId": id})
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found."})
	}
}
