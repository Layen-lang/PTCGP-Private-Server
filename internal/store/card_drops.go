package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// cardDropNamespace records, in player_flags, the milestone drops a player has
// already received. Each drop ID is granted at most once per player.
const cardDropNamespace = "card_drop"

// CardDropClaim is one automatic card cosmetic drop candidate. Frame selects
// player_card_frames; otherwise the cosmetic is a card skin (Flair).
type CardDropClaim struct {
	ID, CardID, CosmeticID string
	Frame                  bool
	Amount, Threshold      int64
}

// ClaimCardDrops grants every candidate whose card has reached its threshold
// and that the player has not received yet, and returns the granted drops.
//
// The copy count compared with the threshold is the larger of the copies held
// now and the cumulative counter stored under lifetimeActionKey, so copies
// spent on trades or card exchanges still count toward the milestone.
func (s *Store) ClaimCardDrops(ctx context.Context, playerID string, lifetimeActionKey int32, candidates []CardDropClaim) ([]CardDropClaim, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.now().UTC().Unix()
	lifetime := map[string]int64{}
	var granted []CardDropClaim
	for _, drop := range candidates {
		if drop.ID == "" || drop.CardID == "" || drop.CosmeticID == "" || drop.Amount <= 0 || drop.Threshold <= 0 {
			return nil, fmt.Errorf("%w: invalid card drop %q", ErrRuleViolation, drop.ID)
		}
		count, ok := lifetime[drop.CardID]
		if !ok {
			count, err = cardLifetimeCount(ctx, tx, playerID, lifetimeActionKey, drop.CardID)
			if err != nil {
				return nil, err
			}
			lifetime[drop.CardID] = count
		}
		if count < drop.Threshold {
			continue
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO player_flags(player_id,namespace,flag_key,flag_value,updated_at) VALUES(?,?,?,1,?) ON CONFLICT(player_id,namespace,flag_key) DO NOTHING`, playerID, cardDropNamespace, drop.ID, now)
		if err != nil {
			return nil, fmt.Errorf("claim card drop %q: %w", drop.ID, err)
		}
		if changed, _ := result.RowsAffected(); changed != 1 {
			continue
		}
		query := `INSERT INTO player_card_skins(player_id,card_id,skin_id,quantity) VALUES(?,?,?,?) ON CONFLICT(player_id,card_id,skin_id) DO UPDATE SET quantity=quantity+excluded.quantity`
		if drop.Frame {
			query = `INSERT INTO player_card_frames(player_id,card_id,frame_id,quantity) VALUES(?,?,?,?) ON CONFLICT(player_id,card_id,frame_id) DO UPDATE SET quantity=quantity+excluded.quantity`
		}
		if _, err := tx.ExecContext(ctx, query, playerID, drop.CardID, drop.CosmeticID, drop.Amount); err != nil {
			return nil, fmt.Errorf("grant card drop %q: %w", drop.ID, err)
		}
		granted = append(granted, drop)
	}
	if len(granted) == 0 {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID); err != nil {
		return nil, fmt.Errorf("version player inventory: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return granted, nil
}

func cardLifetimeCount(ctx context.Context, tx *sql.Tx, playerID string, actionKey int32, cardID string) (int64, error) {
	var held int64
	err := tx.QueryRowContext(ctx, `SELECT quantity FROM player_cards WHERE player_id=? AND card_id=?`, playerID, cardID).Scan(&held)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("load card quantity: %w", err)
	}
	var acquired int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(count),0) FROM player_action_states WHERE player_id=? AND action_key=? AND action_target=?`, playerID, actionKey, cardID).Scan(&acquired); err != nil {
		return 0, fmt.Errorf("load card acquisition count: %w", err)
	}
	return max(held, acquired), nil
}
