package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"
)

func (s *Store) SharePackOpening(ctx context.Context, playerID, transactionID string) error {
	var openingID string
	if err := s.db.QueryRowContext(ctx, `SELECT opening_id FROM pack_openings WHERE player_id=? AND transaction_id=?`, playerID, transactionID).Scan(&openingID); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: pack transaction", ErrNotFound)
	} else if err != nil {
		return err
	}
	entryID, err := randomUUID()
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO feed_entries(entry_id,player_id,opening_id,created_at) VALUES(?,?,?,?)`, entryID, playerID, openingID, s.now().UTC().Unix())
	return err
}

func (s *Store) StartSoloBattle(ctx context.Context, playerID, battleID string) (string, error) {
	if battleID == "" {
		return "", fmt.Errorf("battle ID is required")
	}
	token, err := randomUUID()
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO solo_battle_runs(run_id,player_id,battle_id,started_at) VALUES(?,?,?,?)`, token, playerID, battleID, s.now().UTC().Unix())
	return token, err
}

type SoloBattleRewards struct {
	Changes  []ShopInventoryChange
	Presents []Present
}

type SoloBattleRewardPlan func(battleID string) (SoloBattleRewards, error)

func (s *Store) FinishSoloBattle(ctx context.Context, playerID, token string, result int32, plan SoloBattleRewardPlan) (bool, []ShopInventoryChange, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	var finished sql.NullInt64
	var battleID string
	if err := tx.QueryRowContext(ctx, `SELECT battle_id,finished_at FROM solo_battle_runs WHERE run_id=? AND player_id=?`, token, playerID).Scan(&battleID, &finished); errors.Is(err, sql.ErrNoRows) {
		return false, nil, fmt.Errorf("%w: battle session", ErrNotFound)
	} else if err != nil {
		return false, nil, err
	}
	if finished.Valid {
		return false, nil, nil
	}
	var firstClear bool
	var changes []ShopInventoryChange
	now := s.now().UTC()
	if result == 1 {
		var alreadyCleared bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM solo_battle_runs WHERE player_id=? AND battle_id=? AND result=1 AND finished_at IS NOT NULL)`, playerID, battleID).Scan(&alreadyCleared); err != nil {
			return false, nil, err
		}
		firstClear = !alreadyCleared
		if firstClear && plan != nil {
			changes, err = grantSoloFirstClear(ctx, tx, playerID, battleID, now, plan)
			if err != nil {
				return false, nil, err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE solo_battle_runs SET finished_at=?,result=?,rewarded=? WHERE run_id=?`, now.Unix(), result, firstClear, token); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return firstClear, changes, nil
}

// RestoreSoloBattleRewards grants first-clear rewards that older servers skipped.
func (s *Store) RestoreSoloBattleRewards(ctx context.Context, playerID string, plan SoloBattleRewardPlan) ([]ShopInventoryChange, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT battle_id FROM solo_battle_runs
		WHERE player_id=? AND result=1 AND finished_at IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM player_flags WHERE player_id=solo_battle_runs.player_id
			AND namespace='solo_first_clear' AND flag_key=battle_id
		) ORDER BY battle_id`, playerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var battleIDs []string
	for rows.Next() {
		var battleID string
		if err := rows.Scan(&battleID); err != nil {
			return nil, err
		}
		battleIDs = append(battleIDs, battleID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	now := s.now().UTC()
	var changes []ShopInventoryChange
	for _, battleID := range battleIDs {
		granted, err := grantSoloFirstClear(ctx, tx, playerID, battleID, now, plan)
		if err != nil {
			return nil, err
		}
		changes = append(changes, granted...)
	}
	return changes, tx.Commit()
}

func grantSoloFirstClear(ctx context.Context, tx *sql.Tx, playerID, battleID string, now time.Time, plan SoloBattleRewardPlan) ([]ShopInventoryChange, error) {
	rewards, err := plan(battleID)
	if err != nil {
		return nil, fmt.Errorf("solo battle %q rewards: %w", battleID, err)
	}
	if len(rewards.Changes) == 0 && len(rewards.Presents) == 0 {
		return nil, nil
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at)
		VALUES(?,'solo_first_clear',?,1,?) ON CONFLICT(player_id,namespace,flag_key) DO NOTHING`, playerID, battleID, now.Unix())
	if err != nil {
		return nil, err
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
		return nil, err
	}
	var experience int64
	for _, change := range rewards.Changes {
		if change.Kind == "experience" {
			experience += change.Amount
		} else if err := changeShopInventory(ctx, tx, playerID, change, 1, now.Unix()); err != nil {
			return nil, err
		}
	}
	for _, present := range rewards.Presents {
		if _, err := queuePresent(ctx, tx, playerID, present.Payload, present.Award, now, present.ExpiresAt); err != nil {
			return nil, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE players SET experience=experience+?,state_version=state_version+1,updated_at=? WHERE player_id=?`, experience, now.Unix(), playerID)
	return rewards.Changes, err
}

// SoloBattleClearStates returns the durable first-clear state for the requested
// battle IDs. Unknown or never-started battles are intentionally reported as
// uncleared so the response remains aligned with the request order.
func (s *Store) SoloBattleClearStates(ctx context.Context, playerID string, battleIDs []string) (map[string]bool, error) {
	states := make(map[string]bool, len(battleIDs))
	for _, battleID := range battleIDs {
		if battleID == "" {
			return nil, fmt.Errorf("%w: battle ID is required", ErrRuleViolation)
		}
		var cleared int
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM solo_battle_runs
			WHERE player_id=? AND battle_id=? AND result=1 AND finished_at IS NOT NULL
		)`, playerID, battleID).Scan(&cleared); err != nil {
			return nil, err
		}
		states[battleID] = cleared != 0
	}
	return states, nil
}

