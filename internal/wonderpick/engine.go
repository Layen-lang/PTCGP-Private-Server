// Package wonderpick runs Wonder Pick: the list each player sees, the picks
// the server simulates, and what a pick costs and gives.
package wonderpick

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	mathrand "math/rand"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

const (
	// Elements is the number of choices the game shows in every pick.
	Elements = 5
	// renewPeriod is how often the official server renews a list; durations
	// are multiples of it.
	renewPeriod = 30 * time.Minute
	// expiryGrace accepts a pick opened just before it ended.
	expiryGrace = time.Minute
)

// ErrInvalid reports a refused setting or composition.
var ErrInvalid = errors.New("invalid wonder pick")

// Engine is stateless: every game server and the panel share the database.
type Engine struct {
	state   *store.Store
	catalog *catalog.Catalog
	players *player.Manager
	packs   *packlab.Engine
}

func New(state *store.Store, master *catalog.Catalog, players *player.Manager, packs *packlab.Engine) *Engine {
	return &Engine{state: state, catalog: master, players: players, packs: packs}
}

// Timeline is what a player sees when opening Wonder Pick.
type Timeline struct {
	Picks []store.WonderPick
	Power store.ChallengeState
	Now   time.Time
}

// Expired tells whether a pick must be restored before use.
func (t Timeline) Expired(pick store.WonderPick) bool { return !t.Now.Before(pick.EndsAt) }

// Settings returns the settings in use: the game's own chances by default.
func (e *Engine) Settings(ctx context.Context) (store.WonderPickSettings, error) {
	value, saved, err := e.state.WonderPickSettings(ctx)
	if err != nil || saved {
		return value, err
	}
	return e.GameSettings()
}

// GameSettings returns the settings that follow the game.
func (e *Engine) GameSettings() (store.WonderPickSettings, error) {
	data, err := e.catalog.WonderPicks()
	if err != nil {
		return store.WonderPickSettings{}, err
	}
	return store.WonderPickSettings{SimulatedPlayers: true, RarePerMil: data.RarePerMil, BonusPerMil: data.BonusPerMil}, nil
}

func (e *Engine) SaveSettings(ctx context.Context, value store.WonderPickSettings) error {
	for _, chance := range []int64{value.RarePerMil, value.BonusPerMil} {
		if chance < 0 || chance > 1000 {
			return fmt.Errorf("%w: a chance must be between 0 and 1000 per mil", ErrInvalid)
		}
	}
	return e.state.SaveWonderPickSettings(ctx, value)
}

// Timeline renews the player's list when it is due and returns it.
func (e *Engine) Timeline(ctx context.Context, playerID string) (Timeline, error) {
	data, err := e.catalog.WonderPicks()
	if err != nil {
		return Timeline{}, err
	}
	settings, err := e.Settings(ctx)
	if err != nil {
		return Timeline{}, err
	}
	now := e.state.Now()
	friends, err := e.friends(ctx, playerID)
	if err != nil {
		return Timeline{}, err
	}
	if err := e.listShared(ctx, playerID, data, friends, now); err != nil {
		return Timeline{}, err
	}
	previous, err := e.state.WonderPicksRenewedAt(ctx, playerID)
	if err != nil {
		return Timeline{}, err
	}
	if now.Sub(previous) >= renewPeriod {
		if err := e.renew(ctx, playerID, data, settings, friends, previous, now); err != nil {
			return Timeline{}, err
		}
	}
	picks, err := e.state.WonderPicks(ctx, playerID, now.Add(-data.ExpiredFor))
	if err != nil {
		return Timeline{}, err
	}
	timeline := Timeline{Now: now}
	expired, live, fromFriends := 0, 0, 0
	for _, pick := range picks {
		pick.Friend = friends[pick.OwnerID]
		// Local accounts are shown as they are now.
		if pick.Friend || pick.Source == store.WonderFromAccount {
			owner, err := e.players.ProfileSummary(ctx, pick.OwnerID)
			if err != nil {
				continue
			}
			pick.OwnerName, pick.OwnerIcon = owner.Player.DisplayName, owner.Settings.IconID
		}
		if timeline.Expired(pick) {
			// Only unused picks can be restored.
			if !pick.Snooping && (pick.Picked >= 0 || expired >= data.Expired) {
				continue
			}
			expired++
		} else {
			live++
			if pick.Friend {
				fromFriends++
			}
		}
		if settings.FreePicks {
			pick.Cost = 0
		}
		timeline.Picks = append(timeline.Picks, pick)
	}
	// Shared and composed picks take the place of the simulated ones that end
	// first.
	for index := len(timeline.Picks) - 1; index >= 0 && (live > data.Amount || fromFriends > data.Friends); index-- {
		pick := timeline.Picks[index]
		if pick.Source != store.WonderFromSimulated || pick.Picked >= 0 || pick.Snooping || timeline.Expired(pick) {
			continue
		}
		if live > data.Amount || pick.Friend {
			timeline.Picks = slices.Delete(timeline.Picks, index, index+1)
			live--
			if pick.Friend {
				fromFriends--
			}
		}
	}
	timeline.Power, err = e.state.ChallengeState(ctx, playerID)
	return timeline, err
}

