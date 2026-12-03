package store

import (
	"context"
	"fmt"
)

func (s *Store) applyPocketLocalPassMigration(ctx context.Context) error {
	const version = 100101
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations WHERE version=?", version).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	for _, query := range []string{
		"INSERT OR IGNORE INTO player_passes(player_id,pass_id,started_at) SELECT player_id,'PREMIUM_PASS',started_at FROM player_premium_pass WHERE enabled=1",
		"UPDATE player_pack_state SET premium_pack_power=(SELECT power FROM player_premium_pass p WHERE p.player_id=player_pack_state.player_id),premium_pack_power_updated_at=(SELECT power_updated_at FROM player_premium_pass p WHERE p.player_id=player_pack_state.player_id) WHERE player_id IN (SELECT player_id FROM player_premium_pass)",
		"INSERT OR IGNORE INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at) SELECT player_id,'pass_pause','PREMIUM_PASS',changed_at,changed_at FROM player_premium_pass WHERE enabled=0",
	} {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("migrate Pocket Local Premium: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,?)", version, s.now().UTC().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
