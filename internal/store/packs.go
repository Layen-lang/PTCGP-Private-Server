package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInsufficientResources = errors.New("insufficient local resources")

type PackRuleSlot struct {
	CardID string
	Locked bool
}

type IllegalPackRule struct {
	CardCount       int
	AllowDuplicates bool
	ExpansionIDs    []string
	Rarities        []int
	CardKinds       []string
}

type PackRule struct {
	Mode, TargetPackID, TableKind, Rarity string
	ReturnPackCount                       int
	FreeOpenings                          bool
	FixedSeed                             *int64
	Packs                                 [][]PackRuleSlot
	Illegal                               IllegalPackRule
	UpdatedAt                             time.Time
}

type PackState struct {
	Power, PokeGold int64
	PowerUpdatedAt  time.Time
	// Premium is set while the player holds the pass granting the premium
	// stamina (PremiumPower points, recharging since PremiumUpdatedAt).
	Premium          bool
	PremiumPower     int64
	PremiumUpdatedAt time.Time
}

type OpeningPack struct {
	TableID string
	Cards   []string
}

type PackOpening struct {
	ID, PlayerID, TransactionID, ProductID, PackID, Mode string
	RequestedCount, ReturnedCount                        int
	Seed                                                 int64
	Free                                                 bool
	PowerCost, ExperienceReward, CeilPointReward         int64
	ShineDustReward                                      int64
	Packs                                                []OpeningPack
	CreatedAt                                            time.Time
}

// PackPowerHeal recharges pack stamina before an opening: Duration of
// recharge time bought with PokeGold and ChargerAmount hourglasses.
type PackPowerHeal struct {
	PokeGold, ChargerAmount int64
	ChargerID               string
	Duration                time.Duration
}

const PackHourglassID = "PACK_CHARGER_100030"

type CommitPackOpening struct {
	PremiumRequested *int64
	Heal             PackPowerHeal
	Opening          PackOpening
	CeilGroup        string
	Share            bool
	MaxPower         int64
	HealPeriod       time.Duration
	// Premium is the pass stamina, spent before the normal one.
	Premium                 PremiumPower
	SpecialPackTicketID     string
	SpecialPackTicketAmount int64
	SpecialPackRightWeekKey string
}

func defaultPackRule() PackRule {
	return PackRule{Mode: "official", ReturnPackCount: 1, Illegal: IllegalPackRule{CardCount: 5}}
}

func encodeIllegalFilters(rule IllegalPackRule) (string, string, string, error) {
	expansionIDs, err := json.Marshal(rule.ExpansionIDs)
	if err != nil {
		return "", "", "", err
	}
	rarities, err := json.Marshal(rule.Rarities)
	if err != nil {
		return "", "", "", err
	}
	cardKinds, err := json.Marshal(rule.CardKinds)
	if err != nil {
		return "", "", "", err
	}
	return string(expansionIDs), string(rarities), string(cardKinds), nil
}

func decodeIllegalFilters(rule *IllegalPackRule, expansionIDs, rarities, cardKinds string) error {
	if err := json.Unmarshal([]byte(expansionIDs), &rule.ExpansionIDs); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(rarities), &rule.Rarities); err != nil {
		return err
	}
	return json.Unmarshal([]byte(cardKinds), &rule.CardKinds)
}

