package playerapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	framepb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_frame"
	skinpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_skin"
	deckpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/deck"
	language "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	pokemon "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pokemon"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
	"google.golang.org/protobuf/proto"
)

func TestDeckPresentationSurvivesSaveReloadAndReorder(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "decks.db")
	state, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { state.Close() }()
	masterPath := os.Getenv("PTCGP_TEST_MASTER_DATA")
	if masterPath == "" {
		masterPath = testfixture.MasterData(t)
	}
	master, err := catalog.Open(masterPath)
	if err != nil {
		t.Fatal(err)
	}
	players := player.New(state, master)
	account, err := players.Create(ctx, player.CreateInput{DisplayName: "Decks", Language: "en_US", Country: "US", Level: 7, TutorialComplete: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, playerContextKey{}, account)
	const id = "PK_10_000010_00"
	if err := players.Apply(ctx, account.ID, player.Change{Cards: map[string]int64{id: 2}}); err != nil {
		t.Fatal(err)
	}
	input := &deckpb.Deck{
		DeckName: "My artwork", DeckCaseType: deckpb.DeckCaseType(3), DeckShieldId: "sleeve", CoinSkinId: "coin", PlayMatId: "mat", DisplayOrder: 2,
		EnergyTypes: []pokemon.EnergyType{pokemon.EnergyType(3)}, PublicSetting: deckpb.PublicSetting_PUBLIC_SETTING_FRIEND_ONLY,
		Slots: []*deckpb.DeckSlot{
			{SlotNumber: 2, MainCardType: deckpb.DeckMainCardType_DECK_MAIN_CARD_TYPE_SUB1, CardInstance: &cardpb.CardInstance{CardId: id, Lang: language.Language_LANGUAGE_JA, ExpansionId: "PROMO-A", CardSkin: &skinpb.CardSkin{CardId: id, CardSkinId: "skin"}}},
			{SlotNumber: 1, MainCardType: deckpb.DeckMainCardType_DECK_MAIN_CARD_TYPE_MAIN, CardInstance: &cardpb.CardInstance{CardId: id, Lang: language.Language_LANGUAGE_FR, ExpansionId: "L1", CardFrame: &framepb.CardFrame{CardId: id, CardFrameId: "frame"}}},
		},
	}
	server := deckServer{players: players}
	saved, err := server.SaveV1(ctx, &api.DeckSaveV1_Types_Request{Deck: input})
	if err != nil {
		t.Fatal(err)
	}
	want := proto.Clone(input).(*deckpb.Deck)
	want.DeckId = saved.GetDeck().GetDeckId()
	if want.DeckId <= 0 || !proto.Equal(want, saved.GetDeck()) {
		t.Fatalf("save lost presentation: got %v want %v", saved.GetDeck(), want)
	}
	if err := players.ChangeDeckOrder(ctx, account.ID, map[int64]int64{want.DeckId: 7}); err != nil {
		t.Fatal(err)
	}
	want.DisplayOrder = 7
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	server.players = player.New(state, master)
	listed, err := server.GetListV1(ctx, &api.DeckGetListV1_Types_Request{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.GetDecks()) != 1 || !proto.Equal(want, listed.GetDecks()[0]) {
		t.Fatalf("reload lost presentation/reorder: got %v want %v", listed, want)
	}
	profile, err := server.players.Profile(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range profile.Cards {
		if card.Definition.ID == id && card.Quantity == 2 {
			return
		}
	}
	t.Fatal("saving deck changed owned cards")
}

func TestDeckPresentationFallbackAndExplicitNoCover(t *testing.T) {
	view := player.CatalogView{Cards: []catalog.Card{
		{ID: "trainer", Kind: catalog.TrainerCard, ExpansionIDs: []string{"A1"}},
		{ID: "pokemon", Kind: catalog.PokemonCard, ExpansionIDs: []string{"A1"}},
	}}
	value := store.Deck{ID: 1, Name: "Legacy", Cards: map[string]int64{"trainer": 1, "pokemon": 1}}
	saved := &deckpb.Deck{Slots: []*deckpb.DeckSlot{
		{SlotNumber: 1, CardInstance: &cardpb.CardInstance{CardId: "pokemon"}},
		{SlotNumber: 2, CardInstance: &cardpb.CardInstance{CardId: "trainer"}},
	}}
	valid, err := proto.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	mismatch := proto.Clone(saved).(*deckpb.Deck)
	mismatch.Slots[0].CardInstance.CardId = "other"
	stale, _ := proto.Marshal(mismatch)
	duplicate := proto.Clone(saved).(*deckpb.Deck)
	duplicate.Slots[1].SlotNumber = 1
	duplicateBytes, _ := proto.Marshal(duplicate)
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"legacy", nil}, {"corrupt", []byte{0xff}}, {"stale cards", stale}, {"duplicate slots", duplicateBytes},
	} {
		t.Run(test.name, func(t *testing.T) {
			value.Presentation = test.data
			got := protoDeck(value, view, language.Language_LANGUAGE_EN)
			if len(got.Slots) != 2 || got.Slots[0].GetCardInstance().GetCardId() != "trainer" || got.Slots[1].GetCardInstance().GetCardId() != "pokemon" || got.Slots[1].GetMainCardType() != deckpb.DeckMainCardType_DECK_MAIN_CARD_TYPE_MAIN || got.Slots[0].GetMainCardType() != 0 {
				t.Fatalf("invalid fallback: %v", got)
			}
		})
	}
	value.Presentation = valid
	got := protoDeck(value, view, language.Language_LANGUAGE_EN)
	if !proto.Equal(&deckpb.Deck{Slots: got.Slots}, saved) {
		t.Fatalf("explicit empty cover/order was overwritten: %v", got)
	}
}
