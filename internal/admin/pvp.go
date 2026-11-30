package admin

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

type pvpSeasonView struct {
	ID       string `json:"id"`
	Open     bool   `json:"open"`
	Points   int64  `json:"points"`
	Wins     int64  `json:"wins"`
	Losses   int64  `json:"losses"`
	Streak   int64  `json:"streak"`
	MainRank int32  `json:"mainRank"`
	SubRank  int32  `json:"subRank"`
}

type pvpEventView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Wins    int64  `json:"wins"`
	Battles int64  `json:"battles"`
	MaxWins int64  `json:"maxWins"`
}

type pvpProfileView struct {
	Season *pvpSeasonView `json:"season"`
	Events []pvpEventView `json:"events"`
}

// playerPvp serves GET/PUT /api/players/{id}/pvp: ranked points of the
// current season and wins in the open emblem events.
func (h *Handler) playerPvp(w http.ResponseWriter, r *http.Request, playerID string) {
	ctx := r.Context()
	if _, err := h.players.Player(ctx, playerID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, http.StatusNotFound, "Profil introuvable.")
		} else {
			h.fail(w, r, err)
		}
		return
	}
	data, err := h.players.PvpData()
	if err != nil {
		h.writeError(w, http.StatusServiceUnavailable, "Données PvP indisponibles.")
		return
	}
	now := time.Now()
	season, hasSeason := data.CurrentSeason(now)
	events := data.ActiveEmblemEvents(now)
	if r.Method == http.MethodPut {
		var input store.PvpProgressEdit
		if !h.decodeJSON(w, r, &input) {
			return
		}
		for _, value := range []*int64{input.SeasonPoints, input.SeasonWins, input.SeasonLosses, input.EventWins} {
			if value != nil && (*value < 0 || *value > 1_000_000) {
				h.writeError(w, http.StatusBadRequest, "Valeur PvP invalide.")
				return
			}
		}
		if input.SeasonID != "" || input.SeasonPoints != nil || input.SeasonWins != nil || input.SeasonLosses != nil {
			if !hasSeason || (input.SeasonID != "" && input.SeasonID != season.ID) {
				h.writeError(w, http.StatusConflict, "La saison a changé. Actualisez la progression.")
				return
			}
			input.SeasonID = season.ID
		}
		if input.EventID != "" || input.EventWins != nil {
			if input.EventWins == nil || !slices.ContainsFunc(events, func(event catalog.EmblemEvent) bool { return event.ID == input.EventID }) {
				h.writeError(w, http.StatusBadRequest, "Choisissez un évènement ouvert et son nombre de victoires.")
				return
			}
		}
		if err := h.players.EditPvpProgress(ctx, playerID, input); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	view := pvpProfileView{Events: []pvpEventView{}}
	if hasSeason {
		state, err := h.players.PvpRank(ctx, playerID, season.ID)
		if err != nil {
			h.writeError(w, http.StatusInternalServerError, "Progression classée indisponible.")
			return
		}
		_, open := data.ActiveSeason(now)
		rank := season.Rank(state.Points)
		view.Season = &pvpSeasonView{ID: season.ID, Open: open, Points: state.Points, Wins: state.Wins, Losses: state.Losses, Streak: state.Streak, MainRank: rank.MainRank, SubRank: rank.SubRank}
	}
	for _, event := range events {
		state, err := h.players.PvpEmblem(ctx, playerID, event.ID)
		if err != nil {
			h.writeError(w, http.StatusInternalServerError, "Progression d'évènement indisponible.")
			return
		}
		entry := pvpEventView{ID: event.ID, Name: event.Name, Wins: state.Wins, Battles: state.Battles}
		if len(event.Steps) > 0 {
			entry.MaxWins = event.Steps[len(event.Steps)-1].Threshold
		}
		view.Events = append(view.Events, entry)
	}
	h.writeJSON(w, http.StatusOK, view)
}