func (e *Engine) friends(ctx context.Context, playerID string) (map[string]bool, error) {
	social, err := e.state.SocialSnapshot(ctx, playerID)
	if err != nil {
		return nil, err
	}
	friends := make(map[string]bool, len(social.Friends))
	for _, friend := range social.Friends {
		friends[friend.PlayerID] = true
	}
	return friends, nil
}

// listShared adds the packs the other local accounts shared to the list, up to
// the places friends and strangers have in it. The others wait for a place.
func (e *Engine) listShared(ctx context.Context, playerID string, data *catalog.WonderPickData, friends map[string]bool, now time.Time) error {
	shared, err := e.state.UnlistedSharedPacks(ctx, playerID)
	if err != nil || len(shared) == 0 {
		return err
	}
	current, err := e.state.WonderPicks(ctx, playerID, now)
	if err != nil {
		return err
	}
	places := map[bool]int{true: data.Friends, false: data.Amount - data.Friends}
	for _, pick := range current {
		if pick.Source == store.WonderFromAccount {
			places[friends[pick.OwnerID]]--
		}
	}
	var picks []store.WonderPick
	for _, pack := range shared {
		friend := friends[pack.OwnerID]
		if places[friend] <= 0 || (!friend && data.FriendsOnly(pack.PackID)) {
			continue
		}
		cards, err := e.state.SharedPackCards(ctx, pack.EntryID)
		if err != nil {
			return err
		}
		// Modified boosters can hold more cards than the game shows here.
		if len(cards) < Elements {
			continue
		}
		elements, cost, err := e.cards(cards[:Elements], nil, data)
		if err != nil {
			continue
		}
		places[friend]--
		picks = append(picks, store.WonderPick{Kind: store.WonderPlayer, Source: store.WonderFromAccount, EntryID: pack.EntryID, PackID: pack.PackID, OwnerID: pack.OwnerID, Cost: cost, Elements: elements, Forced: -1, CreatedAt: pack.CreatedAt, EndsAt: pack.CreatedAt.Add(store.FeedLifetime)})
	}
	return e.state.AddWonderPicks(ctx, playerID, picks)
}

