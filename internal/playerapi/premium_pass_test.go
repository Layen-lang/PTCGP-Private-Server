package playerapi

import (
	"os"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	packpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestLocalPremiumPassBenefits(t *testing.T) {
	ctx, state, players, master := economyTestProfile(t)
	account, _ := currentPlayer(ctx)
	engine := packlab.New(state, master)
	pass := passServer{players: players}
	powers := packServer{packs: engine, master: master}
	booster := packShopServer{players: players, packs: engine, master: master}
	missions := startupMissionServer{players: players}
	shop := itemShopServer{players: players}
	missionID, packProduct := "PREMIUM_MISSION", "PRODUCT_A"
	shopProduct, rewardID := "PREMIUM_PRODUCT", "DECKSHIELD_100020_EIEVUI"
	ticketCost := int64(1)
	if os.Getenv("PTCGP_TEST_MASTER_DATA") != "" {
		missionID, packProduct = "MI_AC_2610000_01_01", "PC_PS_2610000_01_02_01"
		shopProduct, rewardID, ticketCost = "SH_CG_PR_002_128", "DECKSHIELD_100950_MEGAGEKKOUGA", 6
	}
	purchase := &api.PackShopPurchaseV2_Types_Request{TransactionId: "premium-booster", ProductId: packProduct, Amount: 1,
		UsePowers: []*packpb.PackPowerToUse{{PowerId: catalog.PremiumPackPowerID, Amount: 1}},
	}
	claim := &api.MissionCompleteV2_Types_Request{MissionIds: []string{missionID}}
	exchange := &api.ItemShopExchangeV1_Types_Request{
		ShopId: catalog.PremiumShopID, ProductId: shopProduct, TransactionId: "premium-accessory", Amount: 1,
	}
	if result, err := pass.GetEntitlementsV1(ctx, nil); err != nil || len(result.GetAvailableEntitlements()) != 0 {
		t.Fatalf("default Premium Pass response = %v, %v", result, err)
	}
	if _, err := booster.PurchaseV2(ctx, purchase); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("premium booster before activation = %v", err)
	}
	if _, err := missions.CompleteV2(ctx, claim); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("premium mission before activation = %v", err)
	}
	if _, err := shop.ExchangeV1(ctx, exchange); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("premium shop before activation = %v", err)
	}

	if err := players.SetPremiumPass(ctx, account.ID, true); err != nil {
		t.Fatal(err)
	}
	result, err := pass.GetEntitlementsV1(ctx, nil)
	entitlements := result.GetAvailableEntitlements()
	if err != nil || len(entitlements) != 1 || entitlements[0].GetPassId() != catalog.PremiumPassID ||
		!entitlements[0].GetEndsAt().AsTime().After(entitlements[0].GetStartsAt().AsTime()) {
		t.Fatalf("active Premium Pass response = %v, %v", result, err)
	}
	checkPower := func(wantPremium int64) {
		t.Helper()
		result, err := powers.GetPackPowerV1(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		amounts := make(map[string]int64)
		for _, power := range result.GetPackPowers() {
			amounts[power.GetPackPowerId()] = power.GetAmount()
		}
		if amounts["PACK_POWER_NORMAL"] != 2 || amounts[catalog.PremiumPackPowerID] != wantPremium {
			t.Fatalf("pack stamina = %v, want 2 normal and %d premium", amounts, wantPremium)
		}
	}
	checkPower(1)
	for range 2 {
		opened, err := booster.PurchaseV2(ctx, purchase)
		if err != nil || len(opened.GetUnpackOrders()) != 1 {
			t.Fatalf("premium opening returned %d orders, err=%v", len(opened.GetUnpackOrders()), err)
		}
	}
	checkPower(0)
	purchase.TransactionId = "second-premium-booster"
	if _, err := booster.PurchaseV2(ctx, purchase); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("second premium opening used a different balance: %v", err)
	}

	claimed, err := missions.CompleteV2(ctx, claim)
	tickets := claimed.GetItemAcquisitionResult().GetAcquiredItems().GetCurrencies()
	if err != nil || len(tickets) != 1 || tickets[0].GetType() != itempb.Currency_Types_TYPE_SUBSCRIPTION_TICKET || tickets[0].GetAmount() != 1 {
		t.Fatalf("premium mission ticket = %v, %v", tickets, err)
	}
	if ticketCost > 1 {
		if err := players.Apply(ctx, account.ID, player.Change{Currencies: map[string]int64{"PREMIUM_TICKET": ticketCost}}); err != nil {
			t.Fatal(err)
		}
	}
	purchased, err := shop.ExchangeV1(ctx, exchange)
	inventory := purchased.GetItemAcquisitionResult()
	items := inventory.GetAcquiredItems().GetPeripheralGoods()
	if err != nil || len(items) != 1 || items[0].GetId() != rewardID || items[0].GetType() != itempb.PeripheralGoods_Types_TYPE_DECK_SHIELD {
		t.Fatalf("premium accessory = %v, %v", items, err)
	}
	for _, currency := range inventory.GetItemState().GetCurrencies() {
		if currency.GetType() == itempb.Currency_Types_TYPE_SUBSCRIPTION_TICKET && currency.GetAmount() != 0 {
			t.Fatalf("premium ticket balance = %d after exchange", currency.GetAmount())
		}
	}
	if err := players.SetPremiumPass(ctx, account.ID, false); err != nil {
		t.Fatal(err)
	}
	if disabled, err := pass.GetEntitlementsV1(ctx, nil); err != nil || len(disabled.GetAvailableEntitlements()) != 0 {
		t.Fatalf("disabled Premium Pass response = %v, %v", disabled, err)
	}
}
