package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	ChallengePowerLimit  = int64(5)
	ChallengePowerPeriod = 12 * time.Hour
	// FeedLifetime is how long a shared pack stays in the Wonder Pick lists of
	// the other players.
	FeedLifetime = 4 * time.Hour
)

type ChallengeState struct {
	Power     int64
	UpdatedAt time.Time
}

// FillChallengePower restores the Wonder Pick stamina to its limit.
func (s *Store) FillChallengePower(ctx context.Context, playerID string) (ChallengeState, error) {
	now := s.now().UTC()
	_, err := s.db.ExecContext(ctx, `INSERT INTO player_challenge_state(player_id,power,power_updated_at) VALUES(?,?,?) ON CONFLICT(player_id) DO UPDATE SET power=excluded.power,power_updated_at=excluded.power_updated_at`, playerID, ChallengePowerLimit, now.Unix())
	return ChallengeState{Power: ChallengePowerLimit, UpdatedAt: now}, err
}

func (s *Store) ChallengeState(ctx context.Context, playerID string) (ChallengeState, error) {
	now := s.now().UTC()
	var state ChallengeState
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT power,power_updated_at FROM player_challenge_state WHERE player_id=?`, playerID).Scan(&state.Power, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		state = ChallengeState{Power: ChallengePowerLimit, UpdatedAt: now}
		_, err = s.db.ExecContext(ctx, `INSERT INTO player_challenge_state(player_id,power,power_updated_at) VALUES(?,?,?)`, playerID, state.Power, now.Unix())
		return state, err
	}
	if err != nil {
		return ChallengeState{}, err
	}
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, ChallengePowerLimit, ChallengePowerPeriod)
	_, err = s.db.ExecContext(ctx, `UPDATE player_challenge_state SET power=?,power_updated_at=? WHERE player_id=?`, state.Power, state.UpdatedAt.Unix(), playerID)
	return state, err
}

func challengeStateTx(ctx context.Context, tx *sql.Tx, playerID string, now time.Time) (ChallengeState, error) {
	var state ChallengeState
	var updated int64
	if err := tx.QueryRowContext(ctx, `SELECT power,power_updated_at FROM player_challenge_state WHERE player_id=?`, playerID).Scan(&state.Power, &updated); err != nil {
		return ChallengeState{}, err
	}
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, ChallengePowerLimit, ChallengePowerPeriod)
	return state, nil
}

func (s *Store) HealChallengePower(ctx context.Context, playerID, chargerID string, chargerAmount, pokeGoldAmount int64) (ChallengeState, error) {
	if chargerAmount < 0 || pokeGoldAmount < 0 || chargerAmount+pokeGoldAmount == 0 || pokeGoldAmount > 8 {
		return ChallengeState{}, fmt.Errorf("%w: invalid challenge power heal", ErrRuleViolation)
	}
	if _, err := s.ChallengeState(ctx, playerID); err != nil {
		return ChallengeState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChallengeState{}, err
	}
	defer tx.Rollback()
	now := s.now().UTC()
	state, err := challengeStateTx(ctx, tx, playerID, now)
	if err != nil {
		return ChallengeState{}, err
	}
	if state.Power >= ChallengePowerLimit {
		return ChallengeState{}, fmt.Errorf("%w: challenge power is already full", ErrRuleViolation)
	}
	if chargerAmount > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE player_items SET quantity=quantity-? WHERE player_id=? AND item_kind='challenge_power_charger' AND item_id=? AND quantity>=?`, chargerAmount, playerID, chargerID, chargerAmount)
		if err != nil {
			return ChallengeState{}, err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			return ChallengeState{}, ErrInsufficientInventory
		}
	}
	if pokeGoldAmount > 0 {
		if err := spendPokeGold(ctx, tx, playerID, pokeGoldAmount); err != nil {
			return ChallengeState{}, err
		}
	}
	state.UpdatedAt = state.UpdatedAt.Add(-(time.Duration(chargerAmount)*time.Hour + time.Duration(pokeGoldAmount)*2*time.Hour))
	state.Power, state.UpdatedAt = regeneratedPower(state.Power, state.UpdatedAt, now, ChallengePowerLimit, ChallengePowerPeriod)
	if _, err := tx.ExecContext(ctx, `UPDATE player_challenge_state SET power=?,power_updated_at=? WHERE player_id=?`, state.Power, state.UpdatedAt.Unix(), playerID); err != nil {
		return ChallengeState{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM player_items WHERE player_id=? AND item_kind='challenge_power_charger' AND quantity=0`, playerID); err != nil {
		return ChallengeState{}, err
	}
	return state, tx.Commit()
}
