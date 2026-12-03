package playerapi

import (
	"os"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
)

func TestDeluxePackProductsGrantFourCardsXPAndPackPoints(t *testing.T) {
	if os.Getenv("PTCGP_TEST_MASTER_DATA") == "" {
		t.Skip("requires installed game master data")
	}
	for _, product := range []string{"PC_PS_2509000_01_01_01", "PC_PS_2609000_01_01_01"} {
		t.Run(product, func(t *testing.T) {
			ctx, state, players, master := economyTestProfile(t)
			current, _ := currentPlayer(ctx)
			before, err := players.Profile(ctx, current.ID)
			if err != nil {
				t.Fatal(err)
			}
			engine := packlab.New(state, master)
			server := packShopServer{master: master, packs: engine, players: players}
			request := &api.PackShopPurchaseV2_Types_Request{ProductId: product, TransactionId: "deluxe-test", Amount: 1}
			response, err := server.PurchaseV2(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.UnpackOrders) != 1 || len(response.UnpackOrders[0].Produces.CardInstances) != 4 {
				t.Fatalf("unexpected Deluxe pack cards: %v", response.UnpackOrders)
			}
			if response.PackCeilPoint.GetAmount() != 5 {
				t.Fatalf("pack points=%d", response.PackCeilPoint.GetAmount())
			}
			after, err := players.Profile(ctx, current.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Player.Experience != before.Player.Experience+25 {
				t.Fatalf("XP did not increase by 25")
			}
			if _, err := server.PurchaseV2(ctx, request); err != nil {
				t.Fatal(err)
			}
			replay, err := players.Profile(ctx, current.ID)
			if err != nil {
				t.Fatal(err)
			}
			if replay.Player.Experience != after.Player.Experience {
				t.Fatal("replayed purchase awarded XP twice")
			}
		})
	}
}