func (e *Engine) renew(ctx context.Context, playerID string, data *catalog.WonderPickData, settings store.WonderPickSettings, friends map[string]bool, previous, now time.Time) error {
	listed, err := e.state.WonderPicks(ctx, playerID, now.Add(-data.ExpiredFor))
	if err != nil {
		return err
	}
	kinds := map[string]int{}
	live, expired, fromFriends := 0, 0, 0
	for _, pick := range listed {
		switch {
		case now.Before(pick.EndsAt):
			live++
			kinds[pick.Kind]++
			if friends[pick.OwnerID] {
				fromFriends++
			}
		case pick.Picked < 0:
			expired++
		}
	}
	rng := mathrand.New(mathrand.NewSource(mathrand.Int63()))
	var added []store.WonderPick
	for _, event := range []struct {
		kind   string
		chance int64
		sets   []catalog.WonderSet
	}{{store.WonderRare, settings.RarePerMil, data.Rare(now)}, {store.WonderBonus, settings.BonusPerMil, data.Bonus(now)}} {
		if kinds[event.kind] > 0 || len(event.sets) == 0 || rng.Int63n(1000) >= event.chance {
			continue
		}
		if pick, ok := e.eventPick(event.kind, event.sets, data, now, rng); ok {
			added = append(added, pick)
		}
	}
	if settings.SimulatedPlayers {
		packs := e.sharedPacks(data, now)
		friendIDs := slices.Sorted(maps.Keys(friends))
		for missing := data.Amount - live - len(added); missing > 0 && len(packs) > 0; missing-- {
			pick, ok, err := e.simulatedPick(packs, data, now, rng)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			// Friends open packs like everyone else.
			if len(friendIDs) > 0 && fromFriends < data.Friends && rng.Intn(data.Amount) < data.Friends {
				pick.OwnerID = friendIDs[rng.Intn(len(friendIDs))]
				fromFriends++
			}
			added = append(added, pick)
		}
		// Every official list, even a new account's, shows picks that ended
		// during the last hour.
		for ; expired < data.Expired && len(packs) > 0; expired++ {
			pick, ok, err := e.simulatedPick(packs, data, now, rng)
			if err != nil {
				return err
			}
			if ok {
				ended := now.Add(-expiryGrace - time.Duration(rng.Intn(2))*renewPeriod)
				pick.CreatedAt, pick.EndsAt = ended.Add(-pick.EndsAt.Sub(pick.CreatedAt)), ended
				added = append(added, pick)
			}
		}
	}
	return e.state.RenewWonderPicks(ctx, playerID, previous, now.Add(-data.ExpiredFor), added)
}

// sharedPacks returns the packs simulated players open. Data without sharing
// rules falls back to the packs on sale.
func (e *Engine) sharedPacks(data *catalog.WonderPickData, now time.Time) []catalog.WonderPack {
	if packs := data.SharedPacks(now); len(packs) > 0 {
		return packs
	}
	var result []catalog.WonderPack
	for _, pack := range e.catalog.Packs() {
		if len(pack.Products) > 0 && len(pack.Tables) > 0 {
			result = append(result, catalog.WonderPack{PackID: pack.ID})
		}
	}
	return result
}

func (e *Engine) simulatedPick(packs []catalog.WonderPack, data *catalog.WonderPickData, now time.Time, rng *mathrand.Rand) (store.WonderPick, bool, error) {
	for range 10 {
		// Players mostly open the latest packs: each older one is less likely.
		index := int(rng.ExpFloat64() * 4)
		if index >= len(packs) {
			index = rng.Intn(len(packs))
		}
		cards, err := e.packs.DrawOfficial(packs[index].PackID, rng)
		if err != nil {
			return store.WonderPick{}, false, err
		}
		if len(cards) < Elements || e.withheld(cards, packs[index].Withheld) {
			continue
		}
		// A theme booster can hold more cards than a pick shows.
		elements, cost, err := e.cards(cards[:Elements], nil, data)
		if err != nil {
			return store.WonderPick{}, false, err
		}
		pick := store.WonderPick{Kind: store.WonderPlayer, Source: store.WonderFromSimulated, PackID: packs[index].PackID, Cost: cost, Elements: elements, Forced: -1, CreatedAt: now, EndsAt: now.Add(time.Duration(1+rng.Intn(int(store.FeedLifetime/renewPeriod))) * renewPeriod)}
		pick.OwnerID, pick.OwnerName, pick.OwnerIcon = e.owner(rng)
		return pick, true, nil
	}
	return store.WonderPick{}, false, nil
}

func (e *Engine) withheld(cards []string, rarities []int) bool {
	return slices.ContainsFunc(cards, func(id string) bool {
		card, err := e.catalog.Card(id)
		return err != nil || slices.Contains(rarities, card.Rarity)
	})
}

// icons lists the profile icons players can have.
func (e *Engine) icons() []string {
	var icons []string
	for _, cosmetic := range e.catalog.Cosmetics() {
		if cosmetic.Kind == catalog.CosmeticProfileDecoration && cosmetic.Variant == 0 {
			icons = append(icons, cosmetic.ID)
		}
	}
	return icons
}

