package playerapi

import (
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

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
