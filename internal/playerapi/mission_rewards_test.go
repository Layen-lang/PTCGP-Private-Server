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
	presentpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/present"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

func TestMissionPackRewards(t *testing.T) {
	masterPath := os.Getenv("PTCGP_TEST_MASTER_DATA")
	realMaster := masterPath != ""
	if !realMaster {
		masterPath = testfixture.MasterData(t)
	}
	master, err := catalog.Open(masterPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "missions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	players := player.New(state, master)
	account, err := players.Create(ctx, player.CreateInput{DisplayName: "Missions", Language: "en_US", Country: "US", Level: 7, Experience: 1100, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, playerContextKey{}, account)
	missions := startupMissionServer{players: players}
	gifts := startupPresentBoxServer{players: players, packs: packlab.New(state, master), master: master}
	shop := itemShopServer{players: players}

	missionIDs := []string{"MISSION_PACK", "MISSION_HOURGLASS"}
	packCounts := map[string]int64{"PACK_A": 1}
	stepPackID, stepPack := "MISSION_STEP_PACK", "PACK_A"
	stepTicketID, ticket := "MISSION_STEP_TICKET", "TICKET_2608000_EV_01"
	shopID, productID, shopPack := "MISSION_SHOP", "MISSION_PACK_PRODUCT", "PACK_B"
	if realMaster {
		missionIDs = []string{
			"MI_AC_2609000_06_01", "MI_AC_2609000_06_02", "MI_AC_2609000_06_03", "MI_AC_2609000_06_04",
			"MI_AC_2609000_06_05", "MI_AC_2609000_06_06", "MI_AC_2609000_06_07", "MI_AC_2609000_06_08",
			"MI_AC_2610000_07_01", "MI_AC_2610000_07_02", "MI_AC_2610000_07_03", "MI_AC_2610000_07_04",
			"MI_AC_2610000_07_05", "MI_AC_2610000_07_06", "MI_AC_2610000_07_07", "MI_AC_2610000_07_15",
			"MI_AC_2610000_07_16", "MI_AC_2610000_07_17", "MI_AC_2610000_07_18", "MI_AC_2610000_07_19",
			"MI_AC_2610000_07_25", "MI_AC_2610000_07_26", "MI_AC_2610000_07_27",
		}
		packCounts = map[string]int64{"EVP001_0010_00_000": 4, "AN011_0010_00_000": 3, "BN011_0010_00_000": 3}
		stepPackID, stepPack = "MI_GR_RS_2502010_SPECIAL_01_02", "AN003_0010_00_000"
		stepTicketID, ticket = "MI_GR_2610000_2ndANNIVERSARY_01_03", "TICKET_2610000_EV_02"
		shopID, productID, shopPack = "EVENT_2ndANNIV", "SH_CG_EV_2610000_01_01", "AN001_0010_02_000"
	}

	claim := &api.MissionCompleteV2_Types_Request{MissionIds: missionIDs}
	completed, err := missions.CompleteV2(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	acquisition := completed.GetItemAcquisitionResult()
	if len(acquisition.GetAcquiredItems().GetPackPowerChargers()) == 0 {
		t.Fatal("mixed claim failed to include hourglasses")
	}
	for _, present := range acquisition.GetPresents() {
		if present.GetPresentId() == "" || present.GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_OVERFLOW_MISSION_REWARD || present.GetMessageMsid() != "PRESENT_MESSAGE_MSID_9" {
			t.Fatalf("invalid mission gift %v", present)
		}
		id := present.GetPack().GetId()
		packCounts[id] -= int64(present.GetPack().GetAmount())
	}
	for id, remaining := range packCounts {
		if remaining != 0 {
			t.Errorf("pack %s count differed by %d", id, remaining)
		}
	}
	repeat, err := missions.CompleteV2(ctx, claim)
	if err != nil || len(repeat.GetItemAcquisitionResult().GetPresents()) != 0 || len(repeat.GetItemAcquisitionResult().GetAcquiredItems().GetPackPowerChargers()) != 0 {
		t.Fatalf("repeat mission claim = %v, %v", repeat, err)
	}

	stepRequest := &api.MissionCompleteGroupRewardStepV1_Types_Request{MissionGroupRewardStepIds: []string{stepPackID, stepTicketID}}
	steps, err := missions.CompleteGroupRewardStepV1(ctx, stepRequest)
	stepGifts := steps.GetItemAcquisitionResult().GetPresents()
	tickets := steps.GetItemAcquisitionResult().GetAcquiredItems().GetRewardTickets()
	if err != nil || len(stepGifts) != 1 || stepGifts[0].GetPack().GetId() != stepPack || stepGifts[0].GetPack().GetAmount() != 3 || len(tickets) != 1 || tickets[0].GetId() != ticket {
		t.Fatalf("group rewards = %v, %v", steps, err)
	}
	repeatedStep, err := missions.CompleteGroupRewardStepV1(ctx, stepRequest)
	if err != nil || len(repeatedStep.GetItemAcquisitionResult().GetPresents()) != 0 || len(repeatedStep.GetItemAcquisitionResult().GetAcquiredItems().GetRewardTickets()) != 0 {
		t.Fatalf("repeat group claim = %v, %v", repeatedStep, err)
	}

	exchange := &api.ItemShopExchangeV1_Types_Request{ShopId: shopID, ProductId: productID, TransactionId: "mission-ticket-exchange", Amount: 1}
	exchanged, err := shop.ExchangeV1(ctx, exchange)
	exchangeGifts := exchanged.GetItemAcquisitionResult().GetPresents()
	if err != nil || len(exchangeGifts) != 1 || exchangeGifts[0].GetPack().GetId() != shopPack || exchangeGifts[0].GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_SHOP_PURCHASE {
		t.Fatalf("ticket exchange = %v, %v", exchanged, err)
	}
	replayed, err := shop.ExchangeV1(ctx, exchange)
	if err != nil || len(replayed.GetItemAcquisitionResult().GetPresents()) != 0 || replayed.GetPurchaseSummary().GetPurchaseAmount() != 1 {
		t.Fatalf("ticket exchange retry = %v, %v", replayed, err)
	}

	list, err := gifts.ListV1(ctx, &api.PresentBoxListV1_Types_Request{})
	if err != nil || len(list.GetPresents()) != len(acquisition.GetPresents())+2 {
		t.Fatalf("pending gifts = %v, %v", list, err)
	}
	ids := make([]string, 0, len(list.GetPresents()))
	for _, gift := range list.GetPresents() {
		ids = append(ids, gift.GetPresentId())
	}
	opened, err := gifts.ReceiveV1(ctx, &api.PresentBoxReceiveV1_Types_Request{PresentIds: ids})
	if err != nil || len(opened.GetResults()) != len(ids) {
		t.Fatalf("claim all = %v, %v", opened, err)
	}
	for index, result := range opened.GetResults() {
		gift := list.GetPresents()[index]
		orders := result.GetPackResult().GetUnpackOrders()
		if !result.GetIsSuccesse() || !result.GetIsPack() || uint64(len(orders)) != gift.GetPack().GetAmount() {
			t.Fatalf("claim %s failed: %v", gift.GetPack().GetId(), result)
		}
		for _, order := range orders {
			cards := order.GetProduces().GetCardInstances()
			if len(cards) == 0 || (gift.GetPack().GetId() == "EVP001_0010_00_000" && len(cards) != 3) {
				t.Fatalf("claim %s returned %d cards", gift.GetPack().GetId(), len(cards))
			}
			if realMaster && gift.GetPack().GetId() == shopPack {
				card, err := master.Card(cards[len(cards)-1].GetCardInstance().GetCardId())
				if err != nil || (card.Rarity != 600 && card.Rarity != 700) {
					t.Fatalf("guaranteed card rarity = %d, %v", card.Rarity, err)
				}
			}
		}
	}
}