// owner invents the player who opened a simulated pack.
func (e *Engine) owner(rng *mathrand.Rand) (id, name, icon string) {
	if icons := e.icons(); len(icons) > 0 {
		icon = icons[rng.Intn(len(icons))]
	}
	var raw [16]byte
	rng.Read(raw[:])
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:]), nickname(rng), icon
}

// eventPick draws a rare or bonus pick by weight.
func (e *Engine) eventPick(kind string, sets []catalog.WonderSet, data *catalog.WonderPickData, now time.Time, rng *mathrand.Rand) (store.WonderPick, bool) {
	var total int64
	for _, set := range sets {
		total += set.Weight
	}
	roll := rng.Int63n(total)
	set := sets[0]
	for _, set = range sets {
		if roll -= set.Weight; roll < 0 {
			break
		}
	}
	elements, cost, err := e.cards(set.CardIDs, set.ExpansionIDs, data)
	if err != nil {
		return store.WonderPick{}, false
	}
	for _, id := range set.ItemIDs {
		item, ok := data.Item(id)
		if !ok {
			return store.WonderPick{}, false
		}
		change, err := e.players.ItemChange(item.ItemType, item.ItemID, item.Amount)
		if err != nil {
			return store.WonderPick{}, false
		}
		elements = append(elements, store.WonderElement{Item: &change})
	}
	if len(elements) != Elements {
		return store.WonderPick{}, false
	}
	if set.Cost >= 0 {
		cost = set.Cost
	}
	return store.WonderPick{Kind: kind, Source: store.WonderFromSimulated, Cost: cost, Elements: elements, Forced: -1, CreatedAt: now, EndsAt: now.Add(set.Duration)}, true
}

// cards builds the card elements of a pick, ordered by card like the official
// lists, and its stamina cost.
func (e *Engine) cards(ids, expansions []string, data *catalog.WonderPickData) ([]store.WonderElement, int64, error) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	elements := make([]store.WonderElement, 0, len(ids))
	rarities := make([]int, 0, len(ids))
	for _, id := range ids {
		card, err := e.catalog.Card(id)
		if err != nil {
			return nil, 0, err
		}
		element := store.WonderElement{CardID: id}
		if len(card.ExpansionIDs) > 0 {
			element.ExpansionID = card.ExpansionIDs[0]
		}
		for _, expansion := range expansions {
			if slices.Contains(card.ExpansionIDs, expansion) {
				element.ExpansionID = expansion
				break
			}
		}
		elements = append(elements, element)
		rarities = append(rarities, card.Rarity)
	}
	return elements, data.Cost(rarities), nil
}

// Restore is what the player spends to restore an expired pick.
type Restore struct {
	RevivalClocks, PokeGold int64
}

// Result is the outcome of a pick.
type Result struct {
	Pick       store.WonderPick
	Won        store.WonderElement
	Power      store.ChallengeState
	Experience int64
	Drops      []player.CardDrop
	Replay     bool
}

// Pick uses a pick. The same transaction always returns the same result.
func (e *Engine) Pick(ctx context.Context, playerID, pickID, transactionID string, restore Restore) (Result, error) {
	input, err := e.commit(ctx, playerID, pickID, restore)
	if err != nil {
		return Result{}, err
	}
	input.TransactionID = transactionID
	input.Index = mathrand.Intn(Elements)
	pick, power, replay, err := e.state.CommitWonderPick(ctx, input)
	if err != nil {
		return Result{}, err
	}
	result := Result{Pick: pick, Won: pick.Elements[pick.Picked], Power: power, Experience: input.Experience, Replay: replay}
	if replay {
		return result, nil
	}
	if err := e.players.AddAction(ctx, playerID, player.ActionWonderPick, "", 1, true); err != nil {
		return Result{}, err
	}
	if result.Won.CardID != "" {
		result.Drops, err = e.players.RecordCardAcquisitions(ctx, playerID, map[string]int64{result.Won.CardID: 1})
	}
	return result, err
}

// Snoop opens a pick without choosing yet: its stamina is reserved.
func (e *Engine) Snoop(ctx context.Context, playerID, pickID string, restore Restore) (store.ChallengeState, error) {
	input, err := e.commit(ctx, playerID, pickID, restore)
	if err != nil {
		return store.ChallengeState{}, err
	}
	return e.state.SnoopWonderPick(ctx, input)
}

