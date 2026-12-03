package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrPremiumPassRequired = errors.New("local Premium Pass is required")

type PremiumPass struct {
	Enabled   bool
	StartedAt time.Time
	Power     int64
	UpdatedAt time.Time
}

func (s *Store) SetPremiumPass(ctx context.Context, playerID string, enabled bool) error {
	if _, err := s.Player(ctx, playerID); err != nil {
		return err
	}
	return s.SetPass(ctx, playerID, "PREMIUM_PASS", enabled, PremiumPower{ID: "PACK_POWER_PREMIUM", PassIDs: []string{"PREMIUM_PASS"}, Max: 2, Period: 24 * time.Hour}, 1)
}
func (s *Store) PremiumPass(ctx context.Context, playerID string) (PremiumPass, error) {
	return readPremiumPass(ctx, s.db, playerID)
}
func (s *Store) PremiumPackPower(ctx context.Context, playerID string, limit int64, period time.Duration) (PremiumPass, error) {
	pass, err := s.PremiumPass(ctx, playerID)
	if err == nil && pass.Enabled {
		pass.Power, pass.UpdatedAt = regeneratedPower(pass.Power, pass.UpdatedAt, s.now().UTC(), limit, period)
	}
	return pass, err
}
func readPremiumPass(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, playerID string) (PremiumPass, error) {
	var pass PremiumPass
	var started, updated int64
	err := q.QueryRowContext(ctx, "SELECT p.started_at,s.premium_pack_power,s.premium_pack_power_updated_at FROM player_passes p JOIN player_pack_state s ON s.player_id=p.player_id WHERE p.player_id=? AND p.pass_id='PREMIUM_PASS'", playerID).Scan(&started, &pass.Power, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return pass, nil
	}
	if err != nil {
		return pass, err
	}
	pass.Enabled = true
	pass.StartedAt = time.Unix(started, 0).UTC()
	pass.UpdatedAt = time.Unix(updated, 0).UTC()
	return pass, nil
}
func requirePremiumPass(ctx context.Context, tx *sql.Tx, playerID string) error {
	pass, err := readPremiumPass(ctx, tx, playerID)
	if err == nil && !pass.Enabled {
		return ErrPremiumPassRequired
	}
	return err
}
func spendPremiumPackPower(ctx context.Context, tx *sql.Tx, playerID string, amount, limit int64, period time.Duration, now time.Time) error {
	if err := requirePremiumPass(ctx, tx, playerID); err != nil {
		return err
	}
	remaining, err := spendPremiumPower(ctx, tx, playerID, PremiumPower{ID: "PACK_POWER_PREMIUM", PassIDs: []string{"PREMIUM_PASS"}, Max: limit, Period: period}, amount, now)
	if err == nil && remaining > 0 {
		return ErrInsufficientResources
	}
	return err
}
