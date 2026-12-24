package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type wonderFixture struct {
	state         *Store
	owner, viewer Player
	now           time.Time
}

func newWonderFixture(t *testing.T) *wonderFixture {
	t.Helper()
	ctx := context.Background()
	state, err := Open(ctx, filepath.Join(t.TempDir(), "wonder.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	f := &wonderFixture{state: state, now: time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)}
	state.now = func() time.Time { return f.now }
	if f.owner, err = state.CreatePlayer(ctx, "Owner", 1, 0, true); err != nil {
		t.Fatal(err)
	}
	if f.viewer, err = state.CreatePlayer(ctx, "Viewer", 1, 0, true); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *wonderFixture) add(t *testing.T, id string, forced int) {
	t.Helper()
	pick := WonderPick{ID: id, Kind: WonderPlayer, Source: WonderFromSimulated, OwnerID: "bot", OwnerName: "Bot", Cost: 3, Forced: forced, CreatedAt: f.now, EndsAt: f.now.Add(time.Hour)}
	for _, card := range []string{"CARD_1", "CARD_2", "CARD_3", "CARD_4", "CARD_5"} {
		pick.Elements = append(pick.Elements, WonderElement{CardID: card})
	}
	if err := f.state.AddWonderPicks(context.Background(), f.viewer.ID, []WonderPick{pick}); err != nil {
		t.Fatal(err)
	}
}

func (f *wonderFixture) input(id string) WonderCommit {
	return WonderCommit{PlayerID: f.viewer.ID, PickID: id, TransactionID: "tx-" + id, Index: 1, Cost: 3, Experience: 45}
}

func TestWonderPickIsUsedOnceAndRechargesFromItsUse(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	if _, err := f.state.ChallengeState(ctx, f.viewer.ID); err != nil {
		t.Fatal(err)
	}
	// Stamina full for days must not recharge the points spent now.
	f.now = f.now.Add(72 * time.Hour)
	f.add(t, "pick", -1)
	pick, power, replay, err := f.state.CommitWonderPick(ctx, f.input("pick"))
	if err != nil || replay || pick.Picked != 1 || power.Power != 2 {
		t.Fatalf("pick=%+v power=%+v replay=%v err=%v", pick, power, replay, err)
	}
	if power, err := f.state.ChallengeState(ctx, f.viewer.ID); err != nil || power.Power != 2 {
		t.Fatalf("stamina after the pick = %+v err=%v", power, err)
	}
	again := f.input("pick")
	again.Index = 4
	if pick, power, replay, err = f.state.CommitWonderPick(ctx, again); err != nil || !replay || pick.Picked != 1 || power.Power != 2 {
		t.Fatalf("replay: pick=%+v power=%+v replay=%v err=%v", pick, power, replay, err)
	}
	profile, err := f.state.Snapshot(ctx, f.viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Player.Experience != 45 || len(profile.Cards) != 1 || profile.Cards[0].CardID != "CARD_2" || profile.Cards[0].Quantity != 1 {
		t.Fatalf("experience=%d cards=%+v", profile.Player.Experience, profile.Cards)
	}
	f.add(t, "second", -1)
	if _, _, _, err := f.state.CommitWonderPick(ctx, f.input("second")); !errors.Is(err, ErrInsufficientInventory) {
		t.Fatalf("pick without stamina: %v", err)
	}
}

func TestForcedWonderPickGivesTheChosenCard(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	f.add(t, "pick", -1)
	if err := f.state.ForceWonderPick(ctx, f.viewer.ID, "pick", 4); err != nil {
		t.Fatal(err)
	}
	pick, _, _, err := f.state.CommitWonderPick(ctx, f.input("pick"))
	if err != nil || pick.Picked != 4 {
		t.Fatalf("pick=%+v err=%v", pick, err)
	}
	if err := f.state.ForceWonderPick(ctx, f.viewer.ID, "pick", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("forcing a used pick: %v", err)
	}
}

func TestSnoopedWonderPickIsPaidOnce(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	f.add(t, "pick", -1)
	f.add(t, "other", -1)
	for range 2 {
		if power, err := f.state.SnoopWonderPick(ctx, f.input("pick")); err != nil || power.Power != 2 {
			t.Fatalf("snoop power=%+v err=%v", power, err)
		}
	}
	if _, err := f.state.SnoopWonderPick(ctx, f.input("other")); !errors.Is(err, ErrRuleViolation) {
		t.Fatalf("second open pick: %v", err)
	}
	f.now = f.now.Add(90 * time.Minute) // already paid: ending meanwhile is fine
	if pick, power, _, err := f.state.CommitWonderPick(ctx, f.input("pick")); err != nil || pick.Snooping || power.Power != 2 {
		t.Fatalf("pick=%+v power=%+v err=%v", pick, power, err)
	}
}

func TestExpiredWonderPickMustBeRestored(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	f.add(t, "pick", -1)
	f.now = f.now.Add(61 * time.Minute)
	input := f.input("pick")
	if _, _, _, err := f.state.CommitWonderPick(ctx, input); !errors.Is(err, ErrWonderPickExpired) {
		t.Fatalf("expired pick: %v", err)
	}
	input.Restore = &ShopInventoryChange{Kind: "item", ID: "CLOCK", SubID: "revival_clock", Amount: 1}
	if _, _, _, err := f.state.CommitWonderPick(ctx, input); !errors.Is(err, ErrInsufficientInventory) {
		t.Fatalf("restoring without a watch: %v", err)
	}
	if power, _ := f.state.ChallengeState(ctx, f.viewer.ID); power.Power != ChallengePowerLimit {
		t.Fatalf("a refused pick spent stamina: %+v", power)
	}
	if _, err := f.state.db.ExecContext(ctx, `INSERT INTO player_items(player_id,item_kind,item_id,quantity,obtained_at) VALUES(?,'revival_clock','CLOCK',1,0)`, f.viewer.ID); err != nil {
		t.Fatal(err)
	}
	if pick, _, _, err := f.state.CommitWonderPick(ctx, input); err != nil || pick.Picked != 1 {
		t.Fatalf("restored pick=%+v err=%v", pick, err)
	}
}

func TestRenewalIsAppliedOnce(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	add := func(id string) {
		t.Helper()
		pick := WonderPick{ID: id, Kind: WonderRare, Source: WonderFromSimulated, Forced: -1, CreatedAt: f.now, EndsAt: f.now.Add(time.Hour), Elements: []WonderElement{{CardID: "CARD_1"}}}
		if err := f.state.RenewWonderPicks(ctx, f.viewer.ID, time.Time{}, f.now, []WonderPick{pick}); err != nil {
			t.Fatal(err)
		}
	}
	add("first")
	add("late") // prepared before the first renewal was saved
	picks, err := f.state.WonderPicks(ctx, f.viewer.ID, f.now)
	if err != nil || len(picks) != 1 || picks[0].ID != "first" {
		t.Fatalf("picks=%+v err=%v", picks, err)
	}
}

func TestSharedPackIsListedUntilHidden(t *testing.T) {
	t.Parallel()
	ctx, f := context.Background(), newWonderFixture(t)
	if _, _, err := f.state.RegisterPackOpening(ctx, PackOpening{PlayerID: f.owner.ID, TransactionID: "open", ProductID: "product", PackID: "pack", Packs: []OpeningPack{{TableID: "table", Cards: []string{"A", "B", "C", "D", "E"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.state.SharePackOpening(ctx, f.owner.ID, "open"); err != nil {
		t.Fatal(err)
	}
	if own, err := f.state.UnlistedSharedPacks(ctx, f.owner.ID); err != nil || len(own) != 0 {
		t.Fatalf("own packs=%+v err=%v", own, err)
	}
	shared, err := f.state.UnlistedSharedPacks(ctx, f.viewer.ID)
	if err != nil || len(shared) != 1 || shared[0].OwnerID != f.owner.ID {
		t.Fatalf("shared=%+v err=%v", shared, err)
	}
	if cards, err := f.state.SharedPackCards(ctx, shared[0].EntryID); err != nil || len(cards) != 5 {
		t.Fatalf("shared cards=%v err=%v", cards, err)
	}
	pick := WonderPick{ID: "pick", Kind: WonderPlayer, Source: WonderFromAccount, EntryID: shared[0].EntryID, Forced: -1, Elements: []WonderElement{{CardID: "A"}}, CreatedAt: f.now, EndsAt: f.now.Add(time.Hour)}
	if err := f.state.AddWonderPicks(ctx, f.viewer.ID, []WonderPick{pick}); err != nil {
		t.Fatal(err)
	}
	if err := f.state.HideWonderPick(ctx, f.viewer.ID, "pick"); err != nil {
		t.Fatal(err)
	}
	if shared, err = f.state.UnlistedSharedPacks(ctx, f.viewer.ID); err != nil || len(shared) != 0 {
		t.Fatalf("a hidden pick came back: %+v err=%v", shared, err)
	}
}