// GlobalPackRule returns the single booster rule shared by every local profile.
func (s *Store) GlobalPackRule(ctx context.Context) (PackRule, error) {
	var rule PackRule
	var seed sql.NullInt64
	var free, allowDuplicates int
	var expansionIDs, rarities, cardKinds string
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT mode,target_pack_id,table_kind,rarity,return_pack_count,illegal_card_count,illegal_allow_duplicates,illegal_expansion_ids,illegal_rarities,illegal_card_kinds,free_openings,fixed_seed,updated_at FROM global_pack_rule WHERE singleton=1`).Scan(
		&rule.Mode, &rule.TargetPackID, &rule.TableKind, &rule.Rarity, &rule.ReturnPackCount, &rule.Illegal.CardCount, &allowDuplicates, &expansionIDs, &rarities, &cardKinds, &free, &seed, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPackRule(), nil
	}
	if err != nil {
		return PackRule{}, fmt.Errorf("load global pack rule: %w", err)
	}
	rule.FreeOpenings = free != 0
	rule.Illegal.AllowDuplicates = allowDuplicates != 0
	if err := decodeIllegalFilters(&rule.Illegal, expansionIDs, rarities, cardKinds); err != nil {
		return PackRule{}, fmt.Errorf("load global pack rule filters: %w", err)
	}
	rule.UpdatedAt = time.Unix(updated, 0).UTC()
	if seed.Valid {
		value := seed.Int64
		rule.FixedSeed = &value
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.pack_index,s.slot_index,s.card_id,s.locked FROM global_pack_rule_packs p LEFT JOIN global_pack_rule_slots s ON s.pack_index=p.pack_index ORDER BY p.pack_index,s.slot_index`)
	if err != nil {
		return PackRule{}, fmt.Errorf("load global pack rule slots: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var packIndex int
		var slotIndex sql.NullInt64
		var cardID sql.NullString
		var locked sql.NullInt64
		if err := rows.Scan(&packIndex, &slotIndex, &cardID, &locked); err != nil {
			return PackRule{}, err
		}
		for len(rule.Packs) <= packIndex {
			rule.Packs = append(rule.Packs, nil)
		}
		if slotIndex.Valid {
			for len(rule.Packs[packIndex]) <= int(slotIndex.Int64) {
				rule.Packs[packIndex] = append(rule.Packs[packIndex], PackRuleSlot{})
			}
			rule.Packs[packIndex][slotIndex.Int64] = PackRuleSlot{CardID: cardID.String, Locked: locked.Int64 != 0}
		}
	}
	return rule, rows.Err()
}

// SaveGlobalPackRule atomically replaces the rule consumed by all pack opens.
func (s *Store) SaveGlobalPackRule(ctx context.Context, rule PackRule) error {
	expansionIDs, rarities, cardKinds, err := encodeIllegalFilters(rule.Illegal)
	if err != nil {
		return fmt.Errorf("encode global pack rule filters: %w", err)
	}
	now := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save global pack rule: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO global_pack_rule(singleton,mode,target_pack_id,table_kind,rarity,return_pack_count,illegal_card_count,illegal_allow_duplicates,illegal_expansion_ids,illegal_rarities,illegal_card_kinds,free_openings,fixed_seed,updated_at) VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(singleton) DO UPDATE SET mode=excluded.mode,target_pack_id=excluded.target_pack_id,table_kind=excluded.table_kind,rarity=excluded.rarity,return_pack_count=excluded.return_pack_count,illegal_card_count=excluded.illegal_card_count,illegal_allow_duplicates=excluded.illegal_allow_duplicates,illegal_expansion_ids=excluded.illegal_expansion_ids,illegal_rarities=excluded.illegal_rarities,illegal_card_kinds=excluded.illegal_card_kinds,free_openings=excluded.free_openings,fixed_seed=excluded.fixed_seed,updated_at=excluded.updated_at`, rule.Mode, rule.TargetPackID, rule.TableKind, rule.Rarity, rule.ReturnPackCount, rule.Illegal.CardCount, rule.Illegal.AllowDuplicates, expansionIDs, rarities, cardKinds, rule.FreeOpenings, rule.FixedSeed, now); err != nil {
		return fmt.Errorf("save global pack rule: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM global_pack_rule_packs`); err != nil {
		return err
	}
	for packIndex, slots := range rule.Packs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO global_pack_rule_packs(pack_index) VALUES(?)`, packIndex); err != nil {
			return err
		}
		for slotIndex, slot := range slots {
			if strings.TrimSpace(slot.CardID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO global_pack_rule_slots(pack_index,slot_index,card_id,locked) VALUES(?,?,?,?)`, packIndex, slotIndex, slot.CardID, slot.Locked); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) PackRule(ctx context.Context, playerID string) (PackRule, error) {
	var rule PackRule
	var seed sql.NullInt64
	var free, allowDuplicates int
	var expansionIDs, rarities, cardKinds string
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT mode,target_pack_id,table_kind,rarity,return_pack_count,illegal_card_count,illegal_allow_duplicates,illegal_expansion_ids,illegal_rarities,illegal_card_kinds,free_openings,fixed_seed,updated_at FROM player_pack_rules WHERE player_id=?`, playerID).Scan(
		&rule.Mode, &rule.TargetPackID, &rule.TableKind, &rule.Rarity, &rule.ReturnPackCount, &rule.Illegal.CardCount, &allowDuplicates, &expansionIDs, &rarities, &cardKinds, &free, &seed, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPackRule(), nil
	}
	if err != nil {
		return PackRule{}, fmt.Errorf("load pack rule: %w", err)
	}
	rule.FreeOpenings = free != 0
	rule.Illegal.AllowDuplicates = allowDuplicates != 0
	if err := decodeIllegalFilters(&rule.Illegal, expansionIDs, rarities, cardKinds); err != nil {
		return PackRule{}, fmt.Errorf("load player pack rule filters: %w", err)
	}
	rule.UpdatedAt = time.Unix(updated, 0).UTC()
	if seed.Valid {
		value := seed.Int64
		rule.FixedSeed = &value
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.pack_index,s.slot_index,s.card_id,s.locked FROM player_pack_rule_packs p LEFT JOIN player_pack_rule_slots s ON s.player_id=p.player_id AND s.pack_index=p.pack_index WHERE p.player_id=? ORDER BY p.pack_index,s.slot_index`, playerID)
	if err != nil {
		return PackRule{}, fmt.Errorf("load pack rule slots: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var packIndex int
		var slotIndex sql.NullInt64
		var cardID sql.NullString
		var locked sql.NullInt64
		if err := rows.Scan(&packIndex, &slotIndex, &cardID, &locked); err != nil {
			return PackRule{}, err
		}
		for len(rule.Packs) <= packIndex {
			rule.Packs = append(rule.Packs, nil)
		}
		if slotIndex.Valid {
			for len(rule.Packs[packIndex]) <= int(slotIndex.Int64) {
				rule.Packs[packIndex] = append(rule.Packs[packIndex], PackRuleSlot{})
			}
			rule.Packs[packIndex][slotIndex.Int64] = PackRuleSlot{CardID: cardID.String, Locked: locked.Int64 != 0}
		}
	}
	return rule, rows.Err()
}

