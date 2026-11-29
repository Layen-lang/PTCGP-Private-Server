package catalog

import (
	"os"
	"testing"
	"time"
)

// TestPvpDataFromLocalGeneration checks the PvP tables of an imported
// generation; set PTCGP_MASTER_DIR to its master/output directory.
func TestPvpDataFromLocalGeneration(t *testing.T) {
	root := os.Getenv("PTCGP_MASTER_DIR")
	if root == "" {
		t.Skip("PTCGP_MASTER_DIR not set")
	}
	c, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := c.Pvp()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.RentalDecks) == 0 || len(data.BotDecks) == 0 || len(data.Seasons) == 0 {
		t.Fatalf("missing PvP data: rental=%d bots=%d seasons=%d", len(data.RentalDecks), len(data.BotDecks), len(data.Seasons))
	}
	for id, deck := range data.RentalDecks {
		if len(deck.Cards) != 20 {
			t.Errorf("rental deck %s has %d cards", id, len(deck.Cards))
		}
	}
	t.Logf("rental=%d bots=%d seasons=%d events=%d", len(data.RentalDecks), len(data.BotDecks), len(data.Seasons), len(data.EmblemEvents))
	season, ok := data.ActiveSeason(time.Now())
	t.Logf("active season %v %s %s..%s ranks=%d", ok, season.ID, season.OpenAt, season.CloseAt, len(season.Ranks))
	for _, event := range data.ActiveEmblemEvents(time.Now()) {
		t.Logf("event %s %q steps=%d rule=%s", event.ID, event.Name, len(event.Steps), event.DeckRuleID)
	}
}