const (
	EventPowerLimit  = int64(5)
	EventPowerPeriod = 12 * time.Hour
)

type EventPowerState struct {
	EventID   string
	Power     int64
	UpdatedAt time.Time
}

func (s *Store) EventPower(ctx context.Context, playerID, eventID string) (EventPowerState, error) {
	if eventID == "" {
		return EventPowerState{}, fmt.Errorf("%w: event ID is required", ErrRuleViolation)
	}
	now := s.now().UTC()
	var state EventPowerState
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT event_id,power,power_updated_at FROM player_event_powers WHERE player_id=? AND event_id=?`, playerID, eventID).Scan(&state.EventID, &state.Power, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		state = EventPowerState{EventID: eventID, Power: EventPowerLimit, UpdatedAt: now}
		_, err = s.db.ExecContext(ctx, `INSERT INTO player_event_powers(player_id,event_id,power,power_updated_at) VALUES(?,?,?,?)`, playerID, eventID, state.Power, now.Unix())
		return state, err
	}
	if err != nil {
		return EventPowerState{}, err
	}
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, EventPowerLimit, EventPowerPeriod)
	_, err = s.db.ExecContext(ctx, `UPDATE player_event_powers SET power=?,power_updated_at=? WHERE player_id=? AND event_id=?`, state.Power, state.UpdatedAt.Unix(), playerID, eventID)
	return state, err
}

func (s *Store) StartEventSoloBattle(ctx context.Context, playerID, eventID, battleID string, cost int64) (string, EventPowerState, error) {
	if cost <= 0 {
		cost = 1
	}
	if _, err := s.EventPower(ctx, playerID, eventID); err != nil {
		return "", EventPowerState{}, err
	}
	token, err := randomUUID()
	if err != nil {
		return "", EventPowerState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", EventPowerState{}, err
	}
	defer tx.Rollback()
	var state EventPowerState
	var updated int64
	if err := tx.QueryRowContext(ctx, `SELECT event_id,power,power_updated_at FROM player_event_powers WHERE player_id=? AND event_id=?`, playerID, eventID).Scan(&state.EventID, &state.Power, &updated); err != nil {
		return "", EventPowerState{}, err
	}
	now := s.now().UTC()
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, EventPowerLimit, EventPowerPeriod)
	if state.Power < cost {
		return "", EventPowerState{}, ErrInsufficientInventory
	}
	state.Power -= cost
	if _, err := tx.ExecContext(ctx, `UPDATE player_event_powers SET power=?,power_updated_at=? WHERE player_id=? AND event_id=?`, state.Power, state.UpdatedAt.Unix(), playerID, eventID); err != nil {
		return "", EventPowerState{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO solo_battle_runs(run_id,player_id,battle_id,started_at) VALUES(?,?,?,?)`, token, playerID, battleID, now.Unix()); err != nil {
		return "", EventPowerState{}, err
	}
	return token, state, tx.Commit()
}

