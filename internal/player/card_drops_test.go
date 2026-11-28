package player

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

func newTestManager(t *testing.T) (*Manager, *store.Store, store.Player) {
	t.Helper()
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	master, err := catalog.Open(testfixture.MasterData(t))
	if err != nil {
		t.Fatal(err)
	}
	manager := New(state, master)
	created, err := manager.Create(ctx, CreateInput{DisplayName: "Ondine", Language: "fr_FR", Country: "FR", Level: 1, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	return manager, state, created
}

func TestCardMilestoneDropsAreGrantedOnceAtThreshold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	manager, _, created := newTestManager(t)
	const cardID = "PK_10_000010_00"

	if err := manager.Apply(ctx, created.ID, Change{Cards: map[string]int64{cardID: 9}}); err != nil {
		t.Fatal(err)
	}
	drops, err := manager.RecordCardAcquisitions(ctx, created.ID, map[string]int64{cardID: 1})
	if err != nil || len(drops) != 0 {
		t.Fatalf("drops below threshold = %+v, %v", drops, err)
	}
	if err := manager.Apply(ctx, created.ID, Change{Cards: map[string]int64{cardID: 10}}); err != nil {
		t.Fatal(err)
	}
	drops, err = manager.RecordCardAcquisitions(ctx, created.ID, map[string]int64{cardID: 1})
	if err != nil {
		t.Fatal(err)
	}
	granted := map[catalog.CosmeticKind]CardDrop{}
	for _, drop := range drops {
		granted[drop.Kind] = drop
	}
	if len(drops) != 2 || granted[catalog.CosmeticCardFrame].CosmeticID != "FRAME_1" || granted[catalog.CosmeticCardSkin].Amount != 3 {
		t.Fatalf("drops at threshold = %+v", drops)
	}
	profile, err := manager.Profile(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.CardFrames) != 1 || profile.CardFrames[0].Quantity != 1 || len(profile.CardSkins) != 1 || profile.CardSkins[0].Quantity != 3 {
		t.Fatalf("granted cosmetics: frames=%+v skins=%+v", profile.CardFrames, profile.CardSkins)
	}
	drops, err = manager.RecordCardAcquisitions(ctx, created.ID, map[string]int64{cardID: 1})
	if err != nil || len(drops) != 0 {
		t.Fatalf("repeated drops = %+v, %v", drops, err)
	}
}

func TestCardMilestoneCountsCopiesAlreadySpent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	manager, state, created := newTestManager(t)
	const cardID = "PK_10_000010_00"
	// Ten copies were acquired earlier, then exchanged away.
	if err := state.AddAction(ctx, created.ID, ActionGetCards, cardID, 10, true); err != nil {
		t.Fatal(err)
	}
	if err := manager.Apply(ctx, created.ID, Change{Cards: map[string]int64{cardID: 1}}); err != nil {
		t.Fatal(err)
	}
	drops, err := manager.RecordCardAcquisitions(ctx, created.ID, map[string]int64{cardID: 1})
	if err != nil || len(drops) != 2 {
		t.Fatalf("drops from lifetime count = %+v, %v", drops, err)
	}
}

func TestPackPointExchangeUsesMasterDataAndReportsBalances(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	manager, state, created := newTestManager(t)
	if _, err := state.CommitTutorialGrant(ctx, store.TutorialGrant{PlayerID: created.ID, TutorialID: "PACK_POINTS_TEST", Step: 1, CeilGroup: "TEST", CeilPoints: 100, GuaranteeID: "GP_TEST", GuaranteePoints: 1}); err != nil {
		t.Fatal(err)
	}
	profile, err := manager.Profile(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.PackCeilPoints) != 1 || profile.PackCeilPoints[0] != (store.PackPointStock{GroupID: "TEST", Quantity: 100}) {
		t.Fatalf("pack points = %+v", profile.PackCeilPoints)
	}
	if len(profile.PackGuarantees) != 1 || profile.PackGuarantees[0].Quantity != 1 {
		t.Fatalf("guarantee points = %+v", profile.PackGuarantees)
	}
	if _, _, err := manager.ExchangePackPoints(ctx, created.ID, "tx-unknown-group", "OTHER", "PK_10_000010_00", 1); !errors.Is(err, ErrValidation) {
		t.Fatalf("unknown group error = %v", err)
	}
	cardID := ""
	for _, card := range manager.Catalog().Cards {
		if card.Rarity == 100 {
			if _, err := manager.catalog.PackCeilPointPrice("TEST", card.ID); err == nil {
				cardID = card.ID
				break
			}
		}
	}
	if cardID == "" {
		t.Fatal("fixture has no exchangeable common card")
	}
	remaining, replay, err := manager.ExchangePackPoints(ctx, created.ID, "tx-1", "TEST", cardID, 2)
	if err != nil || replay || remaining != 30 {
		t.Fatalf("exchange = %d, %t, %v; want 30 points left (2 x 35)", remaining, replay, err)
	}
	profile, err = manager.Profile(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.PackCeilPoints[0].Quantity != 30 {
		t.Fatalf("pack points after exchange = %+v", profile.PackCeilPoints)
	}
	for _, owned := range profile.Cards {
		if owned.Definition.ID == cardID {
			if len(owned.Languages) != 1 || owned.Languages[0].Quantity != 2 {
				t.Fatalf("exchanged card languages = %+v", owned.Languages)
			}
			return
		}
	}
	t.Fatalf("exchanged card %q is missing", cardID)
}

func TestDeckHighlightsAndVisibilityPersist(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	manager, _, created := newTestManager(t)
	if err := manager.Apply(ctx, created.ID, Change{Cards: map[string]int64{"PK_10_000010_00": 2, "PK_10_000020_00": 2}}); err != nil {
		t.Fatal(err)
	}
	saved, err := manager.SaveDeck(ctx, created.ID, store.Deck{
		Name: "Plante", Cards: map[string]int64{"PK_10_000010_00": 2, "PK_10_000020_00": 2}, PublicSetting: 3,
		// The third highlight is not in the deck and must be ignored, not rejected.
		MainCards: map[string]int32{"PK_10_000010_00": 1, "PK_10_000020_00": 2, "PK_10_000030_00": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	decks, err := manager.Decks(ctx, created.ID)
	if err != nil || len(decks) != 1 || decks[0].ID != saved.ID {
		t.Fatalf("decks = %+v, %v", decks, err)
	}
	if decks[0].PublicSetting != 3 || len(decks[0].MainCards) != 2 || decks[0].MainCards["PK_10_000010_00"] != 1 || decks[0].MainCards["PK_10_000020_00"] != 2 {
		t.Fatalf("stored deck = %+v", decks[0])
	}
}
