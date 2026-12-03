package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

func TestDeckPresentationMigrationAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	state, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { state.Close() }()
	account, _, err := state.EnsurePlayer(ctx, "deck-migration")
	if err != nil {
		t.Fatal(err)
	}
	deck, err := state.SaveDeck(ctx, account.ID, Deck{Name: "Before migration", Cards: map[string]int64{"pokemon": 2}})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the schema shipped before deck presentation was recorded.
	if _, err := state.db.ExecContext(ctx, "ALTER TABLE player_decks DROP COLUMN presentation"); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	decks, err := state.Decks(ctx, account.ID)
	if err != nil || len(decks) != 1 || decks[0].Name != deck.Name || len(decks[0].Presentation) != 0 || decks[0].Cards["pokemon"] != 2 {
		t.Fatalf("migration changed deck: %v %v", decks, err)
	}
	deck.Presentation = []byte{0, 1, 2, 255}
	if _, err := state.SaveDeck(ctx, account.ID, deck); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	decks, err = state.Decks(ctx, account.ID)
	if err != nil || len(decks) != 1 || !bytes.Equal(decks[0].Presentation, deck.Presentation) || decks[0].Cards["pokemon"] != 2 {
		t.Fatalf("presentation did not persist: %v %v", decks, err)
	}
}
