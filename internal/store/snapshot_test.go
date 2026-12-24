package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAccountSnapshotLoadsOnlyTheRequestedCards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state, err := Open(ctx, filepath.Join(t.TempDir(), "snapshot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	owner, err := state.CreatePlayerWithInventory(ctx, "Collector", 3, 0, true, InitialInventory{Cards: map[string]int64{"A": 12, "B": 7, "C": 1}, Currencies: map[string]int64{"SHINEDUST": 100}})
	if err != nil {
		t.Fatal(err)
	}
	for card, kind := range map[string]string{"A": "card_skin", "B": "card_frame"} {
		if _, err := state.ExchangeCardCosmetics(ctx, owner.ID, []CardExchangeOperation{{CatalogID: "EXCHANGE_" + card, CardID: card, ProductID: "PRODUCT", ProductKind: kind, Amount: 1, ConsumeCards: 1, ConsumeBrightSand: 10, ProductAmount: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	full, err := state.Snapshot(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Cards) != 3 || full.CardTotal != 18 || len(full.CardSkins) != 1 || len(full.CardFrames) != 1 {
		t.Fatalf("full snapshot=%+v", full)
	}

	one, err := state.AccountSnapshot(ctx, owner.ID, "B")
	if err != nil {
		t.Fatal(err)
	}
	want := full
	want.Cards, want.CardSkins = full.Cards[1:2], nil
	if !reflect.DeepEqual(one, want) {
		t.Fatalf("snapshot of one card=%+v\nwant %+v", one, want)
	}

	none, err := state.AccountSnapshot(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	want.Cards, want.CardFrames = nil, nil
	if !reflect.DeepEqual(none, want) {
		t.Fatalf("snapshot without cards=%+v\nwant %+v", none, want)
	}
}
