// ptcgp-deck-repair restores missing deck presentation from successful saves in
// local traffic logs. Stop hosting and back up the database before using -apply.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	deckpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/deck"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

type loggedDeck struct {
	at   time.Time
	deck *deckpb.Deck
}
type capturedBody struct {
	Data      json.RawMessage `json:"data"`
	Truncated bool            `json:"truncated"`
}
type capturedSave struct {
	At                time.Time `json:"capturedAt"`
	Player            string    `json:"playerId"`
	Method, Status    string
	Request, Response capturedBody
}

func main() {
	database := flag.String("database", "", "existing save database")
	logs := flag.String("logs", "", "runtime directory containing traffic.jsonl and rotated logs")
	playerID := flag.String("player", "", "exact player ID to repair")
	apply := flag.Bool("apply", false, "write missing presentation only (default: preview)")
	flag.Parse()
	if *database == "" || *logs == "" || *playerID == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := repair(context.Background(), *database, *logs, *playerID, *apply); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func latestSaves(root, playerID string) (map[int64]loggedDeck, error) {
	latest := map[int64]loggedDeck{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "traffic.jsonl") {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			// Deck bodies can contain many slots; other traffic need not be decoded.
			if !strings.Contains(scanner.Text(), "player_api.Deck/SaveV1") {
				continue
			}
			var row capturedSave
			if json.Unmarshal(scanner.Bytes(), &row) != nil || row.Method != "/takasho.schema.lettuce_server.player_api.Deck/SaveV1" || row.Status != "OK" || row.Player != playerID || row.Request.Truncated {
				continue
			}
			var request api.DeckSaveV1_Types_Request
			if protojson.Unmarshal(bodyJSON(row.Request.Data), &request) != nil || request.GetDeck() == nil {
				continue
			}
			deck := request.GetDeck()
			if deck.GetDeckId() <= 0 {
				var response api.DeckSaveV1_Types_Response
				if protojson.Unmarshal(bodyJSON(row.Response.Data), &response) != nil {
					continue
				}
				deck.DeckId = response.GetDeck().GetDeckId()
			}
			if deck.GetDeckId() <= 0 {
				continue
			}
			if old, ok := latest[deck.DeckId]; !ok || row.At.After(old.at) {
				latest[deck.DeckId] = loggedDeck{row.At, deck}
			}
		}
		return scanner.Err()
	})
	return latest, err
}

func bodyJSON(data json.RawMessage) []byte {
	var encoded string
	if json.Unmarshal(data, &encoded) == nil {
		return []byte(encoded)
	}
	return data
}

func repair(ctx context.Context, database, logs, playerID string, apply bool) error {
	if _, err := os.Stat(database); err != nil {
		return err
	}
	latest, err := latestSaves(logs, playerID)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", database)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var hasPresentation int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('player_decks') WHERE name='presentation'").Scan(&hasPresentation); err != nil {
		return err
	}
	if apply && hasPresentation == 0 {
		return fmt.Errorf("new server migration must run before applying the repair")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	column := "X''"
	if hasPresentation > 0 {
		column = "presentation"
	}
	rows, err := tx.QueryContext(ctx, "SELECT deck_id,name,"+column+" FROM player_decks WHERE player_id=? ORDER BY CAST(deck_id AS INTEGER)", playerID)
	if err != nil {
		return err
	}
	type currentDeck struct {
		id, name     string
		presentation []byte
	}
	var decks []currentDeck
	for rows.Next() {
		var d currentDeck
		if err := rows.Scan(&d.id, &d.name, &d.presentation); err != nil {
			rows.Close()
			return err
		}
		decks = append(decks, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	count := 0
	for _, d := range decks {
		if len(d.presentation) > 0 {
			fmt.Printf("Skip deck %s: presentation already saved\n", d.id)
			continue
		}
		id, err := strconv.ParseInt(d.id, 10, 64)
		if err != nil {
			return err
		}
		saved, ok := latest[id]
		if !ok {
			fmt.Printf("Skip deck %s: no saved request\n", d.id)
			continue
		}
		cardRows, err := tx.QueryContext(ctx, "SELECT card_id,quantity FROM player_deck_cards WHERE player_id=? AND deck_id=?", playerID, d.id)
		if err != nil {
			return err
		}
		cards := map[string]int64{}
		for cardRows.Next() {
			var cardID string
			var quantity int64
			if err := cardRows.Scan(&cardID, &quantity); err != nil {
				cardRows.Close()
				return err
			}
			cards[cardID] = quantity
		}
		if err := cardRows.Err(); err != nil {
			cardRows.Close()
			return err
		}
		cardRows.Close()
		if !matches(saved.deck, cards) {
			fmt.Printf("Skip deck %s: saved request differs from current cards\n", d.id)
			continue
		}
		data, err := proto.Marshal(saved.deck)
		if err != nil {
			return err
		}
		if apply {
			if _, err := tx.ExecContext(ctx, "UPDATE player_decks SET presentation=? WHERE player_id=? AND deck_id=? AND length(presentation)=0", data, playerID, d.id); err != nil {
				return err
			}
		}
		fmt.Printf("%s deck %s (%s) from %s\n", map[bool]string{false: "Would restore", true: "Restored"}[apply], d.id, d.name, saved.at.Format(time.RFC3339))
		count++
	}
	if apply {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	fmt.Printf("Matching decks: %d; applied: %t\n", count, apply)
	return nil
}

func matches(deck *deckpb.Deck, cards map[string]int64) bool {
	counts := map[string]int64{}
	numbers := map[uint64]bool{}
	for _, slot := range deck.GetSlots() {
		id, number := slot.GetCardInstance().GetCardId(), slot.GetSlotNumber()
		if id == "" || cards[id] <= 0 || number == 0 || number > 20 || numbers[number] {
			return false
		}
		numbers[number] = true
		counts[id]++
	}
	for id, quantity := range cards {
		if counts[id] != quantity {
			return false
		}
	}
	return true
}
