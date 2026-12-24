package admin

import (
	"cmp"
	"errors"
	"net/http"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/wonderpick"
)

// WithWonderPicks exposes the players' Wonder Pick lists to administration.
func WithWonderPicks(engine *wonderpick.Engine) Option {
	return func(h *Handler) { h.wonder = engine }
}

// wonderNicknames is how many examples of simulated players the settings show.
const wonderNicknames = 6

type wonderElementView struct {
	Name   string `json:"name"`
	Rarity int    `json:"rarity"`
	Amount int64  `json:"amount"`
	Item   bool   `json:"item"`
	// Owned is how many copies the player has; Event marks a promotional card.
	Owned    int64  `json:"owned"`
	Event    bool   `json:"event"`
	ImageURL string `json:"imageUrl"`
}

type wonderPickView struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Source    string `json:"source"`
	Owner     string `json:"owner"`
	OwnerIcon string `json:"ownerIcon"`
	// OwnerIconID identifies that icon to compose a pick with it.
	OwnerIconID string              `json:"ownerIconId"`
	Friend      bool                `json:"friend"`
	Pack        string              `json:"pack"`
	Logo        string              `json:"logo"`
	Cost        int64               `json:"cost"`
	Forced      int                 `json:"forced"`
	Picked      int                 `json:"picked"`
	Expired     bool                `json:"expired"`
	CreatedAt   time.Time           `json:"createdAt"`
	EndsAt      time.Time           `json:"endsAt"`
	Elements    []wonderElementView `json:"elements"`
}

type wonderListView struct {
	Settings store.WonderPickSettings `json:"settings"`
	// Game holds the settings that follow the game.
	Game       store.WonderPickSettings `json:"game"`
	Power      int64                    `json:"power"`
	PowerLimit int64                    `json:"powerLimit"`
	// RestoreImage pictures the item that restores an expired pick.
	RestoreImage string `json:"restoreImage"`
	// NextPowerAt is when the next point of stamina comes back, if any is missing.
	NextPowerAt *time.Time       `json:"nextPowerAt,omitempty"`
	Picks       []wonderPickView `json:"picks"`
}

// wonderPicks serves /api/players/{id}/wonder-picks and its actions. Every
// answer is the player's list after the change.
func (h *Handler) wonderPicks(w http.ResponseWriter, r *http.Request, playerID string, rest []string) {
	if h.wonder == nil {
		h.writeError(w, http.StatusServiceUnavailable, "Pioche miracle indisponible.")
		return
	}
	ctx := r.Context()
	if _, err := h.players.Player(ctx, playerID); err != nil {
		h.wonderError(w, r, err)
		return
	}
	var err error
	switch {
	case r.Method == http.MethodGet && len(rest) == 0:
	case r.Method == http.MethodPost && (len(rest) == 0 || len(rest) == 1 && rest[0] == "preview"):
		var input struct {
			Cards   []string `json:"cards"`
			Forced  int      `json:"forced"`
			Minutes int      `json:"minutes"`
			Owner   string   `json:"owner"`
			Icon    string   `json:"ownerIconId"`
		}
		if !h.decodeJSON(w, r, &input) {
			return
		}
		composition := wonderpick.Composition{Cards: input.Cards, Forced: input.Forced, Minutes: input.Minutes, Owner: input.Owner, OwnerIcon: input.Icon}
		if len(rest) == 0 {
			err = h.wonder.Compose(ctx, playerID, composition)
			break
		}
		// The pick as it would be listed: nothing is saved.
		preview, err := h.wonder.Preview(ctx, composition)
		if err != nil {
			h.wonderError(w, r, err)
			return
		}
		picks, _, err := h.wonderViews(r, playerID, preview)
		if err != nil {
			h.wonderError(w, r, err)
			return
		}
		h.writeJSON(w, http.StatusOK, picks[0])
		return
	case r.Method == http.MethodPost && len(rest) == 1 && rest[0] == "renew":
		err = h.wonder.Renew(ctx, playerID)
	case r.Method == http.MethodPost && len(rest) == 1 && rest[0] == "refill":
		err = h.wonder.Refill(ctx, playerID)
	case r.Method == http.MethodPut && len(rest) == 1:
		var input struct {
			Forced int `json:"forced"`
		}
		if !h.decodeJSON(w, r, &input) {
			return
		}
		err = h.wonder.Force(ctx, playerID, rest[0], input.Forced)
	case r.Method == http.MethodDelete && len(rest) == 1:
		err = h.wonder.Remove(ctx, playerID, rest[0])
	default:
		h.writeError(w, http.StatusNotFound, "Route API locale inconnue.")
		return
	}
	if err != nil {
		h.wonderError(w, r, err)
		return
	}
	view, err := h.wonderList(r, playerID)
	if err != nil {
		h.wonderError(w, r, err)
		return
	}
	h.writeJSON(w, http.StatusOK, view)
}

// saveWonderSettings serves PUT /api/wonder-picks/settings.
func (h *Handler) saveWonderSettings(w http.ResponseWriter, r *http.Request) {
	if h.wonder == nil {
		h.writeError(w, http.StatusServiceUnavailable, "Pioche miracle indisponible.")
		return
	}
	var input store.WonderPickSettings
	if !h.decodeJSON(w, r, &input) {
		return
	}
	if err := h.wonder.SaveSettings(r.Context(), input); err != nil {
		h.wonderError(w, r, err)
		return
	}
	h.writeJSON(w, http.StatusOK, input)
}

