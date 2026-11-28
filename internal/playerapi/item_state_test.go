package playerapi

import (
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

func TestAcquisitionItemStateOnlyListsTouchedCards(t *testing.T) {
	t.Parallel()
	bulbasaur := catalog.Card{ID: "PK_10_000010_00"}
	ivysaur := catalog.Card{ID: "PK_10_000020_00"}
	frame := catalog.Cosmetic{ID: "FRAME_1", Kind: catalog.CosmeticCardFrame}
	profile := player.Profile{
		Cards:          []player.OwnedCard{{Definition: bulbasaur, Quantity: 3}, {Definition: ivysaur, Quantity: 7}},
		Currencies:     []player.OwnedCurrency{{Definition: catalog.Currency{ID: "SHINEDUST", ProtocolType: 2}, Quantity: 40}},
		CardFrames:     []player.OwnedCardCosmetic{{Card: bulbasaur, Definition: frame, Quantity: 1}, {Card: ivysaur, Definition: frame, Quantity: 1}},
		PackCeilPoints: []store.PackPointStock{{GroupID: "A1_STANDARD", Quantity: 55}},
	}
	changes := []store.ShopInventoryChange{{Kind: "card", ID: ivysaur.ID, Amount: 1}}
	result := acquisitionFromChanges(profile, changes, player.CatalogView{Cards: []catalog.Card{bulbasaur, ivysaur}})
	state := result.GetItemState()
	if len(state.GetCardStocks()) != 1 || state.GetCardStocks()[0].GetCardId() != ivysaur.ID || state.GetCardStocks()[0].GetCardAmount() != 7 {
		t.Fatalf("card stocks = %v, want only the acquired card", state.GetCardStocks())
	}
	if len(state.GetCardFrameStocks()) != 1 || state.GetCardFrameStocks()[0].GetCardId() != ivysaur.ID {
		t.Fatalf("frame stocks = %v, want only the acquired card", state.GetCardFrameStocks())
	}
	if len(state.GetCurrencies()) != 1 || len(state.GetPackCeilPoints()) != 1 {
		t.Fatalf("totals = currencies %v, pack points %v; want complete totals", state.GetCurrencies(), state.GetPackCeilPoints())
	}
	if full := toProtoResources(profile); len(full.GetCardStocks()) != 2 || len(full.GetCardFrameStocks()) != 2 {
		t.Fatalf("resource sync must stay complete: %v", full)
	}
}
