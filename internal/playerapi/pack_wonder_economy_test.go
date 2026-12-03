package playerapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	feedpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/feed"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	packpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pack"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPackPurchaseChargesRequestedHourglasses(t *testing.T) {
	ctx, state, players, master := economyTestProfile(t)
	account, _ := currentPlayer(ctx)
	engine := packlab.New(state, master)
	server := packShopServer{master: master, packs: engine, players: players}
	if err := players.Apply(ctx, account.ID, player.Change{Items: map[string]int64{store.PackHourglassID: 96}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.SetPokeGold(ctx, account.ID, 100); err != nil {
		t.Fatal(err)
	}
	productID := "PRODUCT_A"
	if os.Getenv("PTCGP_TEST_MASTER_DATA") != "" {
		productID = "PC_PS_2610000_01_02_01"
	}
	request := &api.PackShopPurchaseV2_Types_Request{
		TransactionId: "pack-ten", ProductId: productID, Amount: 10,
		HealItems: &packpb.PackPowerHealItems{Chargers: []*itempb.PackPowerCharger{{Type: itempb.PackPowerCharger_Types_TYPE_LARGE, Amount: 96}}},
		UsePowers: []*packpb.PackPowerToUse{{PowerId: "PACK_POWER_NORMAL", Amount: 10}},
	}
	var firstOrder string
	for attempt := range 2 {
		result, err := server.PurchaseV2(ctx, request)
		if err != nil || len(result.GetUnpackOrders()) != 10 {
			t.Fatalf("pack purchase: orders=%d err=%v", len(result.GetUnpackOrders()), err)
		}
		orderID := result.GetPurchaseOrder().GetOrderId()
		if firstOrder != "" && orderID != firstOrder {
			t.Fatal("retry created a new opening")
		}
		firstOrder = orderID
		acquisition := result.GetItemAcquisitionResult()
		hourglasses := acquisition.GetItemState().GetPackPowerChargers()
		gold := acquisition.GetPokeGoldStates()
		if attempt == 0 && (len(hourglasses) != 1 || hourglasses[0].GetAmount() != 0 || len(gold) != 1 || gold[0].GetAmount() != 100) {
			t.Fatalf("unexpected balances: hourglasses=%v gold=%v", hourglasses, gold)
		}
	}
	profile, err := players.Profile(ctx, account.ID)
	if err != nil || ownedItemAmount(profile, store.PackHourglassID) != 0 {
		t.Fatalf("hourglasses after retry: %v, %v", profile.Items, err)
	}
	packState, err := engine.State(ctx, account.ID)
	if err != nil || packState.PokeGold != 100 {
		t.Fatalf("gold after retry: %v, %v", packState, err)
	}
	request.TransactionId = "insufficient-hourglasses"
	request.HealItems.Chargers[0].Amount = 120
	if _, err := server.PurchaseV2(ctx, request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected an insufficient hourglass error, got %v", err)
	}
	history, err := engine.History(ctx, account.ID, 10)
	if err != nil || len(history) != 1 {
		t.Fatalf("pack history has %d openings, err=%v", len(history), err)
	}
}

func TestSimulatedWonderPickGrantsCardAndChargesOnce(t *testing.T) {
	ctx, state, players, master := economyTestProfile(t)
	account, _ := currentPlayer(ctx)
	server := startupFeedServer{players: players, packs: packlab.New(state, master)}
	if err := players.Apply(ctx, account.ID, player.Change{Items: map[string]int64{"CHALLENGE_CHARGER_110030": 12}}); err != nil {
		t.Fatal(err)
	}
	first, err := server.GetTimelineV1(ctx, &api.FeedGetTimelineV1_Types_Request{})
	offers := first.GetTimeline().GetSomeoneFeeds()
	if err != nil || len(offers) != 8 {
		t.Fatalf("Wonder Pick offers=%d err=%v", len(offers), err)
	}
	offer := offers[0]
	feedID := offer.GetSomeoneFeedId()
	cost := offer.GetChallengeInfo().GetRequireFeedStamina()
	if offer.GetPlayer().GetNickname() == "" || len(offer.GetContents().GetCards()) != 5 || cost <= 0 {
		t.Fatalf("invalid Wonder Pick offer: %v", offer)
	}
	snooped, err := server.SnoopV1(ctx, &api.FeedSnoopV1_Types_Request{FeedId: feedID, FeedType: feedpb.FeedType_FEED_TYPE_SOMEONE})
	if err != nil || snooped.GetChallengePower().GetAmount() != store.ChallengePowerLimit-cost {
		t.Fatalf("snoop did not charge %d stamina: %v, %v", cost, snooped, err)
	}
	request := &api.FeedChallengeV2_Types_Request{FeedId: feedID, FeedType: feedpb.FeedType_FEED_TYPE_SOMEONE, ChallengeType: 1}
	var pickedID string
	for range 2 {
		result, err := server.ChallengeV2(ctx, request)
		cards := result.GetPickedCards()
		if err != nil || len(cards) != 1 || (pickedID != "" && pickedID != cards[0].GetCardId()) {
			t.Fatalf("pick returned %v, %v", cards, err)
		}
		pickedID = cards[0].GetCardId()
	}
	profile, err := players.Profile(ctx, account.ID)
	if err != nil || len(profile.Cards) != 1 || profile.Cards[0].Definition.ID != pickedID || profile.Cards[0].Quantity != 1 ||
		profile.Player.Experience != 1100+store.FeedChallengeExperience {
		t.Fatalf("pick did not persist exactly one card and XP: cards=%v, XP=%d, err=%v", profile.Cards, profile.Player.Experience, err)
	}
	renewed, err := server.RenewTimelineV1(ctx, &api.FeedRenewTimelineV1_Types_Request{})
	if err != nil || len(renewed.GetTimeline().GetSomeoneFeeds()) != 8 || renewed.GetChallengePower().GetAmount() != store.ChallengePowerLimit-cost {
		t.Fatalf("renew failed: %v, %v", renewed, err)
	}
	for _, current := range renewed.GetTimeline().GetSomeoneFeeds() {
		if current.GetSomeoneFeedId() == feedID && current.GetChallengeInfo().GetRemainingCount() != 0 {
			t.Fatal("renew allowed a consumed Wonder Pick to be picked again")
		}
	}
	healed, err := server.HealChallengePowerV1(ctx, &api.FeedHealChallengePowerV1_Types_Request{Items: &feedpb.ChallengePowerHealItems{
		Chargers: []*itempb.ChallengePowerCharger{{Type: itempb.ChallengePowerCharger_Types_TYPE_LARGE, Amount: 12}},
	}})
	balance := healed.GetItemAcquisitionResult().GetItemState().GetChallengePowerChargers()
	if err != nil || healed.GetChallengePower().GetAmount() != store.ChallengePowerLimit-cost+1 || len(balance) != 1 || balance[0].GetAmount() != 0 {
		t.Fatalf("Wonder Hourglass balance or stamina did not update: %v, %v", healed, err)
	}
}

func economyTestProfile(t *testing.T) (context.Context, *store.Store, *player.Manager, *catalog.Catalog) {
	t.Helper()
	path := os.Getenv("PTCGP_TEST_MASTER_DATA")
	if path == "" {
		path = testfixture.MasterData(t)
	}
	master, err := catalog.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "economy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	players := player.New(state, master)
	account, err := players.Create(ctx, player.CreateInput{DisplayName: "Economy", Language: "en_US", Country: "US", Level: 7, Experience: 1100, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	return context.WithValue(ctx, playerContextKey{}, account), state, players, master
}
