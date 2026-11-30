package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestEditPvpProgressPreservesUneditedCounters(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	player, _, err := s.EnsurePlayer(ctx, "pvp-edit")
	if err != nil {
		t.Fatal(err)
	}
	rank := PvpRankState{PlayerID: player.ID, SeasonID: "s", Points: 30, Wins: 8, Losses: 2, Streak: 3}
	if err := s.SavePvpRank(ctx, rank); err != nil {
		t.Fatal(err)
	}
	points, wins := int64(0), int64(7)
	edit := PvpProgressEdit{SeasonID: rank.SeasonID, SeasonPoints: &points, EventID: "e", EventWins: &wins}
	if err := s.EditPvpProgress(ctx, player.ID, edit); err != nil {
		t.Fatal(err)
	}
	got, err := s.PvpRank(ctx, player.ID, rank.SeasonID)
	if err != nil || got.Points != 0 || got.Wins != 8 || got.Losses != 2 || got.Streak != 3 {
		t.Fatalf("edited rank = %+v, err = %v", got, err)
	}
	wins = 1
	if err := s.EditPvpProgress(ctx, player.ID, edit); err != nil {
		t.Fatal(err)
	}
	event, err := s.PvpEmblem(ctx, player.ID, "e")
	if err != nil || event.Wins != 1 || event.Battles != 7 {
		t.Fatalf("edited event = %+v, err = %v", event, err)
	}
	// A failing event write must roll back the ranked edit in the same request.
	points, wins = 20, -1
	if err := s.EditPvpProgress(ctx, player.ID, edit); err == nil {
		t.Fatal("expected negative wins to violate the constraint")
	}
	got, err = s.PvpRank(ctx, player.ID, rank.SeasonID)
	if err != nil || got.Points != 0 {
		t.Fatalf("partially persisted edit: %+v, err = %v", got, err)
	}
}

func TestPvpRewardsAreGrantedOnce(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	player, _, err := s.EnsurePlayer(ctx, "pvp-rewards")
	if err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := s.db.QueryRowContext(ctx, `SELECT experience FROM players WHERE player_id=?`, player.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	record := PvpRecord{PlayerID: player.ID, Mode: "random", BattleID: "battle-1", Result: 1}
	rewards := []ShopInventoryChange{{Kind: "exp", Amount: 15}, {Kind: "pack", ID: "PACK", Amount: 1, Route: 72}}
	for attempt, want := range []bool{true, false} {
		added, err := s.AddPvpRecord(ctx, record, rewards)
		if err != nil || added != want {
			t.Fatalf("attempt %d: added = %v, err = %v", attempt, added, err)
		}
	}
	for attempt, want := range []bool{true, false} {
		claimed, err := s.ClaimPvpRewards(ctx, player.ID, "season:S", []ShopInventoryChange{{Kind: "currency", ID: "SHOPTICKET", Amount: 2}})
		if err != nil || claimed != want {
			t.Fatalf("claim %d: claimed = %v, err = %v", attempt, claimed, err)
		}
	}
	var experience, presents, tickets int64
	if err := s.db.QueryRowContext(ctx, `SELECT experience FROM players WHERE player_id=?`, player.ID).Scan(&experience); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM player_presents WHERE player_id=? AND route=72`, player.ID).Scan(&presents); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT quantity FROM player_currencies WHERE player_id=? AND currency_id='SHOPTICKET'`, player.ID).Scan(&tickets); err != nil {
		t.Fatal(err)
	}
	if experience-before != 15 || presents != 1 || tickets != 2 {
		t.Fatalf("experience +%d, presents %d, tickets %d", experience-before, presents, tickets)
	}
}