func (e *Engine) commit(ctx context.Context, playerID, pickID string, restore Restore) (store.WonderCommit, error) {
	data, err := e.catalog.WonderPicks()
	if err != nil {
		return store.WonderCommit{}, err
	}
	settings, err := e.Settings(ctx)
	if err != nil {
		return store.WonderCommit{}, err
	}
	now := e.state.Now()
	picks, err := e.state.WonderPicks(ctx, playerID, now.Add(-data.ExpiredFor))
	if err != nil {
		return store.WonderCommit{}, err
	}
	index := slices.IndexFunc(picks, func(pick store.WonderPick) bool { return pick.ID == pickID })
	if index < 0 {
		return store.WonderCommit{}, fmt.Errorf("%w: wonder pick", store.ErrNotFound)
	}
	pick := picks[index]
	input := store.WonderCommit{PlayerID: playerID, PickID: pickID, Cost: pick.Cost, Experience: data.Experience(pick.Cost)}
	if settings.FreePicks {
		input.Cost = 0
	}
	switch {
	case restore.RevivalClocks == 0 && restore.PokeGold == 0:
		if now.Before(pick.EndsAt.Add(expiryGrace)) {
			input.Restore = &store.ShopInventoryChange{}
		}
	case restore.RevivalClocks == 1 && restore.PokeGold == 0:
		for _, item := range e.catalog.Items() {
			if item.Kind == catalog.ItemRevivalClock {
				input.Restore = &store.ShopInventoryChange{Kind: "item", ID: item.ID, SubID: string(item.Kind), Amount: 1}
			}
		}
	case restore.RevivalClocks == 0 && restore.PokeGold == data.RevivalPokeGold:
		input.Restore = &store.ShopInventoryChange{Kind: "poke_gold", ID: "POKEGOLD_FREE", Amount: restore.PokeGold}
	default:
		return store.WonderCommit{}, fmt.Errorf("%w: restoring costs 1 rewind watch or %d Poké Gold", ErrInvalid, data.RevivalPokeGold)
	}
	return input, nil
}

// Composition is a pick composed in the application.
type Composition struct {
	Cards   []string
	Forced  int
	Minutes int
	// Owner names the player who opened the pack; empty makes one up.
	Owner string
	// OwnerIcon is the profile icon of that player; empty draws one.
	OwnerIcon string
}

// Compose adds a pick to a player's list.
func (e *Engine) Compose(ctx context.Context, playerID string, input Composition) error {
	data, err := e.catalog.WonderPicks()
	if err != nil {
		return err
	}
	if len(input.Cards) != Elements {
		return fmt.Errorf("%w: choose %d cards", ErrInvalid, Elements)
	}
	duration := time.Duration(input.Minutes) * time.Minute
	if duration < time.Minute || duration > 24*time.Hour {
		return fmt.Errorf("%w: a pick lasts between 1 minute and 24 hours", ErrInvalid)
	}
	pick, err := e.composed(input, data)
	if err != nil {
		return err
	}
	now := e.state.Now()
	picks, err := e.state.WonderPicks(ctx, playerID, now)
	if err != nil {
		return err
	}
	fixed := 0
	for _, pick := range picks {
		if pick.Source != store.WonderFromSimulated {
			fixed++
		}
	}
	if fixed >= data.Amount {
		return fmt.Errorf("%w: the list is full", ErrInvalid)
	}
	pick.CreatedAt, pick.EndsAt = now, now.Add(duration)
	return e.state.AddWonderPicks(ctx, playerID, []store.WonderPick{pick})
}

// Preview returns the pick a composition gives so far, without adding it. With
// no card yet, it only names the player.
func (e *Engine) Preview(ctx context.Context, input Composition) (Timeline, error) {
	data, err := e.catalog.WonderPicks()
	if err != nil {
		return Timeline{}, err
	}
	settings, err := e.Settings(ctx)
	if err != nil {
		return Timeline{}, err
	}
	pick, err := e.composed(input, data)
	if err != nil {
		return Timeline{}, err
	}
	if settings.FreePicks {
		pick.Cost = 0
	}
	now := e.state.Now()
	pick.Picked, pick.CreatedAt, pick.EndsAt = -1, now, now.Add(store.FeedLifetime)
	return Timeline{Picks: []store.WonderPick{pick}, Now: now}, nil
}