func (s *Store) SavePackRule(ctx context.Context, playerID string, rule PackRule) error {
	expansionIDs, rarities, cardKinds, err := encodeIllegalFilters(rule.Illegal)
	if err != nil {
		return fmt.Errorf("encode player pack rule filters: %w", err)
	}
	now := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save pack rule: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO player_pack_rules(player_id,mode,target_pack_id,table_kind,rarity,return_pack_count,illegal_card_count,illegal_allow_duplicates,illegal_expansion_ids,illegal_rarities,illegal_card_kinds,free_openings,fixed_seed,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(player_id) DO UPDATE SET mode=excluded.mode,target_pack_id=excluded.target_pack_id,table_kind=excluded.table_kind,rarity=excluded.rarity,return_pack_count=excluded.return_pack_count,illegal_card_count=excluded.illegal_card_count,illegal_allow_duplicates=excluded.illegal_allow_duplicates,illegal_expansion_ids=excluded.illegal_expansion_ids,illegal_rarities=excluded.illegal_rarities,illegal_card_kinds=excluded.illegal_card_kinds,free_openings=excluded.free_openings,fixed_seed=excluded.fixed_seed,updated_at=excluded.updated_at`, playerID, rule.Mode, rule.TargetPackID, rule.TableKind, rule.Rarity, rule.ReturnPackCount, rule.Illegal.CardCount, rule.Illegal.AllowDuplicates, expansionIDs, rarities, cardKinds, rule.FreeOpenings, rule.FixedSeed, now); err != nil {
		return fmt.Errorf("save pack rule: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM player_pack_rule_packs WHERE player_id=?`, playerID); err != nil {
		return err
	}
	for packIndex, slots := range rule.Packs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_pack_rule_packs(player_id,pack_index) VALUES(?,?)`, playerID, packIndex); err != nil {
			return err
		}
		for slotIndex, slot := range slots {
			if strings.TrimSpace(slot.CardID) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO player_pack_rule_slots(player_id,pack_index,slot_index,card_id,locked) VALUES(?,?,?,?,?)`, playerID, packIndex, slotIndex, slot.CardID, slot.Locked); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PackState(ctx context.Context, playerID string, maxPower int64, healPeriod time.Duration) (PackState, error) {
	var state PackState
	var updated int64
	if err := s.db.QueryRowContext(ctx, `SELECT pack_power,pack_power_updated_at,poke_gold FROM player_pack_state WHERE player_id=?`, playerID).Scan(&state.Power, &updated, &state.PokeGold); err != nil {
		return PackState{}, fmt.Errorf("load pack state: %w", err)
	}
	state.PowerUpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.PowerUpdatedAt = regeneratedPower(state.Power, state.PowerUpdatedAt, s.now().UTC(), maxPower, healPeriod)
	return state, nil
}

