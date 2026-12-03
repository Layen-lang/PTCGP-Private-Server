package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// PassSubscription is a pass (such as the premium pass) a player holds.
type PassSubscription struct {
	PassID    string
	StartedAt time.Time
}

// PremiumPower describes the pack stamina granted by a pass
// (PackPower.json entries with PassIDs). The zero value means none.
type PremiumPower struct {
	ID      string
	PassIDs []string
	Max     int64
	Period  time.Duration
}

// Passes lists the passes the player holds.
func (s *Store) Passes(ctx context.Context, playerID string) ([]PassSubscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT pass_id,started_at FROM player_passes WHERE player_id=? ORDER BY pass_id`, playerID)
	if err != nil {
		return nil, fmt.Errorf("list passes: %w", err)
	}
	defer rows.Close()
	var result []PassSubscription
	for rows.Next() {
		var value PassSubscription
		var started int64
		if err := rows.Scan(&value.PassID, &started); err != nil {
			return nil, err
		}
		value.StartedAt = time.Unix(started, 0).UTC()
		result = append(result, value)
	}
	return result, rows.Err()
}

// SetPass grants or removes a pass. Granting it starts the stamina of
// premium with initialPower points, recharging from now.
func (s *Store) SetPass(ctx context.Context, playerID, passID string, active bool, premium PremiumPower, initialPower int64) error {
	now := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var changed int64
	if active {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO player_passes(player_id,pass_id,started_at) VALUES(?,?,?)`, playerID, passID, now)
		if err != nil {
			return fmt.Errorf("grant pass: %w", err)
		}
		changed, _ = result.RowsAffected()
		var paused int64
		err = tx.QueryRowContext(ctx, "SELECT flag_value FROM player_flags WHERE player_id=? AND namespace='pass_pause' AND flag_key=?", playerID, passID).Scan(&paused)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if changed > 0 && containsString(premium.PassIDs, passID) && paused > 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE player_pack_state SET premium_pack_power_updated_at=premium_pack_power_updated_at+MAX(0,?-?) WHERE player_id=?", now, paused, playerID); err != nil {
				return err
			}
		} else if changed > 0 && containsString(premium.PassIDs, passID) {
			if _, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET premium_pack_power=?,premium_pack_power_updated_at=? WHERE player_id=?`, minInt64(initialPower, premium.Max), now, playerID); err != nil {
				return fmt.Errorf("start premium pack stamina: %w", err)
			}
		}
	} else {
		result, err := tx.ExecContext(ctx, `DELETE FROM player_passes WHERE player_id=? AND pass_id=?`, playerID, passID)
		if err != nil {
			return fmt.Errorf("remove pass: %w", err)
		}
		changed, _ = result.RowsAffected()
		if changed > 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at) VALUES(?,'pass_pause',?,?,?) ON CONFLICT(player_id,namespace,flag_key) DO UPDATE SET flag_value=excluded.flag_value,updated_at=excluded.updated_at", playerID, passID, now, now); err != nil {
				return err
			}
		}
	}
	if changed == 0 {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
		return fmt.Errorf("version passes: %w", err)
	}
	return tx.Commit()
}

// holdsAnyPass reports whether the player holds one of passIDs.
func holdsAnyPass(ctx context.Context, q rowQueryer, playerID string, passIDs []string) (bool, error) {
	if len(passIDs) == 0 {
		return false, nil
	}
	args := []any{playerID}
	for _, id := range passIDs {
		args = append(args, id)
	}
	var count int
	query := `SELECT COUNT(*) FROM player_passes WHERE player_id=? AND pass_id IN (?` + strings.Repeat(",?", len(passIDs)-1) + `)`
	if err := q.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return false, fmt.Errorf("check passes: %w", err)
	}
	return count > 0, nil
}

// HoldsAnyPass reports whether the player holds one of passIDs.
func (s *Store) HoldsAnyPass(ctx context.Context, playerID string, passIDs []string) (bool, error) {
	return holdsAnyPass(ctx, s.db, playerID, passIDs)
}

// PremiumPackState returns the premium pack stamina, regenerated to now,
// when the player holds the pass that grants it.
func (s *Store) PremiumPackState(ctx context.Context, playerID string, premium PremiumPower) (bool, int64, time.Time, error) {
	active, err := holdsAnyPass(ctx, s.db, playerID, premium.PassIDs)
	if err != nil || !active {
		return false, 0, time.Time{}, err
	}
	var power, updated int64
	if err := s.db.QueryRowContext(ctx, `SELECT premium_pack_power,premium_pack_power_updated_at FROM player_pack_state WHERE player_id=?`, playerID).Scan(&power, &updated); err != nil {
		return false, 0, time.Time{}, fmt.Errorf("load premium pack stamina: %w", err)
	}
	value, anchor := regeneratedPower(power, time.Unix(updated, 0).UTC(), s.now().UTC(), premium.Max, premium.Period)
	return true, value, anchor, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
