package catalog

import (
	"errors"
	"io/fs"
	"sort"
	"time"
)

// WonderPickData is the Wonder Pick master data ("Feed" in the game's tables).
type WonderPickData struct {
	// Amount is how many usable picks a player's list has; Expired is how many
	// expired picks it still shows, for ExpiredFor, so they can be restored.
	// The game's own FeedAmount counts both.
	Amount, Expired int
	ExpiredFor      time.Duration
	// Friends is how many picks of a list come from friends at most.
	Friends int
	// Chances of a rare and of a bonus pick at each renewal of the list.
	RarePerMil, BonusPerMil int64
	// RevivalPokeGold is the Poké Gold that restores an expired pick.
	RevivalPokeGold int64
	expPerMil       int64
	costs           map[int]int64
	shared          []WonderPack
	friendsOnly     map[string]bool
	rare, bonus     []WonderSet
	items           map[string]WonderItem
}

// Values of PackSharing: the packs strangers see, and those (promo and event
// packs) only shared with friends.
const (
	sharedWithFriends  = 2
	sharedWithEveryone = 3
)

// WonderPack is a pack whose content players share as Wonder Picks.
type WonderPack struct {
	PackID string
	// Withheld are the rarities that keep an opened pack from being shared.
	Withheld []int
	window
}

// WonderSet is one rare or bonus pick of an event.
type WonderSet struct {
	CardIDs, ItemIDs []string
	ExpansionIDs     []string
	Weight           int64
	Duration         time.Duration
	// Cost is the fixed stamina cost, or -1 when it follows the rarest card.
	Cost int64
	window
}

// WonderItem is an item found in bonus picks.
type WonderItem struct {
	ItemType int
	ItemID   string
	Amount   int64
}

type window struct {
	openAt, closeAt time.Time
	noClose         bool
}

func (w window) opened(now time.Time) bool { return !now.Before(w.openAt) }
func (w window) active(now time.Time) bool {
	return w.opened(now) && (w.noClose || now.Before(w.closeAt))
}

// WonderPicks loads the Wonder Pick master data on first use.
func (c *Catalog) WonderPicks() (*WonderPickData, error) {
	c.wonderOnce.Do(func() { c.wonder, c.wonderErr = c.loadWonderPicks() })
	return c.wonder, c.wonderErr
}

// Cost returns the stamina a pick with these cards requires: that of its
// rarest card.
func (d *WonderPickData) Cost(rarities []int) int64 {
	cost := int64(1)
	for _, rarity := range rarities {
		cost = max(cost, d.costs[rarity])
	}
	return cost
}

// Experience returns the experience given for the stamina spent.
func (d *WonderPickData) Experience(cost int64) int64 { return cost * d.expPerMil / 1000 }

// Item returns an item of the bonus picks.
func (d *WonderPickData) Item(id string) (WonderItem, bool) {
	item, ok := d.items[id]
	return item, ok
}

// SharedPacks returns the packs players share now, latest release first.
func (d *WonderPickData) SharedPacks(now time.Time) []WonderPack {
	var result []WonderPack
	for _, pack := range d.shared {
		if pack.active(now) {
			result = append(result, pack)
		}
	}
	return result
}

// FriendsOnly tells whether a pack is shared with friends but not strangers.
func (d *WonderPickData) FriendsOnly(packID string) bool { return d.friendsOnly[packID] }

// Rare returns the rare picks of the event open now.
func (d *WonderPickData) Rare(now time.Time) []WonderSet { return currentSets(d.rare, now) }

// Bonus returns the bonus picks of the event open now.
func (d *WonderPickData) Bonus(now time.Time) []WonderSet { return currentSets(d.bonus, now) }

// currentSets returns the sets open now. The imported data stops at the last
// known event: after it, that event goes on.
func currentSets(sets []WonderSet, now time.Time) []WonderSet {
	var active, latest []WonderSet
	for _, set := range sets {
		if set.active(now) {
			active = append(active, set)
		}
		if !set.opened(now) || (len(latest) > 0 && set.openAt.Before(latest[0].openAt)) {
			continue
		}
		if len(latest) > 0 && set.openAt.After(latest[0].openAt) {
			latest = latest[:0]
		}
		latest = append(latest, set)
	}
	if len(active) > 0 {
		return active
	}
	return latest
}

type wonderSettingRow struct {
	ID         string `json:"Id"`
	ValueInt64 int64
}

type wonderCostRow struct {
	Rarity            int
	ChallengeNum      int
	ConsumptionAmount int64
}

type wonderPackRow struct {
	PackID, ScheduleID         string
	PackSharing                int
	PackSharingPreventRarities []int
}

type wonderSetRow struct {
	LuckyFeedDurationMinute, FreeFeedDurationMinute int64
	SubstitutionItemIDs                             []string
	ProbabilityWeight                               int64
	ScheduleID                                      string
	PokemonCardIDs, TrainerCardIDs                  []string
	ExpansionIDsPriority                            []string
	RequiredChallengePower                          int64
	UseRequiredChallengePower                       bool
}

