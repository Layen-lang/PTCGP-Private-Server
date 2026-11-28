package playerapi

import (
	"testing"

	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
)

func TestPremiumPassEntitlementStaminaAndMissions(t *testing.T) {
	ctx, players, playerID, conn, closeTest := newTutorialTestServer(t)
	defer closeTest()
	if _, err := api.NewSystemClient(conn).LoginV1(ctx, &api.SystemLoginV1_Types_Request{}); err != nil {
		t.Fatal(err)
	}
	passes, packs, missions := api.NewPassClient(conn), api.NewPackClient(conn), api.NewMissionClient(conn)
	powerIDs := func() []string {
		response, err := packs.GetPackPowerV1(ctx, &api.PackGetPackPowerV1_Types_Request{})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, power := range response.GetPackPowers() {
			ids = append(ids, power.GetPackPowerId())
		}
		return ids
	}

	// Without the pass: no entitlement, only the normal stamina, and the
	// premium missions cannot be claimed.
	entitlements, err := passes.GetEntitlementsV1(ctx, &api.PassGetEntitlementsV1_Types_Request{})
	if err != nil || len(entitlements.GetAvailableEntitlements()) != 0 {
		t.Fatalf("entitlements without pass = %+v err=%v", entitlements, err)
	}
	if ids := powerIDs(); len(ids) != 1 {
		t.Fatalf("pack powers without pass = %v", ids)
	}
	if _, err := missions.CompleteV2(ctx, &api.MissionCompleteV2_Types_Request{MissionIds: []string{"MI_PREMIUM_TEST"}}); err == nil {
		t.Fatal("premium mission claimed without the pass")
	}

	if err := players.SetPremiumPass(ctx, playerID, true); err != nil {
		t.Fatal(err)
	}
	entitlements, err = passes.GetEntitlementsV1(ctx, &api.PassGetEntitlementsV1_Types_Request{})
	if err != nil || len(entitlements.GetAvailableEntitlements()) != 1 {
		t.Fatalf("entitlements with pass = %+v err=%v", entitlements, err)
	}
	entitlement := entitlements.GetAvailableEntitlements()[0]
	if entitlement.GetPassId() != "PREMIUM_PASS" || !entitlement.GetAutoRenewing() || !entitlement.GetEndsAt().AsTime().After(entitlement.GetStartsAt().AsTime()) {
		t.Fatalf("entitlement = %+v", entitlement)
	}
	response, err := packs.GetPackPowerV1(ctx, &api.PackGetPackPowerV1_Types_Request{})
	if err != nil || len(response.GetPackPowers()) != 2 {
		t.Fatalf("pack powers with pass = %+v err=%v", response, err)
	}
	for _, power := range response.GetPackPowers() {
		if power.GetPackPowerId() == "PACK_POWER_PREMIUM" && power.GetAmount() != 1 {
			t.Fatalf("premium stamina = %d, want 1", power.GetAmount())
		}
	}
	if _, err := missions.CompleteV2(ctx, &api.MissionCompleteV2_Types_Request{MissionIds: []string{"MI_PREMIUM_TEST"}}); err != nil {
		t.Fatalf("premium mission with the pass: %v", err)
	}
}
