package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPremiumPassStaminaIsSpentBeforeTheNormalOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	now := time.Unix(1_800_000_000, 0).UTC()
	state.now = func() time.Time { return now }
	p, err := state.CreatePlayer(ctx, "Ondine", 1, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	premium := PremiumPower{ID: "PACK_POWER_PREMIUM", PassIDs: []string{"PREMIUM_PASS"}, Max: 2, Period: 24 * time.Hour}
	const period = 12 * time.Hour
	open := func(id string) error {
		opening := PackOpening{PlayerID: p.ID, TransactionID: id, ProductID: "PRODUCT", PackID: "PACK", RequestedCount: 1, ReturnedCount: 1, PowerCost: 1, Packs: []OpeningPack{{TableID: "T", Cards: []string{"CARD"}}}}
		_, _, err := state.CommitPackOpening(ctx, CommitPackOpening{Opening: opening, MaxPower: 2, HealPeriod: period, Premium: premium})
		return err
	}
	premiumState := func() (bool, int64) {
		active, power, _, err := state.PremiumPackState(ctx, p.ID, premium)
		if err != nil {
			t.Fatal(err)
		}
		return active, power
	}
	if active, _ := premiumState(); active {
		t.Fatal("premium stamina without the pass")
	}
	if err := state.SetPass(ctx, p.ID, "PREMIUM_PASS", true, premium, 1); err != nil {
		t.Fatal(err)
	}
	if active, power := premiumState(); !active || power != 1 {
		t.Fatalf("premium stamina after subscribing = %v %d", active, power)
	}
	// The first pack uses the premium point; the normal stamina stays full.
	if err := open("premium"); err != nil {
		t.Fatal(err)
	}
	normal, _ := state.PackState(ctx, p.ID, 2, period)
	if _, power := premiumState(); power != 0 || normal.Power != 2 {
		t.Fatalf("after one pack: premium=%d normal=%d", power, normal.Power)
	}
	for _, id := range []string{"normal-1", "normal-2"} {
		if err := open(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := open("empty"); !errors.Is(err, ErrInsufficientResources) {
		t.Fatalf("opening with no stamina left = %v", err)
	}
	// One premium point comes back a day later.
	now = now.Add(24 * time.Hour)
	if _, power := premiumState(); power != 1 {
		t.Fatalf("premium stamina a day later = %d", power)
	}
	// Without the pass the premium point is neither shown nor spent.
	if err := state.SetPass(ctx, p.ID, "PREMIUM_PASS", false, premium, 1); err != nil {
		t.Fatal(err)
	}
	if active, _ := premiumState(); active {
		t.Fatal("premium stamina after removing the pass")
	}
	if passes, err := state.Passes(ctx, p.ID); err != nil || len(passes) != 0 {
		t.Fatalf("passes after removal = %+v %v", passes, err)
	}
	// Duplicating an account keeps its pass and premium stamina.
	if err := state.SetPass(ctx, p.ID, "PREMIUM_PASS", true, premium, 1); err != nil {
		t.Fatal(err)
	}
	copied, err := state.DuplicatePlayer(ctx, p.ID, "Copie")
	if err != nil {
		t.Fatal(err)
	}
	if held, err := state.HoldsAnyPass(ctx, copied.ID, []string{"PREMIUM_PASS"}); err != nil || !held {
		t.Fatalf("duplicate holds the pass = %v %v", held, err)
	}
}
