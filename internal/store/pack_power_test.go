package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPackPurchasesRechargeStaminaWithPokeGoldAndHourglasses(t *testing.T) {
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
	if err := state.SetPokeGold(ctx, p.ID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := state.SetItem(ctx, p.ID, "pack_power_charger", "PACK_CHARGER_100030", 24); err != nil {
		t.Fatal(err)
	}
	// No stamina left; the last point was spent 6 hours ago.
	if _, err := state.db.ExecContext(ctx, `UPDATE player_pack_state SET pack_power=0,pack_power_updated_at=? WHERE player_id=?`, now.Add(-6*time.Hour).Unix(), p.ID); err != nil {
		t.Fatal(err)
	}
	const period = 12 * time.Hour
	open := func(id string, cost int64, heal PackPowerHeal) error {
		opening := PackOpening{PlayerID: p.ID, TransactionID: id, ProductID: "PRODUCT", PackID: "PACK", RequestedCount: 1, ReturnedCount: 1, PowerCost: cost, Packs: []OpeningPack{{TableID: "T", Cards: []string{"CARD"}}}}
		_, _, err := state.CommitPackOpening(ctx, CommitPackOpening{Opening: opening, MaxPower: 2, HealPeriod: period, Heal: heal})
		return err
	}
	if err := open("unpaid", 1, PackPowerHeal{}); !errors.Is(err, ErrInsufficientResources) {
		t.Fatalf("opening without stamina nor payment = %v", err)
	}
	// Ten packs: 10 points = 120 h, of which 6 h already elapsed -> 57 Poké Gold.
	if err := open("ten-packs", 10, PackPowerHeal{PokeGold: 57, Duration: 57 * 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	balance, _, _ := state.pokeGoldBalance(ctx, p.ID)
	if balance.Free != 1000-57 {
		t.Fatalf("Poké Gold after paying 57 = %+v", balance)
	}
	pack, err := state.PackState(ctx, p.ID, 2, period)
	if err != nil || pack.Power != 0 {
		t.Fatalf("stamina after ten packs = %+v, %v", pack, err)
	}
	// One pack paid with 12 hourglasses of one hour.
	if err := open("hourglasses", 1, PackPowerHeal{ChargerID: "PACK_CHARGER_100030", ChargerAmount: 12, Duration: 12 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := state.Snapshot(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snapshot.Items {
		if item.ItemID == "PACK_CHARGER_100030" && item.Quantity != 12 {
			t.Fatalf("hourglasses after paying 12 = %d", item.Quantity)
		}
	}
	if err := open("too-many-hourglasses", 1, PackPowerHeal{ChargerID: "PACK_CHARGER_100030", ChargerAmount: 13, Duration: 13 * time.Hour}); !errors.Is(err, ErrInsufficientResources) {
		t.Fatalf("paying with missing hourglasses = %v", err)
	}
}
