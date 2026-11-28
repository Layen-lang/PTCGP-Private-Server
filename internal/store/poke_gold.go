package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Poké Gold is kept in two currency rows, POKEGOLD_FREE and POKEGOLD_PAID,
// which the profile editor shows and the game wallet reports separately.
// player_pack_state.poke_gold is the spendable balance and always equals
// their sum: spending takes free gold first, rewards add free gold.
const (
	PokeGoldFreeID = "POKEGOLD_FREE"
	PokeGoldPaidID = "POKEGOLD_PAID"
)

type pokeGoldExec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// addPokeGold credits free Poké Gold.
func addPokeGold(ctx context.Context, tx pokeGoldExec, playerID string, amount int64) error {
	if amount <= 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO player_currencies(player_id,currency_id,quantity) VALUES(?,?,?) ON CONFLICT(player_id,currency_id) DO UPDATE SET quantity=quantity+excluded.quantity`, playerID, PokeGoldFreeID, amount); err != nil {
		return fmt.Errorf("credit free Poké Gold: %w", err)
	}
	_, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET poke_gold=poke_gold+? WHERE player_id=?`, amount, playerID)
	return err
}

// spendPokeGold debits the spendable balance, free gold first, and returns
// ErrInsufficientInventory when the player cannot pay.
func spendPokeGold(ctx context.Context, tx pokeGoldExec, playerID string, amount int64) error {
	if amount <= 0 {
		return nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET poke_gold=poke_gold-? WHERE player_id=? AND poke_gold>=?`, amount, playerID, amount)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return ErrInsufficientInventory
	}
	var free int64
	if err := tx.QueryRowContext(ctx, `SELECT quantity FROM player_currencies WHERE player_id=? AND currency_id=?`, playerID, PokeGoldFreeID).Scan(&free); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	fromFree := min(free, amount)
	if fromFree > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE player_currencies SET quantity=quantity-? WHERE player_id=? AND currency_id=?`, fromFree, playerID, PokeGoldFreeID); err != nil {
			return err
		}
	}
	if rest := amount - fromFree; rest > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE player_currencies SET quantity=MAX(quantity-?,0) WHERE player_id=? AND currency_id=?`, rest, playerID, PokeGoldPaidID); err != nil {
			return err
		}
	}
	return nil
}

// reconcilePokeGold restores poke_gold = free + paid. A balance stored before
// the currency rows existed becomes free gold.
func reconcilePokeGold(ctx context.Context, tx pokeGoldExec, playerID string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO player_currencies(player_id,currency_id,quantity)
		SELECT player_id,?,poke_gold FROM player_pack_state ps WHERE ps.player_id=? AND ps.poke_gold>0
		AND NOT EXISTS (SELECT 1 FROM player_currencies c WHERE c.player_id=ps.player_id AND c.currency_id IN (?,?))`, PokeGoldFreeID, playerID, PokeGoldFreeID, PokeGoldPaidID); err != nil {
		return fmt.Errorf("keep stored Poké Gold as free gold: %w", err)
	}
	_, err := tx.ExecContext(ctx, `UPDATE player_pack_state SET poke_gold=(SELECT COALESCE(SUM(quantity),0) FROM player_currencies c WHERE c.player_id=player_pack_state.player_id AND c.currency_id IN (?,?)) WHERE player_id=?`, PokeGoldFreeID, PokeGoldPaidID, playerID)
	return err
}

// SyncPokeGold recomputes the spendable balance after the profile editor
// changed the free or paid Poké Gold.
func (s *Store) SyncPokeGold(ctx context.Context, playerID string) error {
	return reconcilePokeGold(ctx, s.db, playerID)
}

// reconcileAllPokeGold runs reconcilePokeGold for every player at startup.
func (s *Store) reconcileAllPokeGold(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO player_currencies(player_id,currency_id,quantity)
		SELECT player_id,?,poke_gold FROM player_pack_state ps WHERE ps.poke_gold>0
		AND NOT EXISTS (SELECT 1 FROM player_currencies c WHERE c.player_id=ps.player_id AND c.currency_id IN (?,?))`, PokeGoldFreeID, PokeGoldFreeID, PokeGoldPaidID); err != nil {
		return fmt.Errorf("keep stored Poké Gold as free gold: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE player_pack_state SET poke_gold=(SELECT COALESCE(SUM(quantity),0) FROM player_currencies c WHERE c.player_id=player_pack_state.player_id AND c.currency_id IN (?,?))
		WHERE EXISTS (SELECT 1 FROM player_currencies c WHERE c.player_id=player_pack_state.player_id AND c.currency_id IN (?,?))`, PokeGoldFreeID, PokeGoldPaidID, PokeGoldFreeID, PokeGoldPaidID); err != nil {
		return fmt.Errorf("reconcile Poké Gold: %w", err)
	}
	return nil
}

// PokeGoldBalance is the free and paid Poké Gold the game wallet shows.
type PokeGoldBalance struct{ Free, Paid int64 }

func (s *Store) pokeGoldBalance(ctx context.Context, playerID string) (PokeGoldBalance, bool, error) {
	var total int64
	err := s.db.QueryRowContext(ctx, `SELECT poke_gold FROM player_pack_state WHERE player_id=?`, playerID).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return PokeGoldBalance{}, true, nil
	}
	if err != nil {
		return PokeGoldBalance{}, false, fmt.Errorf("load Poké Gold: %w", err)
	}
	var paid int64
	if err := s.db.QueryRowContext(ctx, `SELECT quantity FROM player_currencies WHERE player_id=? AND currency_id=?`, playerID, PokeGoldPaidID).Scan(&paid); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return PokeGoldBalance{}, false, err
	}
	paid = max(min(paid, total), 0)
	return PokeGoldBalance{Free: total - paid, Paid: paid}, true, nil
}
