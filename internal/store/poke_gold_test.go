package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestPokeGoldSpendsFreeFirstAndStaysInSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	p, err := state.CreatePlayer(ctx, "Ondine", 1, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetCurrency(ctx, p.ID, PokeGoldFreeID, 100); err != nil {
		t.Fatal(err)
	}
	if err := state.SetCurrency(ctx, p.ID, PokeGoldPaidID, 50); err != nil {
		t.Fatal(err)
	}
	if err := state.SyncPokeGold(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	balance, _, err := state.pokeGoldBalance(ctx, p.ID)
	if err != nil || balance != (PokeGoldBalance{Free: 100, Paid: 50}) {
		t.Fatalf("balance = %+v, %v", balance, err)
	}
	spend := func(amount int64) error {
		tx, err := state.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := spendPokeGold(ctx, tx, p.ID, amount); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := spend(120); err != nil {
		t.Fatal(err)
	}
	balance, _, _ = state.pokeGoldBalance(ctx, p.ID)
	if balance != (PokeGoldBalance{Free: 0, Paid: 30}) {
		t.Fatalf("balance after spending 120 = %+v, want free 0 and paid 30", balance)
	}
	if err := spend(31); !errors.Is(err, ErrInsufficientInventory) {
		t.Fatalf("overspend error = %v", err)
	}
	snapshot, err := state.Snapshot(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, currency := range snapshot.Currencies {
		if (currency.CurrencyID == PokeGoldFreeID && currency.Quantity != 0) || (currency.CurrencyID == PokeGoldPaidID && currency.Quantity != 30) {
			t.Fatalf("currency rows = %+v", snapshot.Currencies)
		}
	}
}
