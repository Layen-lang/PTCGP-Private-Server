package playerapi

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	presentpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/present"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

func TestShopPacksAndBonusesArriveInThePresentBoxAndOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	master, err := catalog.Open(testfixture.MasterData(t))
	if err != nil {
		t.Fatal(err)
	}
	players := player.New(state, master)
	created, err := players.Create(ctx, player.CreateInput{DisplayName: "Ondine", Language: "fr_FR", Country: "FR", Level: 1, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := players.Apply(ctx, created.ID, player.Change{Items: map[string]int64{"TICKET_2608000_EV_01": 1}}); err != nil {
		t.Fatal(err)
	}
	playerCtx := context.WithValue(ctx, playerContextKey{}, created)

	shop := itemShopServer{players: players}
	purchase, err := shop.PurchaseV1(playerCtx, &api.ItemShopPurchaseV1_Types_Request{ShopId: "EVENT_ROCKET_DUMMY", ProductId: "PACK_PRODUCT", TransactionId: "tx-pack", Amount: 1})
	if err != nil {
		t.Fatalf("purchase: %v", err)
	}
	presents := purchase.GetItemAcquisitionResult().GetPresents()
	if len(presents) != 2 || presents[0].GetPack().GetId() != "PACK_A" || presents[0].GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_SHOP_PURCHASE || presents[1].GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_SHOP_BONUS {
		t.Fatalf("purchase presents = %v", presents)
	}
	// The goods are an item, not a profile decoration: the profile stays readable.
	profile, err := players.Profile(ctx, created.ID)
	if err != nil {
		t.Fatalf("profile after buying goods: %v", err)
	}
	goods := false
	for _, owned := range profile.Items {
		goods = goods || owned.Definition.ID == "BOARD_100110_EIEVUI"
	}
	if !goods {
		t.Fatalf("bought goods are missing from items: %+v", profile.Items)
	}

	box := startupPresentBoxServer{players: players, packs: packlab.New(state, master), master: master}
	listed, err := box.ListV1(playerCtx, &api.PresentBoxListV1_Types_Request{})
	if err != nil || len(listed.GetPresents()) != 2 {
		t.Fatalf("present list = %v, %v", listed, err)
	}
	for _, present := range listed.GetPresents() {
		if present.GetPresentId() == "" || present.GetPack().GetId() != "PACK_A" || !present.GetIsForever() {
			t.Fatalf("listed present = %v", present)
		}
	}
	received, err := box.ReceiveV1(playerCtx, &api.PresentBoxReceiveV1_Types_Request{PresentIds: []string{listed.GetPresents()[0].GetPresentId(), listed.GetPresents()[1].GetPresentId()}})
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	if len(received.GetResults()) != 2 {
		t.Fatalf("results = %v", received.GetResults())
	}
	opened := 0
	for _, result := range received.GetResults() {
		if !result.GetIsSuccesse() || !result.GetIsPack() || len(result.GetPackResult().GetUnpackOrders()) != 1 {
			t.Fatalf("pack result = %v", result)
		}
		opened += len(result.GetPackResult().GetUnpackOrders()[0].GetProduces().GetCardInstances())
	}
	if opened == 0 || len(received.GetItemAcquisitionResult().GetAcquiredItems().GetCardInstances()) != opened {
		t.Fatalf("opened %d cards, acquired %v", opened, received.GetItemAcquisitionResult().GetAcquiredItems())
	}
	after, err := box.ListV1(playerCtx, &api.PresentBoxListV1_Types_Request{})
	if err != nil || len(after.GetPresents()) != 0 {
		t.Fatalf("presents after receipt = %v, %v", after, err)
	}
	again, err := box.ReceiveV1(playerCtx, &api.PresentBoxReceiveV1_Types_Request{PresentId: listed.GetPresents()[0].GetPresentId()})
	if err != nil || again.GetResult().GetIsSuccesse() || again.GetResult().GetFailure() == nil {
		t.Fatalf("second receipt = %v, %v", again, err)
	}
}

func TestThanksGiveAShopTicketWithinTheDailyLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	master, err := catalog.Open(testfixture.MasterData(t))
	if err != nil {
		t.Fatal(err)
	}
	players := player.New(state, master)
	sender, err := players.Create(ctx, player.CreateInput{DisplayName: "Pierre", Language: "fr_FR", Country: "FR", Level: 1, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	target, err := players.Create(ctx, player.CreateInput{DisplayName: "Ondine", Language: "fr_FR", Country: "FR", Level: 1, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := players.SendThankReward(ctx, sender.ID, target.ID, 2); err != nil {
		t.Fatal(err)
	}
	box := startupPresentBoxServer{players: players, packs: packlab.New(state, master), master: master}
	targetCtx := context.WithValue(ctx, playerContextKey{}, target)
	listed, err := box.ListV1(targetCtx, &api.PresentBoxListV1_Types_Request{})
	if err != nil || len(listed.GetPresents()) != 1 {
		t.Fatalf("present list = %v, %v", listed, err)
	}
	thanks := listed.GetPresents()[0]
	if thanks.GetIsEmpty() || thanks.GetCurrency().GetAmount() != 1 || thanks.GetCurrency().GetType() != 3 || thanks.GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_FEED_GET_CHALLENGE_THANK || thanks.GetSender().GetNickname() != "Pierre" || thanks.GetSender().GetPlayerId() != sender.ID {
		t.Fatalf("thanks present = %v", thanks)
	}
	received, err := box.ReceiveV1(targetCtx, &api.PresentBoxReceiveV1_Types_Request{PresentId: thanks.GetPresentId()})
	if err != nil || !received.GetResult().GetIsSuccesse() || len(received.GetResult().GetItemAcquisitionResult().GetAcquiredItems().GetCurrencies()) != 1 {
		t.Fatalf("receive thanks = %v, %v", received, err)
	}
	// Five more thanks the same day: only four tickets remain for today.
	for index := range 5 {
		other, err := players.Create(ctx, player.CreateInput{DisplayName: fmt.Sprintf("Fan %d", index), Language: "fr_FR", Country: "FR", Level: 1, TutorialComplete: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := players.SendThankReward(ctx, other.ID, target.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	listed, err = box.ListV1(targetCtx, &api.PresentBoxListV1_Types_Request{})
	if err != nil || len(listed.GetPresents()) != 5 {
		t.Fatalf("present list = %v, %v", listed, err)
	}
	var ids []string
	for _, present := range listed.GetPresents() {
		ids = append(ids, present.GetPresentId())
	}
	all, err := box.ReceiveV1(targetCtx, &api.PresentBoxReceiveV1_Types_Request{PresentIds: ids})
	if err != nil {
		t.Fatal(err)
	}
	empty := 0
	for _, result := range all.GetResults() {
		if !result.GetIsSuccesse() {
			t.Fatalf("thanks receipt failed: %v", result)
		}
		if len(result.GetItemAcquisitionResult().GetAcquiredItems().GetCurrencies()) == 0 {
			empty++
		}
	}
	if empty != 1 {
		t.Fatalf("thanks past the daily limit = %d, want 1", empty)
	}
	profile, err := players.Profile(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	var tickets int64
	for _, currency := range profile.Currencies {
		if currency.Definition.ID == "SHOPTICKET" {
			tickets = currency.Quantity
		}
	}
	if tickets != 5 {
		t.Fatalf("shop tickets = %d, want 5", tickets)
	}
}