func (s *Store) HealEventPower(ctx context.Context, playerID, eventID, chargerID string, chargerAmount, pokeGoldAmount int64) (EventPowerState, error) {
	if chargerAmount < 0 || pokeGoldAmount < 0 || chargerAmount+pokeGoldAmount == 0 || pokeGoldAmount > 8 {
		return EventPowerState{}, fmt.Errorf("%w: invalid event power heal", ErrRuleViolation)
	}
	if _, err := s.EventPower(ctx, playerID, eventID); err != nil {
		return EventPowerState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EventPowerState{}, err
	}
	defer tx.Rollback()
	var state EventPowerState
	var updated int64
	if err := tx.QueryRowContext(ctx, `SELECT event_id,power,power_updated_at FROM player_event_powers WHERE player_id=? AND event_id=?`, playerID, eventID).Scan(&state.EventID, &state.Power, &updated); err != nil {
		return EventPowerState{}, err
	}
	now := s.now().UTC()
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, EventPowerLimit, EventPowerPeriod)
	if state.Power >= EventPowerLimit {
		return EventPowerState{}, fmt.Errorf("%w: event power is already full", ErrRuleViolation)
	}
	if chargerAmount > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE player_items SET quantity=quantity-? WHERE player_id=? AND item_kind='event_power_charger' AND item_id=? AND quantity>=?`, chargerAmount, playerID, chargerID, chargerAmount)
		if err != nil {
			return EventPowerState{}, err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			return EventPowerState{}, ErrInsufficientInventory
		}
	}
	if pokeGoldAmount > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET poke_gold=poke_gold-? WHERE player_id=? AND poke_gold>=?`, pokeGoldAmount, playerID, pokeGoldAmount)
		if err != nil {
			return EventPowerState{}, err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			return EventPowerState{}, ErrInsufficientInventory
		}
	}
	state.UpdatedAt = state.UpdatedAt.Add(-(time.Duration(chargerAmount)*12*time.Hour + time.Duration(pokeGoldAmount)*12*time.Hour))
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, EventPowerLimit, EventPowerPeriod)
	if _, err := tx.ExecContext(ctx, `UPDATE player_event_powers SET power=?,power_updated_at=? WHERE player_id=? AND event_id=?`, state.Power, state.UpdatedAt.Unix(), playerID, eventID); err != nil {
		return EventPowerState{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM player_items WHERE player_id=? AND item_kind='event_power_charger' AND quantity=0`, playerID); err != nil {
		return EventPowerState{}, err
	}
	return state, tx.Commit()
}

func (s *Store) FinishSoloBattleRun(ctx context.Context, playerID, token string, result int32) (battleID string, firstClear, finished bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, false, err
	}
	defer tx.Rollback()
	var closed sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT battle_id,finished_at FROM solo_battle_runs WHERE run_id=? AND player_id=?`, token, playerID).Scan(&battleID, &closed); errors.Is(err, sql.ErrNoRows) {
		return "", false, false, fmt.Errorf("%w: battle session", ErrNotFound)
	} else if err != nil {
		return "", false, false, err
	}
	if closed.Valid {
		return battleID, false, false, nil
	}
	var previous int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM solo_battle_runs WHERE player_id=? AND battle_id=? AND result=1 AND finished_at IS NOT NULL`, playerID, battleID).Scan(&previous); err != nil {
		return "", false, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE solo_battle_runs SET finished_at=?,result=?,rewarded=1 WHERE run_id=? AND finished_at IS NULL`, s.now().UTC().Unix(), result, token); err != nil {
		return "", false, false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, false, err
	}
	return battleID, result == 1 && previous == 0, true, nil
}

func (s *Store) CommitSoloBattleRewards(ctx context.Context, playerID, battleID string, rewards []ShopInventoryChange, tryRewards map[string][]ShopInventoryChange) ([]ShopInventoryChange, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.now().UTC().Unix()
	applied := make([]ShopInventoryChange, 0, len(rewards))
	for _, reward := range rewards {
		if err := changeShopInventory(ctx, tx, playerID, reward, 1, now); err != nil {
			return nil, err
		}
		applied = append(applied, reward)
	}
	tryIDs := make([]string, 0, len(tryRewards))
	for tryID := range tryRewards {
		tryIDs = append(tryIDs, tryID)
	}
	sort.Strings(tryIDs)
	for _, tryID := range tryIDs {
		result, err := tx.ExecContext(ctx, `UPDATE solo_battle_try_progress SET reward_received=1,updated_at=? WHERE player_id=? AND battle_id=? AND battle_try_id=? AND reward_received=0`, now, playerID, battleID, tryID)
		if err != nil {
			return nil, err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			continue
		}
		for _, reward := range tryRewards[tryID] {
			if err := changeShopInventory(ctx, tx, playerID, reward, 1, now); err != nil {
				return nil, err
			}
			applied = append(applied, reward)
		}
	}
	if len(applied) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at)
 SELECT ?,'solo_first_clear',?,1,? WHERE EXISTS(SELECT 1 FROM solo_battle_runs WHERE player_id=? AND battle_id=? AND result=1 AND finished_at IS NOT NULL)`, playerID, battleID, now, playerID, battleID); err != nil {
		return nil, err
	}
	return applied, tx.Commit()
}

func queuePresent(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, playerID string, payload []byte, award PresentAward, now, expiresAt time.Time) (Present, error) {
	if len(payload) == 0 || award.Amount < 0 {
		return Present{}, fmt.Errorf("%w: invalid present", ErrRuleViolation)
	}
	id, err := randomUUID()
	if err != nil {
		return Present{}, err
	}
	var expires any
	if !expiresAt.IsZero() {
		expires = expiresAt.UTC().Unix()
	}
	_, err = db.ExecContext(ctx, `INSERT INTO player_presents(player_id,present_id,payload,award_kind,award_id,award_sub_id,award_amount,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?)`, playerID, id, payload, award.Kind, award.ID, award.SubID, award.Amount, now.Unix(), expires)
	if err != nil {
		return Present{}, err
	}
	return Present{ID: id, Payload: payload, Award: award, CreatedAt: now, ExpiresAt: expiresAt.UTC()}, nil
}