func (e *Engine) composed(input Composition, data *catalog.WonderPickData) (store.WonderPick, error) {
	if len(input.Cards) > Elements {
		return store.WonderPick{}, fmt.Errorf("%w: choose %d cards", ErrInvalid, Elements)
	}
	if input.Forced < -1 || input.Forced >= len(input.Cards) {
		return store.WonderPick{}, fmt.Errorf("%w: unknown card %d", ErrInvalid, input.Forced)
	}
	owner := strings.TrimSpace(input.Owner)
	if utf8.RuneCountInString(owner) > nicknameLimit || strings.ContainsFunc(owner, unicode.IsControl) {
		return store.WonderPick{}, fmt.Errorf("%w: a nickname has at most %d characters", ErrInvalid, nicknameLimit)
	}
	if input.OwnerIcon != "" && !slices.Contains(e.icons(), input.OwnerIcon) {
		return store.WonderPick{}, fmt.Errorf("%w: unknown profile icon %q", ErrInvalid, input.OwnerIcon)
	}
	elements, cost, err := e.cards(input.Cards, nil, data)
	if err != nil {
		return store.WonderPick{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if input.Forced >= 0 {
		// The elements are sorted: follow the chosen card.
		won := input.Cards[input.Forced]
		input.Forced = slices.IndexFunc(elements, func(element store.WonderElement) bool { return element.CardID == won })
	}
	pick := store.WonderPick{Kind: store.WonderRare, Source: store.WonderFromAdmin, Cost: cost, Elements: elements, Forced: input.Forced}
	// The game shows the pack a player's pick comes from. Cards found in no
	// pack (promos) can only be a rare pick, which shows none.
	if packID := e.packOf(input.Cards); packID != "" || len(input.Cards) == 0 {
		pick.Kind, pick.PackID = store.WonderPlayer, packID
		pick.OwnerID, pick.OwnerName, pick.OwnerIcon = e.owner(mathrand.New(mathrand.NewSource(mathrand.Int63())))
		pick.OwnerName, pick.OwnerIcon = cmp.Or(owner, pick.OwnerName), cmp.Or(input.OwnerIcon, pick.OwnerIcon)
	}
	return pick, nil
}

// packOf returns the pack on sale holding the most of the cards.
func (e *Engine) packOf(cards []string) string {
	best, bestCount := "", 0
	for _, pack := range e.catalog.Packs() {
		if !e.catalog.OnSale(pack.ID) {
			continue
		}
		held := map[string]bool{}
		for _, table := range pack.Tables {
			for _, slot := range table.Slots {
				for _, pool := range slot.Pools {
					for _, card := range pool.Cards {
						held[card.CardID] = true
					}
				}
			}
		}
		count := 0
		for _, id := range cards {
			if held[id] {
				count++
			}
		}
		if count > bestCount {
			best, bestCount = pack.ID, count
		}
	}
	return best
}

// Force chooses the element a pick will give; -1 leaves it to chance.
func (e *Engine) Force(ctx context.Context, playerID, pickID string, index int) error {
	if index < -1 || index >= Elements {
		return fmt.Errorf("%w: unknown card %d", ErrInvalid, index)
	}
	return e.state.ForceWonderPick(ctx, playerID, pickID, index)
}

// Remove takes a pick out of a player's list.
func (e *Engine) Remove(ctx context.Context, playerID, pickID string) error {
	return e.state.HideWonderPick(ctx, playerID, pickID)
}

// Renew replaces the unused simulated picks now.
func (e *Engine) Renew(ctx context.Context, playerID string) error {
	return e.state.ClearSimulatedWonderPicks(ctx, playerID)
}

// Refill restores the player's stamina.
func (e *Engine) Refill(ctx context.Context, playerID string) error {
	_, err := e.state.FillChallengePower(ctx, playerID)
	return err
}

// Owner returns the profile of a simulated player met in the player's list.
func (e *Engine) Owner(ctx context.Context, playerID, ownerID string) (name, icon string, err error) {
	return e.state.WonderPickOwner(ctx, playerID, ownerID)
}