func (s *Store) SetPokeGold(ctx context.Context, playerID string, quantity int64) error {
	if quantity < 0 {
		return fmt.Errorf("poke gold must be non-negative")
	}
	// Sets the free Poké Gold; the paid amount is kept.
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM player_pack_state WHERE player_id=?`, playerID).Scan(&exists); err != nil {
		return fmt.Errorf("set poke gold: %w", err)
	}
	if exists != 1 {
		return fmt.Errorf("%w: player %q", ErrNotFound, playerID)
	}
	if err := s.SetCurrency(ctx, playerID, PokeGoldFreeID, quantity); err != nil {
		return fmt.Errorf("set poke gold: %w", err)
	}
	return s.SyncPokeGold(ctx, playerID)
}

func (s *Store) ExchangePackPoints(ctx context.Context, playerID, transactionID, groupID, cardID string, amount, unitCost int64) (int64, bool, error) {
	if transactionID == "" || groupID == "" || cardID == "" || amount <= 0 || unitCost <= 0 {
		return 0, false, fmt.Errorf("%w: invalid pack point exchange", ErrRuleViolation)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var existingCard, existingGroup string
	var existingAmount int64
	err = tx.QueryRowContext(ctx, `SELECT group_id,card_id,amount FROM pack_shop_exchanges WHERE player_id=? AND transaction_id=?`, playerID, transactionID).Scan(&existingGroup, &existingCard, &existingAmount)
	if err == nil {
		if existingGroup != groupID || existingCard != cardID || existingAmount != amount {
			return 0, false, fmt.Errorf("%w: transaction payload changed", ErrRuleViolation)
		}
		var remaining int64
		if err := tx.QueryRowContext(ctx, `SELECT quantity FROM player_pack_ceil_points WHERE player_id=? AND group_id=?`, playerID, groupID).Scan(&remaining); err != nil {
			return 0, false, err
		}
		return remaining, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	cost := amount * unitCost
	result, err := tx.ExecContext(ctx, `UPDATE player_pack_ceil_points SET quantity=quantity-? WHERE player_id=? AND group_id=? AND quantity>=?`, cost, playerID, groupID, cost)
	if err != nil {
		return 0, false, err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return 0, false, ErrInsufficientInventory
	}
	now := s.now().UTC().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO player_cards(player_id,card_id,quantity,first_received_at,last_received_at) VALUES(?,?,?,?,?) ON CONFLICT(player_id,card_id) DO UPDATE SET quantity=quantity+excluded.quantity,last_received_at=excluded.last_received_at`, playerID, cardID, amount, now, now); err != nil {
		return 0, false, err
	}
	if err := addCardInAccountLanguage(ctx, tx, playerID, cardID, amount); err != nil {
		return 0, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
		return 0, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pack_shop_exchanges(player_id,transaction_id,group_id,card_id,amount,cost,created_at) VALUES(?,?,?,?,?,?,?)`, playerID, transactionID, groupID, cardID, amount, cost, now); err != nil {
		return 0, false, err
	}
	var remaining int64
	if err := tx.QueryRowContext(ctx, `SELECT quantity FROM player_pack_ceil_points WHERE player_id=? AND group_id=?`, playerID, groupID).Scan(&remaining); err != nil {
		return 0, false, err
	}
	return remaining, false, tx.Commit()
}

func (s *Store) CommitPackOpening(ctx context.Context, input CommitPackOpening) (PackOpening, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PackOpening{}, false, fmt.Errorf("begin pack opening: %w", err)
	}
	defer tx.Rollback()
	if existing, err := loadPackOpening(ctx, tx, input.Opening.PlayerID, input.Opening.TransactionID); err == nil {
		return existing, true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return PackOpening{}, false, err
	}

	now := s.now().UTC()
	opening := input.Opening
	opening.ID, err = randomUUID()
	if err != nil {
		return PackOpening{}, false, err
	}
	opening.CreatedAt = now
	if input.SpecialPackTicketAmount < 0 || (input.SpecialPackTicketAmount > 0 && input.SpecialPackTicketID == "") {
		return PackOpening{}, false, fmt.Errorf("%w: invalid special pack ticket cost", ErrRuleViolation)
	}
	if input.SpecialPackRightWeekKey != "" {
		flagKey := "unpack_right:" + input.SpecialPackRightWeekKey
		var used int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM player_flags WHERE player_id=? AND namespace='special_pack' AND flag_key=? AND flag_value<>0`, opening.PlayerID, flagKey).Scan(&used)
		if err == nil {
			return PackOpening{}, false, ErrInsufficientResources
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return PackOpening{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at) VALUES(?,'special_pack',?,1,?)`, opening.PlayerID, flagKey, now.Unix()); err != nil {
			return PackOpening{}, false, err
		}
	}
	if input.SpecialPackTicketAmount > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE player_items SET quantity=quantity-? WHERE player_id=? AND item_kind='special_pack_ticket' AND item_id=? AND quantity>=?`, input.SpecialPackTicketAmount, opening.PlayerID, input.SpecialPackTicketID, input.SpecialPackTicketAmount)
		if err != nil {
			return PackOpening{}, false, err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			return PackOpening{}, false, ErrInsufficientResources
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM player_items WHERE player_id=? AND item_kind='special_pack_ticket' AND item_id=? AND quantity=0`, opening.PlayerID, input.SpecialPackTicketID); err != nil {
			return PackOpening{}, false, err
		}
	}
	if !opening.Free {
		cost := opening.PowerCost
		var err error
		if input.PremiumRequested != nil {
			amount := *input.PremiumRequested
			if amount < 0 || amount > cost {
				return PackOpening{}, false, ErrRuleViolation
			}
			if amount > 0 {
				err = spendPremiumPackPower(ctx, tx, opening.PlayerID, amount, input.Premium.Max, input.Premium.Period, now)
			}
			cost -= amount
		} else {
			cost, err = spendPremiumPower(ctx, tx, opening.PlayerID, input.Premium, cost, now)
		}
		if err != nil {
			return PackOpening{}, false, err
		}
		var power, updated int64
		if err := tx.QueryRowContext(ctx, `SELECT pack_power,pack_power_updated_at FROM player_pack_state WHERE player_id=?`, opening.PlayerID).Scan(&power, &updated); err != nil {
			return PackOpening{}, false, fmt.Errorf("load pack resources: %w", err)
		}
		power, anchor := chargedPower(power, time.Unix(updated, 0).UTC(), now, input.MaxPower, input.HealPeriod, input.Heal.Duration)
		if power < cost {
			return PackOpening{}, false, ErrInsufficientResources
		}
		wasFull := power >= input.MaxPower
		power -= cost
		if wasFull && power < input.MaxPower {
			// Recharging starts when the stamina drops below its limit.
			anchor = now
		}
		if _, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET pack_power=?,pack_power_updated_at=? WHERE player_id=?`, power, anchor.Unix(), opening.PlayerID); err != nil {
			return PackOpening{}, false, err
		}
		if err := spendPokeGold(ctx, tx, opening.PlayerID, input.Heal.PokeGold); err != nil {
			if errors.Is(err, ErrInsufficientInventory) {
				return PackOpening{}, false, ErrInsufficientResources
			}
			return PackOpening{}, false, err
		}
		if input.Heal.ChargerAmount > 0 {
			result, err := tx.ExecContext(ctx, `UPDATE player_items SET quantity=quantity-? WHERE player_id=? AND item_kind='pack_power_charger' AND item_id=? AND quantity>=?`, input.Heal.ChargerAmount, opening.PlayerID, input.Heal.ChargerID, input.Heal.ChargerAmount)
			if err != nil {
				return PackOpening{}, false, err
			}
			if changed, _ := result.RowsAffected(); changed != 1 {
				return PackOpening{}, false, ErrInsufficientResources
			}
		}
	}
	if err := insertPackOpening(ctx, tx, &opening, now); err != nil {
		return PackOpening{}, false, err
	}
	for _, pack := range opening.Packs {
		for _, cardID := range pack.Cards {
			if _, err := tx.ExecContext(ctx, `INSERT INTO player_cards(player_id,card_id,quantity,first_received_at,last_received_at) VALUES(?,?,1,?,?) ON CONFLICT(player_id,card_id) DO UPDATE SET quantity=quantity+1,last_received_at=excluded.last_received_at`, opening.PlayerID, cardID, now.Unix(), now.Unix()); err != nil {
				return PackOpening{}, false, err
			}
			if err := addCardInAccountLanguage(ctx, tx, opening.PlayerID, cardID, 1); err != nil {
				return PackOpening{}, false, err
			}
		}
	}
	if opening.ShineDustReward > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_currencies(player_id,currency_id,quantity) VALUES(?,?,?) ON CONFLICT(player_id,currency_id) DO UPDATE SET quantity=quantity+excluded.quantity`, opening.PlayerID, "SHINEDUST", opening.ShineDustReward); err != nil {
			return PackOpening{}, false, err
		}
	}
	if input.CeilGroup != "" && opening.CeilPointReward > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_pack_ceil_points(player_id,group_id,quantity) VALUES(?,?,?) ON CONFLICT(player_id,group_id) DO UPDATE SET quantity=quantity+excluded.quantity`, opening.PlayerID, input.CeilGroup, opening.CeilPointReward); err != nil {
			return PackOpening{}, false, err
		}
	}
	cardCount := 0
	for _, pack := range opening.Packs {
		cardCount += len(pack.Cards)
	}
	for eventType, quantity := range map[string]int{"packs_opened": len(opening.Packs), "cards_received": cardCount} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_mission_counters(player_id,event_type,quantity) VALUES(?,?,?) ON CONFLICT(player_id,event_type) DO UPDATE SET quantity=quantity+excluded.quantity`, opening.PlayerID, eventType, quantity); err != nil {
			return PackOpening{}, false, err
		}
	}
	if input.Share {
		entryID, err := randomUUID()
		if err != nil {
			return PackOpening{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_entries(entry_id,player_id,opening_id,created_at) VALUES(?,?,?,?)`, entryID, opening.PlayerID, opening.ID, now.Unix()); err != nil {
			return PackOpening{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET experience=experience+?,state_version=state_version+1,updated_at=? WHERE player_id=?`, opening.ExperienceReward, now.Unix(), opening.PlayerID); err != nil {
		return PackOpening{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return PackOpening{}, false, fmt.Errorf("commit pack opening: %w", err)
	}
	opening.ReturnedCount = len(opening.Packs)
	return opening, false, nil
}

// RegisterPackOpening records an already-granted opening so follow-up APIs,
// such as Feed.ShareV1, can resolve its transaction without granting cards or
// progression a second time.
func (s *Store) RegisterPackOpening(ctx context.Context, opening PackOpening) (PackOpening, bool, error) {
	if opening.PlayerID == "" || opening.TransactionID == "" || opening.PackID == "" || len(opening.Packs) == 0 {
		return PackOpening{}, false, fmt.Errorf("%w: invalid pack opening", ErrRuleViolation)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PackOpening{}, false, fmt.Errorf("begin register pack opening: %w", err)
	}
	defer tx.Rollback()
	if existing, err := loadPackOpening(ctx, tx, opening.PlayerID, opening.TransactionID); err == nil {
		return existing, true, tx.Commit()
	} else if !errors.Is(err, ErrNotFound) {
		return PackOpening{}, false, err
	}
	if opening.RequestedCount <= 0 {
		opening.RequestedCount = len(opening.Packs)
	}
	if opening.Mode == "" {
		opening.Mode = "official"
	}
	if err := insertPackOpening(ctx, tx, &opening, s.now().UTC()); err != nil {
		return PackOpening{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return PackOpening{}, false, fmt.Errorf("commit register pack opening: %w", err)
	}
	return opening, false, nil
}

func insertPackOpening(ctx context.Context, tx *sql.Tx, opening *PackOpening, now time.Time) error {
	if opening.ID == "" {
		id, err := randomUUID()
		if err != nil {
			return err
		}
		opening.ID = id
	}
	opening.CreatedAt = now
	opening.ReturnedCount = len(opening.Packs)
	if _, err := tx.ExecContext(ctx, `INSERT INTO pack_openings(opening_id,player_id,transaction_id,product_id,pack_id,requested_count,returned_count,mode,seed,free_opening,power_cost,experience_reward,ceil_point_reward,shine_dust_reward,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, opening.ID, opening.PlayerID, opening.TransactionID, opening.ProductID, opening.PackID, opening.RequestedCount, opening.ReturnedCount, opening.Mode, opening.Seed, opening.Free, opening.PowerCost, opening.ExperienceReward, opening.CeilPointReward, opening.ShineDustReward, now.Unix()); err != nil {
		return fmt.Errorf("insert pack opening: %w", err)
	}
	for packIndex, pack := range opening.Packs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pack_opening_packs(opening_id,pack_index,pack_table_id) VALUES(?,?,?)`, opening.ID, packIndex, pack.TableID); err != nil {
			return err
		}
		for slotIndex, cardID := range pack.Cards {
			if _, err := tx.ExecContext(ctx, `INSERT INTO pack_opening_cards(opening_id,pack_index,slot_index,card_id) VALUES(?,?,?,?)`, opening.ID, packIndex, slotIndex, cardID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) PackHistory(ctx context.Context, playerID string, limit int) ([]PackOpening, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT transaction_id FROM pack_openings WHERE player_id=? ORDER BY created_at DESC LIMIT ?`, playerID, limit)
	if err != nil {
		return nil, fmt.Errorf("list pack history: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	var result []PackOpening
	for _, id := range ids {
		opening, err := loadPackOpening(ctx, s.db, playerID, id)
		if err != nil {
			return nil, err
		}
		result = append(result, opening)
	}
	return result, rows.Err()
}

func loadPackOpening(ctx context.Context, query rowQueryer, playerID, transactionID string) (PackOpening, error) {
	var opening PackOpening
	var free int
	var created int64
	err := query.QueryRowContext(ctx, `SELECT opening_id,player_id,transaction_id,product_id,pack_id,requested_count,returned_count,mode,seed,free_opening,power_cost,experience_reward,ceil_point_reward,shine_dust_reward,created_at FROM pack_openings WHERE player_id=? AND transaction_id=?`, playerID, transactionID).Scan(&opening.ID, &opening.PlayerID, &opening.TransactionID, &opening.ProductID, &opening.PackID, &opening.RequestedCount, &opening.ReturnedCount, &opening.Mode, &opening.Seed, &free, &opening.PowerCost, &opening.ExperienceReward, &opening.CeilPointReward, &opening.ShineDustReward, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return PackOpening{}, ErrNotFound
	}
	if err != nil {
		return PackOpening{}, fmt.Errorf("load pack opening: %w", err)
	}
	opening.Free = free != 0
	opening.CreatedAt = time.Unix(created, 0).UTC()
	rows, err := query.QueryContext(ctx, `SELECT p.pack_index,p.pack_table_id,c.slot_index,c.card_id FROM pack_opening_packs p LEFT JOIN pack_opening_cards c ON c.opening_id=p.opening_id AND c.pack_index=p.pack_index WHERE p.opening_id=? ORDER BY p.pack_index,c.slot_index`, opening.ID)
	if err != nil {
		return PackOpening{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var packIndex int
		var tableID string
		var slotIndex sql.NullInt64
		var cardID sql.NullString
		if err := rows.Scan(&packIndex, &tableID, &slotIndex, &cardID); err != nil {
			return PackOpening{}, err
		}
		for len(opening.Packs) <= packIndex {
			opening.Packs = append(opening.Packs, OpeningPack{})
		}
		opening.Packs[packIndex].TableID = tableID
		if slotIndex.Valid {
			opening.Packs[packIndex].Cards = append(opening.Packs[packIndex].Cards, cardID.String)
		}
	}
	return opening, rows.Err()
}

type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func regeneratedPower(value int64, updatedAt, now time.Time, maximum int64, period time.Duration) (int64, time.Time) {
	if value >= maximum || period <= 0 || now.Before(updatedAt) {
		return minInt64(value, maximum), updatedAt
	}
	steps := int64(now.Sub(updatedAt) / period)
	if steps <= 0 {
		return value, updatedAt
	}
	value = minInt64(maximum, value+steps)
	return value, updatedAt.Add(time.Duration(steps) * period)
}

// chargedPower regenerates pack stamina up to its limit, then adds the bought
// recharge time. Bought time also counts the progress toward the next point
// and can exceed the limit, as when opening ten packs at once. It returns the
// stamina and the time its current recharge started.
func chargedPower(value int64, updatedAt, now time.Time, maximum int64, period, heal time.Duration) (int64, time.Time) {
	value, anchor := regeneratedPower(value, updatedAt, now, maximum, period)
	if value >= maximum || anchor.After(now) {
		anchor = now
	}
	if heal <= 0 || period <= 0 {
		return value, anchor
	}
	total := now.Sub(anchor) + heal
	value += int64(total / period)
	return value, now.Add(-(total % period))
}

// spendPremiumPower spends the premium pass stamina first, as its
// ConsumePriority says, and returns the cost left for the normal stamina.
func spendPremiumPower(ctx context.Context, tx *sql.Tx, playerID string, premium PremiumPower, cost int64, now time.Time) (int64, error) {
	if cost <= 0 {
		return cost, nil
	}
	active, err := holdsAnyPass(ctx, tx, playerID, premium.PassIDs)
	if err != nil || !active {
		return cost, err
	}
	var power, updated int64
	if err := tx.QueryRowContext(ctx, `SELECT premium_pack_power,premium_pack_power_updated_at FROM player_pack_state WHERE player_id=?`, playerID).Scan(&power, &updated); err != nil {
		return 0, fmt.Errorf("load premium pack stamina: %w", err)
	}
	power, anchor := regeneratedPower(power, time.Unix(updated, 0).UTC(), now, premium.Max, premium.Period)
	used := minInt64(power, cost)
	if used == 0 {
		return cost, nil
	}
	if power >= premium.Max {
		// Recharging starts when the stamina drops below its limit.
		anchor = now
	}
	if _, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET premium_pack_power=?,premium_pack_power_updated_at=? WHERE player_id=?`, power-used, anchor.Unix(), playerID); err != nil {
		return 0, fmt.Errorf("spend premium pack stamina: %w", err)
	}
	return cost - used, nil
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// WalletPokeGold returns the free and paid Poké Gold shown by the wallet REST
// endpoint. A server bound to an emulator serves the profile selected for that
// serial, as gRPC authorization does; otherwise the profile is found from the
// device behind the BaaS user identifier (BaaSUserID). found is false when no
// profile matches.
func (s *Store) WalletPokeGold(ctx context.Context, emulatorSerial, baasUserID string) (PokeGoldBalance, bool, error) {
	if emulatorSerial == "" {
		return s.PokeGoldForBaaSUser(ctx, baasUserID)
	}
	var playerID string
	err := s.db.QueryRowContext(ctx, `SELECT player_id FROM emulator_profiles WHERE serial=? AND active=1 AND player_id IS NOT NULL`, emulatorSerial).Scan(&playerID)
	if errors.Is(err, sql.ErrNoRows) {
		return PokeGoldBalance{}, false, nil
	}
	if err != nil {
		return PokeGoldBalance{}, false, fmt.Errorf("load emulator profile: %w", err)
	}
	return s.pokeGoldBalance(ctx, playerID)
}

// PokeGoldForBaaSUser returns the Poké Gold of the profile that the device
// behind a BaaS user identifier plays (BaaSUserID).
func (s *Store) PokeGoldForBaaSUser(ctx context.Context, baasUserID string) (PokeGoldBalance, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_account,COALESCE(authorized_player_id,'') FROM devices`)
	if err != nil {
		return PokeGoldBalance{}, false, fmt.Errorf("list devices: %w", err)
	}
	var device, authorized string
	for rows.Next() {
		var account, player string
		if err := rows.Scan(&account, &player); err != nil {
			rows.Close()
			return PokeGoldBalance{}, false, err
		}
		if BaaSUserID(account) == baasUserID {
			device, authorized = account, player
			break
		}
	}
	if err := rows.Close(); err != nil {
		return PokeGoldBalance{}, false, err
	}
	if device == "" {
		return PokeGoldBalance{}, false, nil
	}
	playerID := authorized
	if active, err := s.ActivePlayer(ctx, device); err == nil {
		playerID = active.ID
	} else if !errors.Is(err, ErrNotFound) {
		return PokeGoldBalance{}, false, err
	}
	if playerID == "" {
		return PokeGoldBalance{}, false, nil
	}
	return s.pokeGoldBalance(ctx, playerID)
}