type wonderItemRow struct {
	SubstitutionItemID string
	ItemType           int
	ItemID             string
	ItemAmount         int64
}

// optionalTable reads a table that older imports may lack.
func optionalTable[T any](c *Catalog, table string) ([]T, error) {
	rows, err := readLocalized[T](c, table)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return rows, err
}

func (c *Catalog) loadWonderPicks() (*WonderPickData, error) {
	data := &WonderPickData{
		Amount: 16, Friends: 4, Expired: 4, ExpiredFor: 2 * time.Hour, RarePerMil: 25, BonusPerMil: 200, RevivalPokeGold: 7, expPerMil: 15000,
		costs: map[int]int64{}, items: map[string]WonderItem{}, friendsOnly: map[string]bool{},
	}
	settings, err := optionalTable[wonderSettingRow](c, "FeedChallengeSetting.json")
	if err != nil {
		return nil, err
	}
	for _, row := range settings {
		switch row.ID {
		case "FeedAmount":
			data.Amount = int(row.ValueInt64)
		case "FriendFeedMaxAmount":
			data.Friends = int(row.ValueInt64)
		case "ExpiredFeedMaxAmount":
			data.Expired = int(row.ValueInt64)
		case "DeleteMinutesAfterExpiration":
			data.ExpiredFor = time.Duration(row.ValueInt64) * time.Minute
		case "LuckyFeedProbability":
			data.RarePerMil = row.ValueInt64
		case "FreeFeedProbability":
			data.BonusPerMil = row.ValueInt64
		case "PokeGoldAmountForRevival":
			data.RevivalPokeGold = row.ValueInt64
		case "ExpPerChallengePowerPerMil":
			data.expPerMil = row.ValueInt64
		}
	}
	data.Amount = max(data.Amount-data.Expired, 1)
	costs, err := optionalTable[wonderCostRow](c, "FeedStaminaConsumption.json")
	if err != nil {
		return nil, err
	}
	for _, row := range costs {
		if row.ChallengeNum == 1 {
			data.costs[row.Rarity] = row.ConsumptionAmount
		}
	}
	items, err := optionalTable[wonderItemRow](c, "FeedSubstitutionItem.json")
	if err != nil {
		return nil, err
	}
	for _, row := range items {
		data.items[row.SubstitutionItemID] = WonderItem{ItemType: row.ItemType, ItemID: row.ItemID, Amount: row.ItemAmount}
	}

	packs, err := optionalTable[wonderPackRow](c, "FeedPlayerPackSetting.json")
	if err != nil {
		return nil, err
	}
	rare, err := optionalTable[wonderSetRow](c, "FeedSharedNPCPack.json")
	if err != nil {
		return nil, err
	}
	bonus, err := optionalTable[wonderSetRow](c, "FeedSharedFreePack.json")
	if err != nil {
		return nil, err
	}
	if len(packs)+len(rare)+len(bonus) == 0 {
		return data, nil
	}
	schedule, err := c.scheduleWindows()
	if err != nil {
		return nil, err
	}
	for _, row := range packs {
		if row.PackSharing == sharedWithFriends {
			data.friendsOnly[row.PackID] = true
		}
		open, closeAt, noClose, ok := schedule(row.ScheduleID)
		if pack, known := c.packs[row.PackID]; !ok || !known || len(pack.Tables) == 0 || row.PackSharing != sharedWithEveryone {
			continue
		}
		data.shared = append(data.shared, WonderPack{PackID: row.PackID, Withheld: row.PackSharingPreventRarities, window: window{open, closeAt, noClose}})
	}
	sortLatestFirst(data.shared)
	convert := func(rows []wonderSetRow, bonus bool) []WonderSet {
		var sets []WonderSet
		for _, row := range rows {
			open, closeAt, noClose, ok := schedule(row.ScheduleID)
			set := WonderSet{CardIDs: append(append([]string(nil), row.PokemonCardIDs...), row.TrainerCardIDs...), ItemIDs: row.SubstitutionItemIDs, ExpansionIDs: row.ExpansionIDsPriority, Weight: row.ProbabilityWeight, Cost: -1, window: window{open, closeAt, noClose}}
			set.Duration = time.Duration(max(row.LuckyFeedDurationMinute, row.FreeFeedDurationMinute)) * time.Minute
			if bonus {
				set.Cost = 0
			} else if row.UseRequiredChallengePower {
				set.Cost = row.RequiredChallengePower
			}
			for _, id := range set.CardIDs {
				if _, known := c.cards[id]; !known {
					ok = false
				}
			}
			if ok && set.Weight > 0 && set.Duration > 0 && len(set.CardIDs)+len(set.ItemIDs) > 0 {
				sets = append(sets, set)
			}
		}
		return sets
	}
	data.rare, data.bonus = convert(rare, false), convert(bonus, true)
	return data, nil
}

func sortLatestFirst(packs []WonderPack) {
	sort.SliceStable(packs, func(i, j int) bool { return packs[i].openAt.After(packs[j].openAt) })
}
