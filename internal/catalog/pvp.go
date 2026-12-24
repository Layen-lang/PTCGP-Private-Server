package catalog

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// PvpDeck is a deck defined by master data: a rental deck or a ranked bot.
type PvpDeck struct {
	ID       string
	Cards    []string
	Energies []int32
	ShieldID string
	PlayMat  string
	CoinID   string
	// Bot profile.
	Name      string
	IconID    string
	Level     int64
	MessageID string
	EmblemIDs []string
}

// RankSeason is one ranked-match season.
type RankSeason struct {
	ID            string
	BotGroupID    string
	OpenAt        time.Time
	CloseAt       time.Time
	NoClose       bool
	ResultOpenAt  time.Time
	ResultCloseAt time.Time // Zero for a result announcement without an end.
	Ranks         []SeasonRank
}

// SeasonRank is a rank band of a season, ordered by Order.
type SeasonRank struct {
	ID         string
	Order      int
	MainRank   int32
	SubRank    int32
	MinPoint   int64
	MaxPoint   int64
	WinPoint   int64
	LosePoint  int64
	Relegation bool
	WinBonus   []int64
	// End-of-season rewards for a final rank without a ranking place.
	RewardIDs []string
	EmblemID  string
}

// EmblemEvent is one emblem (versus event) battle.
type EmblemEvent struct {
	ID         string
	Name       string
	DeckRuleID string
	OpenAt     time.Time
	CloseAt    time.Time
	NoClose    bool
	Steps      []EmblemEventStep
	ExpReward  int64
	// DropRewardIDs may drop after a win (PvpBattleReward probabilities).
	DropRewardIDs []string
}

// EmblemEventStep is a win threshold of an emblem event.
type EmblemEventStep struct {
	ID            string
	EmblemItemID  string
	Threshold     int64
	ThresholdType int32
	StepType      int32
	RewardIDs     []string
}

// PvpReward is one PvpBattleReward row: an item, granted with a probability.
type PvpReward struct {
	ItemType          int
	ItemID            string
	Amount            int64
	ProbabilityPerMil int
}

// PvpData is the master data used by local PvP.
type PvpData struct {
	RentalDecks  map[string]PvpDeck
	BotDecks     map[string]PvpDeck
	BotGroups    map[string][]string
	Seasons      []RankSeason
	EmblemEvents []EmblemEvent
	CasualExp    map[int32]int64
	RankExp      int64
	Rewards      map[string][]PvpReward
}

type pvpDeckRow struct {
	RentalDeckID     string
	BotDeckID        string
	EnergyType       []int32
	DeckShield       string
	PlayMat          string
	CoinSkin         string
	BotNameMSID      string
	ProfileIcon      string
	ProfileLevel     int64
	ProfileMessageID string
	ProfileEmblems   []string
}

type pvpDeckCardRow struct {
	CardID       string
	RentalDeckID string
	PvpBotDeckID string
}

type scheduleRow struct {
	ScheduleID string
	OpenAt     []json.RawMessage
	CloseAt    []json.RawMessage
	IsNoClose  bool
}

type pvpSeasonRow struct {
	SeasonID         string
	BotGroupID       string
	ScheduleID       string
	ResultScheduleID string
	Cancelled        bool
}

type pvpSeasonRankRow struct {
	RankMatchSeasonRankID string
	SeasonID              string
	Order                 int
	MainRank, SubRank     int32
	RangeMinPoint         int64
	RangeMaxPoint         int64
	WinPoint, LosePoint   int64
	Relegation            bool
	RankMatchWinBonusID   string
}

type pvpWinBonusRow struct {
	PvpRankMatchWinBonusID string
	Point                  []int64
}

type pvpEmblemEventRow struct {
	EmblemEventID string
	NameMSID      string
	PvpDeckRuleID string
	ScheduleID    string
	Steps         []string
	Exp           int64
	Rewards       []string
}

type pvpEmblemStepRow struct {
	EmblemEventStepID string
	EmblemItemID      string
	Threshold         int64
	ThresholdType     int32
	StepType          int32
	Rewards           []string
}

type pvpRewardRow struct {
	RewardID          string
	ItemType          int
	ItemID            string
	Amount            int64
	ProbabilityPerMil int
}

