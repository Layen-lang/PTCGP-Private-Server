package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	deckpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/deck"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestRepairUsesLatestSuccessfulOwnerSaveAndOnlyFillsMatchingPresentation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "save.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE player_decks(player_id TEXT,deck_id TEXT,name TEXT,presentation BLOB);
 CREATE TABLE player_deck_cards(player_id TEXT,deck_id TEXT,card_id TEXT,quantity INTEGER);
 INSERT INTO player_decks VALUES('owner','1','Art',X''),('owner','2','Changed',X''),('owner','3','Already saved',X'FF'),('owner','4','No logs',X'');
 INSERT INTO player_deck_cards VALUES('owner','1','pokemon',1),('owner','2','different',1),('owner','3','pokemon',1),('owner','4','pokemon',1);`)
	if err != nil {
		t.Fatal(err)
	}
	deck := &deckpb.Deck{Slots: []*deckpb.DeckSlot{{SlotNumber: 1, CardInstance: &cardpb.CardInstance{CardId: "pokemon"}}}}
	write := func(name string, id int64, player, status string, at int, role deckpb.DeckMainCardType) {
		t.Helper()
		copy := proto.Clone(deck).(*deckpb.Deck)
		copy.DeckId = id
		copy.Slots[0].MainCardType = role
		body, err := protojson.Marshal(&api.DeckSaveV1_Types_Request{Deck: copy})
		if err != nil {
			t.Fatal(err)
		}
		line, err := json.Marshal(capturedSave{At: time.Unix(int64(at), 0), Player: player, Method: "/takasho.schema.lettuce_server.player_api.Deck/SaveV1", Status: status, Request: capturedBody{Data: body}})
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	write("traffic.jsonl", 1, "owner", "OK", 10, deckpb.DeckMainCardType(2))
	write("traffic.jsonl.1", 1, "owner", "OK", 20, deckpb.DeckMainCardType(1))
	write("traffic.jsonl", 1, "owner", "ERROR", 30, deckpb.DeckMainCardType(3))
	write("traffic.jsonl", 1, "other", "OK", 40, deckpb.DeckMainCardType(3))
	for _, id := range []int64{2, 3, 8} {
		write("traffic.jsonl", id, "owner", "OK", 10, deckpb.DeckMainCardType(1))
	}
	latest, err := latestSaves(root, "owner")
	if err != nil || latest[1].deck.Slots[0].MainCardType != deckpb.DeckMainCardType(1) {
		t.Fatalf("latest owner save: %v %v", latest, err)
	}
	ctx := context.Background()
	if err := repair(ctx, path, root, "owner", false); err != nil {
		t.Fatal(err)
	}
	var blob []byte
	if err := db.QueryRow("SELECT presentation FROM player_decks WHERE deck_id='1'").Scan(&blob); err != nil || len(blob) != 0 {
		t.Fatalf("preview changed data: %x %v", blob, err)
	}
	if err := repair(ctx, path, root, "owner", true); err != nil {
		t.Fatal(err)
	}
	if err := repair(ctx, path, root, "owner", true); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT presentation FROM player_decks WHERE deck_id='1'").Scan(&blob); err != nil {
		t.Fatal(err)
	}
	var restored deckpb.Deck
	if err := proto.Unmarshal(blob, &restored); err != nil || !proto.Equal(&restored, latest[1].deck) {
		t.Fatalf("wrong recovered artwork: %v %v", &restored, err)
	}
	var untouched int
	if err := db.QueryRow("SELECT count(*) FROM player_decks WHERE (deck_id IN ('2','4') AND length(presentation)=0) OR (deck_id='3' AND hex(presentation)='FF')").Scan(&untouched); err != nil || untouched != 3 {
		t.Fatalf("unrelated presentation changed: %d %v", untouched, err)
	}
	var cardCount int
	if err := db.QueryRow("SELECT sum(quantity) FROM player_deck_cards").Scan(&cardCount); err != nil || cardCount != 4 {
		t.Fatalf("deck cards changed: %d %v", cardCount, err)
	}
}
