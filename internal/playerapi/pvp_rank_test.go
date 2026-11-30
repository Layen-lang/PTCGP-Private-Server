package playerapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

// Exercise the registered RPC so a regression to the empty compatibility response is caught.
func TestRankedMenuSeasonResult(t *testing.T) {
	root := testfixture.MasterData(t)
	tables := map[string]string{
		"Schedule": `[{"ScheduleID":"closed","OpenAt":[{"$ext":-1,"$data":"00000001"}],"CloseAt":[{"$ext":-1,"$data":"00000002"}]},
			{"ScheduleID":"open","OpenAt":[{"$ext":-1,"$data":"00000003"}],"IsNoClose":true}]`,
		"PvpRankMatchSeason": `[{"SeasonID":"previous","ScheduleID":"closed","ResultScheduleID":"open"},
			{"SeasonID":"current","ScheduleID":"open"}]`,
		"PvpRankMatchSeasonRank": `[{"RankMatchSeasonRankID":"P1","SeasonID":"previous","MainRank":1,"SubRank":1},{"SeasonID":"current","MainRank":1,"SubRank":1}]`,
		"RankMatchBattleRewards": `[{"SeasonRankID":"P1","RewardIDs":["RW_TICKETS"],"RankingMax":0},{"SeasonRankID":"P1","RewardIDs":["RW_RANKED"],"RankingMax":1000}]`,
		"PvpBattleReward":        `[{"RewardID":"RW_TICKETS","ItemType":7,"ItemID":"SHOPTICKET","Amount":3,"ProbabilityPerMil":1000}]`,
	}
	for _, name := range []string{"RentalDeckV2", "PvpBotDeck", "RentalDeckCard", "RentalDeckV2Card", "PvpBotDeckCard",
		"PvpBotGroupDeck", "PvpRankMatchWinBonus", "EmblemEventStep", "PvpEmblemEventBattle", "PvpCasualBattle", "PvpRankMatchBattleSetting"} {
		tables[name] = "[]"
	}
	for name, rows := range tables {
		if err := os.WriteFile(filepath.Join(root, "fr_FR", name+".json"), []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PTCGP_TEST_MASTER_DATA", root)
	ctx, players, id, conn, closeServer := newTutorialTestServer(t)
	defer closeServer()
	client := api.NewPvpRankClient(conn)
	read := func(wantJoined bool, wantPoints int64, wantTickets uint64) {
		t.Helper()
		got, err := client.GetSeasonResultV1(ctx, &api.PvpRankGetSeasonResultV1_Types_Request{})
		if err != nil {
			t.Fatal(err)
		}
		p := got.GetProfile()
		if p.GetSeasonId() != "previous" || p.GetMainRank() != 1 || p.GetPoint() != wantPoints ||
			got.GetIsJoined() != wantJoined || got.GetItemAcquisitionResult().GetItemState() == nil {
			t.Fatalf("unexpected season result: %v", got)
		}
		var tickets uint64
		for _, currency := range got.GetItemAcquisitionResult().GetAcquiredItems().GetCurrencies() {
			tickets += currency.GetAmount()
		}
		if tickets != wantTickets {
			t.Fatalf("season reward tickets = %d, want %d", tickets, wantTickets)
		}
	}
	if err := players.SavePvpRank(ctx, store.PvpRankState{PlayerID: id, SeasonID: "current", Points: 99, Wins: 4}); err != nil {
		t.Fatal(err)
	}
	read(false, 0, 0)
	if err := players.SavePvpRank(ctx, store.PvpRankState{PlayerID: id, SeasonID: "previous", Points: 12, Wins: 1}); err != nil {
		t.Fatal(err)
	}
	// The final rank's rewards are granted once.
	read(true, 12, 3)
	read(true, 12, 0)
}

func testSeason() catalog.RankSeason {
	return catalog.RankSeason{ID: "S", Ranks: []catalog.SeasonRank{
		{ID: "B1", Order: 1, MainRank: 1, SubRank: 1, MinPoint: 0, MaxPoint: 19, WinPoint: 10, LosePoint: 0},
		{ID: "B2", Order: 2, MainRank: 1, SubRank: 2, MinPoint: 20, MaxPoint: 49, WinPoint: 10, LosePoint: 5, WinBonus: []int64{0, 3, 6}},
		{ID: "M1", Order: 3, MainRank: 2, SubRank: 1, MinPoint: 50, MaxPoint: 99, WinPoint: 10, LosePoint: 7, Relegation: true},
	}}
}

func TestApplyRankWinsWithStreakBonusAndPromotion(t *testing.T) {
	state := store.PvpRankState{Points: 40, Streak: 2}
	shift := applyRank(&state, testSeason(), battle.ResultWin)
	if state.Points != 56 || state.Streak != 3 || state.Wins != 1 {
		t.Fatalf("state = %+v", state)
	}
	if !shift.Promoted || shift.BonusPoints != 6 || shift.MainRankAfter != 2 {
		t.Fatalf("shift = %+v", shift)
	}
}

func TestApplyRankLossKeepsTheRankFloorWithoutRelegation(t *testing.T) {
	state := store.PvpRankState{Points: 22, Streak: 4}
	shift := applyRank(&state, testSeason(), battle.ResultLose)
	if state.Points != 20 || state.Streak != 0 || state.Losses != 1 || shift.Relegated {
		t.Fatalf("state = %+v shift = %+v", state, shift)
	}
}

func TestApplyRankLossCanRelegate(t *testing.T) {
	state := store.PvpRankState{Points: 52}
	shift := applyRank(&state, testSeason(), battle.ResultLose)
	if state.Points != 45 || !shift.Relegated {
		t.Fatalf("state = %+v shift = %+v", state, shift)
	}
}

func TestEmblemProfileReportsTheReachedStep(t *testing.T) {
	event := catalog.EmblemEvent{ID: "1", Steps: []catalog.EmblemEventStep{{ID: "S0", Threshold: 0}, {ID: "S1", Threshold: 1, EmblemItemID: "E1"}, {ID: "S2", Threshold: 5, EmblemItemID: "E2"}}}
	profile := emblemProfile(event, store.PvpEmblemState{Wins: 3})
	if profile.CurrentEmblemStepId != "S1" || profile.TerminalEmblemStepId != "S2" || profile.MaxValue != 5 || profile.Value != 3 {
		t.Fatalf("profile = %+v", profile)
	}
}