type pvpRankRewardRow struct {
	SeasonRankID string
	EmblemID     string
	RewardIDs    []string
	RankingMax   int64
}

type pvpCasualRow struct {
	PvpCasualType int32
	Exp           int64
}

type pvpBotGroupRow struct {
	BotDeck     string
	PvpBotGroup string
}

type pvpRankSettingRow struct {
	ID  string
	Exp int64
}

// Pvp loads the local PvP master data on first use.
func (c *Catalog) Pvp() (*PvpData, error) {
	c.pvpOnce.Do(func() { c.pvp, c.pvpErr = c.loadPvp() })
	return c.pvp, c.pvpErr
}

func (c *Catalog) loadPvp() (*PvpData, error) {
	data := &PvpData{RentalDecks: map[string]PvpDeck{}, BotDecks: map[string]PvpDeck{}, BotGroups: map[string][]string{}, CasualExp: map[int32]int64{}, Rewards: map[string][]PvpReward{}}
	rewardRows, err := readLocalized[pvpRewardRow](c, "PvpBattleReward.json")
	if err != nil {
		return nil, err
	}
	for _, row := range rewardRows {
		data.Rewards[row.RewardID] = append(data.Rewards[row.RewardID], PvpReward{ItemType: row.ItemType, ItemID: row.ItemID, Amount: row.Amount, ProbabilityPerMil: row.ProbabilityPerMil})
	}
	// Local profiles have no worldwide ranking: a final rank gets the rewards
	// listed without a ranking place.
	rankRewards := map[string]pvpRankRewardRow{}
	rankRewardRows, err := readLocalized[pvpRankRewardRow](c, "RankMatchBattleRewards.json")
	if err != nil {
		return nil, err
	}
	for _, row := range rankRewardRows {
		if row.RankingMax == 0 {
			rankRewards[row.SeasonRankID] = row
		}
	}
	for _, table := range []string{"RentalDeck.json", "RentalDeckV2.json", "PvpBotDeck.json"} {
		rows, err := readLocalized[pvpDeckRow](c, table)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			deck := PvpDeck{Energies: row.EnergyType, ShieldID: row.DeckShield, PlayMat: row.PlayMat, CoinID: row.CoinSkin}
			if row.BotDeckID != "" {
				deck.ID, deck.Name, deck.IconID, deck.Level, deck.MessageID, deck.EmblemIDs = row.BotDeckID, localized(row.BotNameMSID), row.ProfileIcon, row.ProfileLevel, row.ProfileMessageID, row.ProfileEmblems
				data.BotDecks[deck.ID] = deck
			} else if row.RentalDeckID != "" {
				deck.ID = row.RentalDeckID
				data.RentalDecks[deck.ID] = deck
			}
		}
	}
	for _, table := range []string{"RentalDeckCard.json", "RentalDeckV2Card.json", "PvpBotDeckCard.json"} {
		rows, err := readLocalized[pvpDeckCardRow](c, table)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.PvpBotDeckID != "" {
				deck := data.BotDecks[row.PvpBotDeckID]
				deck.Cards = append(deck.Cards, row.CardID)
				data.BotDecks[row.PvpBotDeckID] = deck
			} else if deck, ok := data.RentalDecks[row.RentalDeckID]; ok {
				deck.Cards = append(deck.Cards, row.CardID)
				data.RentalDecks[row.RentalDeckID] = deck
			}
		}
	}
	groups, err := readLocalized[pvpBotGroupRow](c, "PvpBotGroupDeck.json")
	if err != nil {
		return nil, err
	}
	for _, row := range groups {
		data.BotGroups[row.PvpBotGroup] = append(data.BotGroups[row.PvpBotGroup], row.BotDeck)
	}

	window, err := c.scheduleWindows()
	if err != nil {
		return nil, err
	}

	bonuses := map[string][]int64{}
	bonusRows, err := readLocalized[pvpWinBonusRow](c, "PvpRankMatchWinBonus.json")
	if err != nil {
		return nil, err
	}
	for _, row := range bonusRows {
		bonuses[row.PvpRankMatchWinBonusID] = row.Point
	}
	ranks := map[string][]SeasonRank{}
	rankRows, err := readLocalized[pvpSeasonRankRow](c, "PvpRankMatchSeasonRank.json")
	if err != nil {
		return nil, err
	}
	for _, row := range rankRows {
		ranks[row.SeasonID] = append(ranks[row.SeasonID], SeasonRank{ID: row.RankMatchSeasonRankID, Order: row.Order, MainRank: row.MainRank, SubRank: row.SubRank, MinPoint: row.RangeMinPoint, MaxPoint: row.RangeMaxPoint, WinPoint: row.WinPoint, LosePoint: row.LosePoint, Relegation: row.Relegation, WinBonus: bonuses[row.RankMatchWinBonusID], RewardIDs: rankRewards[row.RankMatchSeasonRankID].RewardIDs, EmblemID: rankRewards[row.RankMatchSeasonRankID].EmblemID})
	}
	seasons, err := readLocalized[pvpSeasonRow](c, "PvpRankMatchSeason.json")
	if err != nil {
		return nil, err
	}
	for _, row := range seasons {
		open, closeAt, noClose, ok := window(row.ScheduleID)
		if row.Cancelled || !ok || len(ranks[row.SeasonID]) == 0 {
			continue
		}
		seasonRanks := ranks[row.SeasonID]
		sort.Slice(seasonRanks, func(i, j int) bool { return seasonRanks[i].Order < seasonRanks[j].Order })
		season := RankSeason{ID: row.SeasonID, BotGroupID: row.BotGroupID, OpenAt: open, CloseAt: closeAt, NoClose: noClose, Ranks: seasonRanks}
		if start, end, unbounded, ok := window(row.ResultScheduleID); ok {
			season.ResultOpenAt = start
			if !unbounded {
				season.ResultCloseAt = end
			}
		}
		data.Seasons = append(data.Seasons, season)
	}
	sort.Slice(data.Seasons, func(i, j int) bool { return data.Seasons[i].OpenAt.Before(data.Seasons[j].OpenAt) })

	steps := map[string]EmblemEventStep{}
	stepRows, err := readLocalized[pvpEmblemStepRow](c, "EmblemEventStep.json")
	if err != nil {
		return nil, err
	}
	for _, row := range stepRows {
		steps[row.EmblemEventStepID] = EmblemEventStep{ID: row.EmblemEventStepID, EmblemItemID: row.EmblemItemID, Threshold: row.Threshold, ThresholdType: row.ThresholdType, StepType: row.StepType, RewardIDs: row.Rewards}
	}
	events, err := readLocalized[pvpEmblemEventRow](c, "PvpEmblemEventBattle.json")
	if err != nil {
		return nil, err
	}
	for _, row := range events {
		open, closeAt, noClose, ok := window(row.ScheduleID)
		if !ok {
			continue
		}
		event := EmblemEvent{ID: row.EmblemEventID, Name: localized(row.NameMSID), DeckRuleID: row.PvpDeckRuleID, OpenAt: open, CloseAt: closeAt, NoClose: noClose, ExpReward: row.Exp, DropRewardIDs: row.Rewards}
		for _, id := range row.Steps {
			if step, ok := steps[id]; ok {
				event.Steps = append(event.Steps, step)
			}
		}
		data.EmblemEvents = append(data.EmblemEvents, event)
	}
	sort.Slice(data.EmblemEvents, func(i, j int) bool { return data.EmblemEvents[i].OpenAt.Before(data.EmblemEvents[j].OpenAt) })

	casual, err := readLocalized[pvpCasualRow](c, "PvpCasualBattle.json")
	if err != nil {
		return nil, err
	}
	for _, row := range casual {
		data.CasualExp[row.PvpCasualType] = row.Exp
	}
	settings, err := readLocalized[pvpRankSettingRow](c, "PvpRankMatchBattleSetting.json")
	if err != nil {
		return nil, err
	}
	for _, row := range settings {
		if row.ID == "RANKMATCH_SETTING" {
			data.RankExp = row.Exp
		}
	}
	return data, nil
}