func (h *Handler) wonderError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, wonderpick.ErrInvalid):
		h.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrNotFound):
		h.writeError(w, http.StatusNotFound, "Profil ou pioche introuvable.")
	default:
		h.fail(w, r, err)
	}
}

func (h *Handler) wonderList(r *http.Request, playerID string) (wonderListView, error) {
	ctx := r.Context()
	settings, err := h.wonder.Settings(ctx)
	if err != nil {
		return wonderListView{}, err
	}
	game, err := h.wonder.GameSettings()
	if err != nil {
		return wonderListView{}, err
	}
	timeline, err := h.wonder.Timeline(ctx, playerID)
	if err != nil {
		return wonderListView{}, err
	}
	picks, restoreImage, err := h.wonderViews(r, playerID, timeline)
	if err != nil {
		return wonderListView{}, err
	}
	view := wonderListView{Settings: settings, Game: game, Power: timeline.Power.Power, PowerLimit: store.ChallengePowerLimit, RestoreImage: restoreImage, Picks: picks}
	if timeline.Power.Power < store.ChallengePowerLimit {
		next := timeline.Power.UpdatedAt.Add(store.ChallengePowerPeriod)
		view.NextPowerAt = &next
	}
	return view, nil
}

// wonderViews describes picks to a player, with the picture of the item that
// restores expired ones.
func (h *Handler) wonderViews(r *http.Request, playerID string, timeline wonderpick.Timeline) (views []wonderPickView, restoreImage string, err error) {
	owned, err := h.players.CardQuantities(r.Context(), playerID)
	if err != nil {
		return nil, "", err
	}
	master := h.displayCatalog(r)
	expansions := map[string]catalog.Expansion{}
	for _, expansion := range master.Expansions {
		expansions[expansion.ID] = expansion
	}
	elements := map[string]wonderElementView{}
	for _, pick := range timeline.Picks {
		for _, element := range pick.Elements {
			if element.Item != nil {
				elements[element.Item.ID] = wonderElementView{Name: element.Item.ID, Item: true}
			} else {
				elements[element.CardID] = wonderElementView{Name: element.CardID, Amount: 1}
			}
		}
	}
	for _, card := range master.Cards {
		if _, listed := elements[card.ID]; !listed {
			continue
		}
		elements[card.ID] = wonderElementView{Name: card.Name, Rarity: card.Rarity, Amount: 1, Owned: owned[card.ID], Event: promotional(card.ExpansionIDs, expansions), ImageURL: h.imageURL(card.ID, 320)}
	}
	describe := func(id, name, asset string) {
		if _, listed := elements[id]; !listed {
			return
		}
		if asset == "" {
			asset = id
		}
		elements[id] = wonderElementView{Name: name, Item: true, ImageURL: h.imageURL(asset, 160)}
	}
	for _, item := range master.Items {
		if item.Kind == catalog.ItemRevivalClock && restoreImage == "" {
			restoreImage = h.imageURL(cmp.Or(item.AssetID, item.ID), 96)
		}
		describe(item.ID, item.Name, item.AssetID)
	}
	for _, currency := range master.Currencies {
		describe(currency.ID, currency.Name, currency.AssetID)
	}
	packs := map[string]catalog.Pack{}
	for _, pack := range master.Packs {
		packs[pack.ID] = pack
	}
	views = []wonderPickView{}
	for _, pick := range timeline.Picks {
		entry := wonderPickView{ID: pick.ID, Kind: pick.Kind, Source: pick.Source, Owner: pick.OwnerName, OwnerIconID: pick.OwnerIcon, Friend: pick.Friend, Pack: packs[pick.PackID].Name, Cost: pick.Cost, Forced: pick.Forced, Picked: pick.Picked, Expired: timeline.Expired(pick), CreatedAt: pick.CreatedAt, EndsAt: pick.EndsAt}
		entry.Logo = h.logoURL(expansions[packs[pick.PackID].ExpansionID].LogoAssetID, r.Header.Get("X-PTCGP-Locale"), 320)
		if pick.OwnerIcon != "" {
			entry.OwnerIcon = h.imageURL(pick.OwnerIcon, 96)
		}
		for _, element := range pick.Elements {
			if element.Item == nil {
				entry.Elements = append(entry.Elements, elements[element.CardID])
				continue
			}
			value := elements[element.Item.ID]
			value.Amount = element.Item.Amount
			entry.Elements = append(entry.Elements, value)
		}
		views = append(views, entry)
	}
	return views, restoreImage, nil
}

// promotional tells whether a card only comes from promotional packs, which
// the game marks as an event card.
func promotional(ids []string, expansions map[string]catalog.Expansion) bool {
	for _, id := range ids {
		if !expansions[id].Promotion {
			return false
		}
	}
	return len(ids) > 0
}

// logoURL returns an expansion logo in the application's language, or in
// English.
func (h *Handler) logoURL(logo, locale string, width int) string {
	if logo == "" {
		return ""
	}
	if url := h.imageURL(logo+"_"+locale, width); url != "" {
		return url
	}
	return h.imageURL(logo+"_"+catalog.FallbackLocale, width)
}
