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
	itemacquisition "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item_acquisition"
	presentpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/present"
	solopb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/solo_battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

func TestSoloBattleFirstClearRewards(t *testing.T) {
	masterPath := os.Getenv("PTCGP_TEST_MASTER_DATA")
	battleID, packID := "BEGINNER_C1_01", "CN001_0010_00_000"
	if masterPath == "" {
		masterPath = testfixture.MasterData(t)
		battleID, packID = "fixture-solo", "PACK_A"
	}
	master, err := catalog.Open(masterPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, previousClear := range []bool{false, true} {
		name := "first win"
		if previousClear {
			name = "saved win"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			state, err := store.Open(ctx, filepath.Join(t.TempDir(), "solo.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer state.Close()
			players := player.New(state, master)
			account, err := players.Create(ctx, player.CreateInput{DisplayName: "Solo", Language: "en_US", Country: "US", Level: 6, Experience: 1075, TutorialComplete: true})
			if err != nil {
				t.Fatal(err)
			}
			ctx = context.WithValue(ctx, playerContextKey{}, account)
			solo := startupSoloBattleServer{players: players}
			gifts := startupPresentBoxServer{players: players, packs: packlab.New(state, master), master: master}
			system := &Server{players: players}
			start := func() string {
				t.Helper()
				token, err := players.StartSoloBattle(ctx, account.ID, battleID)
				if err != nil {
					t.Fatal(err)
				}
				return token
			}
			finish := func(token string, result solopb.SoloBattleResultType, wantFirst bool) *itemacquisition.ItemAcquisitionResult {
				t.Helper()
				response, err := solo.FinishStepupBattleV1(ctx, &api.SoloBattleFinishStepupBattleV1_Types_Request{
					BattleId: battleID, BattleSessionToken: token, ResultType: result,
				})
				if err != nil || response.GetIsFirstClear() != wantFirst {
					t.Fatalf("finish first=%v, err=%v, want first=%v", response.GetIsFirstClear(), err, wantFirst)
				}
				return response.GetItemAcquisitionResult()
			}
			login := func() *itemacquisition.ItemAcquisitionResult {
				t.Helper()
				response, err := system.LoginV1(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				return response.GetItemAcquisitionResult()
			}
			var reward *itemacquisition.ItemAcquisitionResult
			if previousClear {
				for range 2 {
					if _, _, err := state.FinishSoloBattle(ctx, account.ID, start(), 1, nil); err != nil {
						t.Fatal(err)
					}
				}
				reward = login()
			} else {
				loss := finish(start(), 2, false)
				if len(loss.GetAcquiredItems().GetExps()) != 0 {
					t.Fatal("loss awarded XP")
				}
				token := start()
				reward = finish(token, 1, true)
				if len(finish(token, 1, false).GetAcquiredItems().GetExps()) != 0 {
					t.Fatal("finish retry awarded XP")
				}
			}
			exps := reward.GetAcquiredItems().GetExps()
			if len(exps) != 1 || exps[0].GetAmount() != 25 || reward.GetItemState().GetExpStock().GetExp() != 1100 {
				t.Fatalf("first-clear XP=%v, stock=%v", exps, reward.GetItemState().GetExpStock())
			}
			finish(start(), 1, false)
			if len(login().GetAcquiredItems().GetExps()) != 0 {
				t.Fatal("repeat login awarded XP")
			}
			list, err := gifts.ListV1(ctx, &api.PresentBoxListV1_Types_Request{})
			presents := list.GetPresents()
			if err != nil || len(presents) != 1 || presents[0].GetPack().GetId() != packID || presents[0].GetMessageMsid() != "PRESENT_MESSAGE_MSID_10" ||
				presents[0].GetPresentRoute() != presentpb.PresentItem_Types_PRESENT_ROUTE_OVERFLOW_SOLO_BATTLE_REWARD {
				t.Fatalf("first-clear gifts=%v, err=%v", presents, err)
			}
			claim := &api.PresentBoxReceiveV1_Types_Request{PresentId: presents[0].GetPresentId()}
			opened, err := gifts.ReceiveV1(ctx, claim)
			orders := opened.GetPackResult().GetUnpackOrders()
			if err != nil || !opened.GetResult().GetIsSuccesse() || !opened.GetIsPack() || len(orders) != 1 {
				t.Fatalf("pack claim returned %d orders, err=%v", len(orders), err)
			}
			table, err := master.PackTable(orders[0].GetPackTableId())
			expectedCards := len(table.Slots)
			if err != nil || expectedCards == 0 || len(orders[0].GetProduces().GetCardInstances()) != expectedCards {
				t.Fatalf("opened pack did not match its draw table: %s, err=%v", orders[0].GetPackTableId(), err)
			}
			if retry, err := gifts.ReceiveV1(ctx, claim); err != nil || retry.GetResult().GetIsSuccesse() {
				t.Fatalf("pack claim retry=%v, err=%v", retry, err)
			}
			profile, err := players.Profile(ctx, account.ID)
			if err != nil {
				t.Fatal(err)
			}
			var cardCount int64
			for _, card := range profile.Cards {
				cardCount += card.Quantity
			}
			if profile.Player.Experience != 1100 || cardCount != int64(expectedCards) {
				t.Fatalf("after claim XP=%d, card count=%d", profile.Player.Experience, cardCount)
			}
		})
	}
}