// scheduleWindows returns the lookup of Schedule.json: opening time, closing
// time, whether it never closes, and whether the schedule exists.
func (c *Catalog) scheduleWindows() (func(id string) (time.Time, time.Time, bool, bool), error) {
	rows, err := readLocalized[scheduleRow](c, "Schedule.json")
	if err != nil {
		return nil, err
	}
	schedules := make(map[string]scheduleRow, len(rows))
	for _, row := range rows {
		schedules[row.ScheduleID] = row
	}
	return func(id string) (time.Time, time.Time, bool, bool) {
		row, ok := schedules[id]
		if !ok {
			return time.Time{}, time.Time{}, false, false
		}
		open, openErr := scheduleTime(row.OpenAt)
		closeAt, closeErr := scheduleTime(row.CloseAt)
		if openErr != nil || (closeErr != nil && !row.IsNoClose) {
			return time.Time{}, time.Time{}, false, false
		}
		return open, closeAt, row.IsNoClose, true
	}, nil
}

// scheduleTime decodes the first element of a schedule time: a MessagePack
// timestamp extension (type -1) exported as {"$data": hex, "$ext": -1}.
func scheduleTime(values []json.RawMessage) (time.Time, error) {
	if len(values) == 0 {
		return time.Time{}, fmt.Errorf("empty schedule time")
	}
	var ext struct {
		Data string `json:"$data"`
		Ext  int    `json:"$ext"`
	}
	if err := json.Unmarshal(values[0], &ext); err != nil || ext.Ext != -1 {
		return time.Time{}, fmt.Errorf("unsupported schedule time %s", values[0])
	}
	raw, err := hex.DecodeString(strings.TrimSpace(ext.Data))
	if err != nil {
		return time.Time{}, err
	}
	switch len(raw) {
	case 4:
		return time.Unix(int64(binary.BigEndian.Uint32(raw)), 0).UTC(), nil
	case 8:
		value := binary.BigEndian.Uint64(raw)
		return time.Unix(int64(value&0x3ffffffff), int64(value>>34)).UTC(), nil
	case 12:
		return time.Unix(int64(binary.BigEndian.Uint64(raw[4:])), int64(binary.BigEndian.Uint32(raw[:4]))).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid schedule timestamp length %d", len(raw))
}

// ActiveSeason returns the ranked season open at `now`, if any.
func (d *PvpData) ActiveSeason(now time.Time) (RankSeason, bool) {
	for i := len(d.Seasons) - 1; i >= 0; i-- {
		season := d.Seasons[i]
		if !now.Before(season.OpenAt) && (season.NoClose || now.Before(season.CloseAt)) {
			return season, true
		}
	}
	return RankSeason{}, false
}

// ResultSeason returns the most recently announced results still visible at now.
func (d *PvpData) ResultSeason(now time.Time) (RankSeason, bool) {
	var selected RankSeason
	for _, season := range d.Seasons {
		if season.ResultOpenAt.IsZero() || now.Before(season.ResultOpenAt) {
			continue
		}
		if !season.ResultCloseAt.IsZero() && !now.Before(season.ResultCloseAt) {
			continue
		}
		if season.ResultOpenAt.After(selected.ResultOpenAt) {
			selected = season
		}
	}
	return selected, !selected.ResultOpenAt.IsZero()
}

// ActiveEmblemEvents returns the emblem events open at `now`.
func (d *PvpData) ActiveEmblemEvents(now time.Time) []EmblemEvent {
	var active []EmblemEvent
	for _, event := range d.EmblemEvents {
		if !now.Before(event.OpenAt) && (event.NoClose || now.Before(event.CloseAt)) {
			active = append(active, event)
		}
	}
	return active
}

// Rank returns the season rank for a point total.
func (s RankSeason) Rank(points int64) SeasonRank {
	if len(s.Ranks) == 0 {
		return SeasonRank{}
	}
	current := s.Ranks[0]
	for _, rank := range s.Ranks {
		if points >= rank.MinPoint {
			current = rank
		}
	}
	return current
}

// CurrentSeason returns the open ranked season, or else the latest season
// that has started, so local ranked play keeps working between seasons.
func (d *PvpData) CurrentSeason(now time.Time) (RankSeason, bool) {
	if season, ok := d.ActiveSeason(now); ok {
		return season, true
	}
	for i := len(d.Seasons) - 1; i >= 0; i-- {
		if !now.Before(d.Seasons[i].OpenAt) {
			return d.Seasons[i], true
		}
	}
	if len(d.Seasons) > 0 {
		return d.Seasons[0], true
	}
	return RankSeason{}, false
}
