package store

import (
	"context"
	"database/sql"
	"fmt"
)

func (s *Store) SelectedEmblems(ctx context.Context, playerID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT emblem_id FROM player_selected_emblems WHERE player_id=? ORDER BY display_order`, playerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

func (s *Store) SetSelectedEmblems(ctx context.Context, playerID string, emblemIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM player_selected_emblems WHERE player_id=?`, playerID); err != nil {
		return err
	}
	for order, id := range emblemIDs {
		result, err := tx.ExecContext(ctx, `INSERT INTO player_selected_emblems(player_id,display_order,emblem_id) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM player_profile_decorations WHERE player_id=? AND decoration_id=? AND quantity>0)`, playerID, order, id, playerID, id)
		if err != nil {
			return err
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			return fmt.Errorf("%w: emblem %q is not owned", ErrRuleViolation, id)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, s.now().UTC().Unix(), playerID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetProfileDecoration grants (quantity > 0) or removes (quantity 0) a profile
// icon or emblem. A removed emblem also leaves the profile's selected slots;
// the equipped icon cannot be removed.
func (s *Store) SetProfileDecoration(ctx context.Context, playerID, decorationID string, quantity int64) error {
	if quantity < 0 {
		return fmt.Errorf("quantity must be non-negative")
	}
	now := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var changed int64
	if quantity == 0 {
		var equipped int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM player_settings WHERE player_id=? AND icon_id=?`, playerID, decorationID).Scan(&equipped); err != nil {
			return err
		}
		if equipped > 0 {
			return fmt.Errorf("%w: the equipped profile icon cannot be removed", ErrRuleViolation)
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM player_profile_decorations WHERE player_id=? AND decoration_id=?`, playerID, decorationID)
		if err != nil {
			return fmt.Errorf("remove profile decoration: %w", err)
		}
		changed, _ = result.RowsAffected()
		if err := removeSelectedEmblem(ctx, tx, playerID, decorationID); err != nil {
			return err
		}
	} else {
		result, err := tx.ExecContext(ctx, `INSERT INTO player_profile_decorations(player_id,decoration_id,quantity,obtained_at) VALUES(?,?,?,?) ON CONFLICT(player_id,decoration_id) DO UPDATE SET quantity=excluded.quantity WHERE quantity<>excluded.quantity`, playerID, decorationID, quantity, now)
		if err != nil {
			return fmt.Errorf("grant profile decoration: %w", err)
		}
		changed, _ = result.RowsAffected()
	}
	if changed == 0 {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
		return fmt.Errorf("version profile decorations: %w", err)
	}
	return tx.Commit()
}

// OwnsProfileDecoration reports whether the player holds the icon or emblem.
func (s *Store) OwnsProfileDecoration(ctx context.Context, playerID, decorationID string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM player_profile_decorations WHERE player_id=? AND decoration_id=? AND quantity>0`, playerID, decorationID).Scan(&count)
	return count > 0, err
}

// removeSelectedEmblem drops an emblem from the profile slots and keeps the
// remaining slots contiguous.
func removeSelectedEmblem(ctx context.Context, tx *sql.Tx, playerID, emblemID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT emblem_id FROM player_selected_emblems WHERE player_id=? ORDER BY display_order`, playerID)
	if err != nil {
		return fmt.Errorf("load selected emblems: %w", err)
	}
	var kept []string
	found := false
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if id == emblemID {
			found = true
			continue
		}
		kept = append(kept, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil || !found {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM player_selected_emblems WHERE player_id=?`, playerID); err != nil {
		return fmt.Errorf("unselect removed emblem: %w", err)
	}
	for order, id := range kept {
		if _, err := tx.ExecContext(ctx, `INSERT INTO player_selected_emblems(player_id,display_order,emblem_id) VALUES(?,?,?)`, playerID, order, id); err != nil {
			return fmt.Errorf("compact emblem slots: %w", err)
		}
	}
	return nil
}
