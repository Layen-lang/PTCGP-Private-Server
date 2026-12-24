package playerapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	cardframe "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_frame"
	cardskin "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_skin"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	itemacquisition "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item_acquisition"
	languagepb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// acquisitionFromChanges mirrors the inventory delta returned by the official
// server after a claim. The authoritative post-transaction totals remain in
// ItemState; AcquiredItems and AcceptedItems describe this claim only.
func acquisitionFromChanges(profile player.Profile, changes []store.ShopInventoryChange, master player.CatalogView) *itemacquisition.ItemAcquisitionResult {
	result := emptyItemAcquisitionResult(profile)
	language := languageForProfile(profile)
	for _, change := range changes {
		if change.Route != 0 {
			// Sent to the present box: reported as a present, received later.
			present := presentItemFromAward(store.PresentAward{Kind: change.Kind, ID: change.ID, SubID: change.SubID, Amount: change.Amount}, change.Route, master, language)
			present.PresentId = change.PresentID
			present.CreatedAt = timestamppb.New(time.Now().UTC())
			result.Presents = append(result.Presents, present)
			continue
		}
		if change.Kind == "exp" && change.Amount > 0 {
			result.AcquiredItems.Exps = append(result.AcquiredItems.Exps, &itempb.Exp{Amount: change.Amount})
			result.AcceptedItems.Exps = append(result.AcceptedItems.Exps, &itempb.Exp{Amount: change.Amount})
			continue
		}
		appendInventoryChange(result.AcquiredItems, change, master, language)
		appendInventoryChange(result.AcceptedItems, change, master, language)
		if change.Kind == "poke_gold" && change.Amount > 0 {
			result.PokeGoldStates = append(result.PokeGoldStates, &itempb.PokeGold{Paid: false, Amount: uint64(change.Amount)})
		}
	}
	includeItemState(result, profile, nil, result.AcquiredItems)
	return result
}

// includeItemState adds to ItemState the post-transaction entries of the
// cards, Flairs, frames, peripheral goods and profile decorations listed in
// inventories, plus the stocks of extraCards (cards a request consumed).
// Like the official server, ItemState then describes the touched resources
// instead of repeating the whole collection in every response.
func includeItemState(result *itemacquisition.ItemAcquisitionResult, profile player.Profile, extraCards []string, inventories ...*itempb.InventoryItems) {
	if result == nil {
		return
	}
	filter := &resourceFilter{cards: map[string]bool{}, peripherals: map[string]bool{}, decorations: map[string]bool{}}
	for _, cardID := range extraCards {
		filter.cards[cardID] = true
	}
	for _, items := range inventories {
		for _, card := range items.GetCardInstances() {
			filter.cards[card.GetCardInstance().GetCardId()] = true
		}
		for _, stock := range items.GetCardSkinStocks() {
			filter.cards[stock.GetCardId()] = true
		}
		for _, stock := range items.GetCardFrameStocks() {
			filter.cards[stock.GetCardId()] = true
		}
		for _, goods := range items.GetPeripheralGoods() {
			filter.peripherals[goods.GetId()] = true
		}
		for _, decoration := range items.GetProfileDecorations() {
			filter.decorations[decoration.GetId()] = true
		}
	}
	if len(filter.cards)+len(filter.peripherals)+len(filter.decorations) == 0 {
		if result.ItemState == nil {
			result.ItemState = protoResources(profile, filter)
		}
		return
	}
	partial := protoResources(profile, filter)
	if result.ItemState == nil {
		result.ItemState = partial
		return
	}
	state := result.ItemState
	for _, stock := range partial.CardStocks {
		if !hasCardStock(state.CardStocks, stock.GetCardId()) {
			state.CardStocks = append(state.CardStocks, stock)
		}
	}
	for _, stock := range partial.CardSkinStocks {
		if !hasCardSkinStock(state.CardSkinStocks, stock.GetCardId(), stock.GetCardSkinId()) {
			state.CardSkinStocks = append(state.CardSkinStocks, stock)
		}
	}
	for _, stock := range partial.CardFrameStocks {
		if !hasCardFrameStock(state.CardFrameStocks, stock.GetCardId(), stock.GetCardFrameId()) {
			state.CardFrameStocks = append(state.CardFrameStocks, stock)
		}
	}
	for _, goods := range partial.PeripheralGoods {
		if !hasID(state.PeripheralGoods, goods.GetId()) {
			state.PeripheralGoods = append(state.PeripheralGoods, goods)
		}
	}
	for _, decoration := range partial.ProfileDecorations {
		if !hasID(state.ProfileDecorations, decoration.GetId()) {
			state.ProfileDecorations = append(state.ProfileDecorations, decoration)
		}
	}
}

func hasCardStock(values []*cardpb.CardStock, cardID string) bool {
	for _, value := range values {
		if value.GetCardId() == cardID {
			return true
		}
	}
	return false
}

func hasID[T interface{ GetId() string }](values []T, id string) bool {
	for _, value := range values {
		if value.GetId() == id {
			return true
		}
	}
	return false
}

// claimAccount loads what the response to a claim describes: the account and
// the cards the claim touched, never the whole collection.
func claimAccount(ctx context.Context, players *player.Manager, playerID string, changes []store.ShopInventoryChange, drops []player.CardDrop) (player.Profile, error) {
	var cardIDs []string
	for _, change := range changes {
		if change.Kind == "card" {
			cardIDs = append(cardIDs, change.ID)
		}
	}
	for _, drop := range drops {
		cardIDs = append(cardIDs, drop.CardID)
	}
	return players.Account(ctx, playerID, cardIDs...)
}

// acquisitionWithCardDrops is acquisitionFromChanges plus the milestone drops
// granted by recordCardAcquisitions for the same claim.
func acquisitionWithCardDrops(profile player.Profile, changes []store.ShopInventoryChange, master player.CatalogView, drops []player.CardDrop) *itemacquisition.ItemAcquisitionResult {
	result := acquisitionFromChanges(profile, changes, master)
	applyCardDrops(result, drops, profile)
	return result
}

func appendInventoryChange(items *itempb.InventoryItems, change store.ShopInventoryChange, master player.CatalogView, language languagepb.Language) {
	if items == nil || change.Amount <= 0 {
		return
	}
	amount := uint64(change.Amount)
	switch change.Kind {
	case "card":
		expansionID := ""
		for _, definition := range master.Cards {
			if definition.ID == change.ID && len(definition.ExpansionIDs) > 0 {
				expansionID = definition.ExpansionIDs[0]
				break
			}
		}
		items.CardInstances = append(items.CardInstances, &itempb.CardInstance{CardInstance: &cardpb.CardInstance{CardId: change.ID, Lang: language, ExpansionId: expansionID}, Amount: change.Amount})
	case "currency":
		for _, definition := range master.Currencies {
			if definition.ID == change.ID {
				items.Currencies = append(items.Currencies, &itempb.Currency{Type: itempb.Currency_Types_Type(definition.ProtocolType), Amount: amount})
				return
			}
		}
	case "poke_gold":
		items.PokeGolds = append(items.PokeGolds, &itempb.PokeGold{Paid: false, Amount: amount})
	case "profile_decoration":
		variant := 0
		for _, definition := range master.Cosmetics {
			if definition.ID == change.ID {
				variant = definition.Variant
				break
			}
		}
		decorationType := itempb.ProfileDecoration_Types_TYPE_EMBLEM
		if variant == 0 {
			decorationType = itempb.ProfileDecoration_Types_TYPE_ICON
		}
		items.ProfileDecorations = append(items.ProfileDecorations, &itempb.ProfileDecoration{Type: decorationType, Id: change.ID, Amount: amount, ObtainedAt: timestamppb.New(time.Now().UTC())})
	case "rental_deck":
		items.RentalDecks = append(items.RentalDecks, &itempb.RentalDeck{RentalDeckId: change.ID, Amount: change.Amount})
	case "theme_deck_recipe":
		items.ThemeDeckRecipes = append(items.ThemeDeckRecipes, &itempb.ThemeDeckRecipe{Id: change.ID, Amount: change.Amount})
	case "item":
		appendCatalogItem(items, change, master)
	}
}

func appendCatalogItem(items *itempb.InventoryItems, change store.ShopInventoryChange, master player.CatalogView) {
	definition := catalog.Item{ID: change.ID, Kind: catalog.ItemKind(change.SubID)}
	for _, candidate := range master.Items {
		if candidate.ID == change.ID {
			definition = candidate
			break
		}
	}
	amount := uint64(change.Amount)
	switch definition.Kind {
	case catalog.ItemPackCharger:
		items.PackPowerChargers = append(items.PackPowerChargers, &itempb.PackPowerCharger{Type: itempb.PackPowerCharger_Types_TYPE_LARGE, Amount: amount})
	case catalog.ItemSpecialPackTicket:
		items.SpecialPackTickets = append(items.SpecialPackTickets, &itempb.SpecialPackTicket{Id: change.ID, Amount: int64(amount)})
	case catalog.ItemChallengeCharger:
		items.ChallengePowerChargers = append(items.ChallengePowerChargers, &itempb.ChallengePowerCharger{Type: itempb.ChallengePowerCharger_Types_TYPE_LARGE, Amount: amount})
	case catalog.ItemEventCharger:
		items.EventPowerChargers = append(items.EventPowerChargers, &itempb.EventPowerCharger{Id: change.ID, Amount: amount})
	case catalog.ItemTradeCharger:
		items.TradePowerChargers = append(items.TradePowerChargers, &itempb.TradePowerCharger{Id: change.ID, Amount: change.Amount})
	case catalog.ItemRewardTicket:
		items.RewardTickets = append(items.RewardTickets, &itempb.RewardTicket{Type: itempb.RewardTicket_Types_Type(definition.Variant + 1), Id: change.ID, Amount: amount})
	case catalog.ItemRevivalClock:
		items.RevivalClocks = append(items.RevivalClocks, &itempb.RevivalClock{Amount: amount})
	case catalog.ItemTrade:
		items.TradeItems = append(items.TradeItems, &itempb.TradeItem{Id: change.ID, Amount: amount})
	case catalog.ItemPeripheral:
		items.PeripheralGoods = append(items.PeripheralGoods, &itempb.PeripheralGoods{Type: peripheralGoodsType(definition.Variant), Id: change.ID, Amount: amount, ObtainedAt: timestamppb.New(time.Now().UTC())})
	case catalog.ItemHiddenEvent:
		// The current checked-in protocol schema has no dedicated hidden-event
		// item message. Preserve the ID and quantity in the generic peripheral
		// goods collection rather than dropping a successful shop reward.
		items.PeripheralGoods = append(items.PeripheralGoods, &itempb.PeripheralGoods{Type: itempb.PeripheralGoods_Types_TYPE_UNSPECIFIED, Id: change.ID, Amount: amount, ObtainedAt: timestamppb.New(time.Now().UTC())})
	}
}

// peripheralGoodsType converts PeripheralGoods.json Type (0 play mat, 1 deck
// shield, 2 coin, 3 binder, 4 display board) to the protocol enum, whose first
// two values are in the opposite order (1 deck shield, 2 play mat).
func peripheralGoodsType(variant int) itempb.PeripheralGoods_Types_Type {
	switch variant {
	case 0:
		return itempb.PeripheralGoods_Types_TYPE_PLAY_MAT
	case 1:
		return itempb.PeripheralGoods_Types_TYPE_DECK_SHIELD
	case 2:
		return itempb.PeripheralGoods_Types_TYPE_COIN_SKIN
	case 3:
		return itempb.PeripheralGoods_Types_TYPE_COLLECTION_FILE
	case 4:
		return itempb.PeripheralGoods_Types_TYPE_COLLECTION_BOARD
	default:
		return itempb.PeripheralGoods_Types_TYPE_UNSPECIFIED
	}
}

// recordCardAcquisitions advances the card acquisition counters and grants the
// Gold Frame / Flair milestone drops reached by the cards of one transaction.
// The cards themselves are already committed, so a failure here is logged and
// the drops are evaluated again on the next acquisition of the same card.
func recordCardAcquisitions(ctx context.Context, players *player.Manager, playerID string, counts map[string]int64) []player.CardDrop {
	drops, err := players.RecordCardAcquisitions(ctx, playerID, counts)
	if err != nil {
		slog.WarnContext(ctx, "card acquisition milestones were not recorded", "player_id", playerID, "error", err)
	}
	return drops
}

// cardCountsFromChanges keeps the card part of an inventory delta.
func cardCountsFromChanges(changes []store.ShopInventoryChange) map[string]int64 {
	counts := map[string]int64{}
	for _, change := range changes {
		// Cards sent to the present box are counted when they are received.
		if change.Kind == "card" && change.Amount > 0 && change.Route == 0 {
			counts[change.ID] += change.Amount
		}
	}
	return counts
}

// applyCardDrops reports milestone drops like the official server reports
// bright sand drops: in AcquiredItemStats, which drives the drop notification,
// in the acquired and accepted inventories, and as post-transaction totals in
// ItemState. profile must have been loaded after the drops were granted.
func applyCardDrops(result *itemacquisition.ItemAcquisitionResult, drops []player.CardDrop, profile player.Profile) {
	if result == nil || len(drops) == 0 {
		return
	}
	if result.AcquiredItemStats == nil {
		result.AcquiredItemStats = &itemacquisition.AcquiredItemStats{}
	}
	if result.AcquiredItems == nil {
		result.AcquiredItems = &itempb.InventoryItems{}
	}
	if result.AcceptedItems == nil {
		result.AcceptedItems = &itempb.InventoryItems{}
	}
	cardIDs := make([]string, 0, len(drops))
	for _, drop := range drops {
		cardIDs = append(cardIDs, drop.CardID)
		switch drop.Kind {
		case catalog.CosmeticCardFrame:
			stock := func() *cardframe.CardFrameStock {
				return &cardframe.CardFrameStock{CardId: drop.CardID, CardFrameId: drop.CosmeticID, Amount: uint64(drop.Amount)}
			}
			result.AcquiredItemStats.DroppedCardFrames = append(result.AcquiredItemStats.DroppedCardFrames, stock())
			result.AcquiredItems.CardFrameStocks = append(result.AcquiredItems.CardFrameStocks, stock())
			result.AcceptedItems.CardFrameStocks = append(result.AcceptedItems.CardFrameStocks, stock())
		case catalog.CosmeticCardSkin:
			stock := func() *cardskin.CardSkinStock {
				return &cardskin.CardSkinStock{CardId: drop.CardID, CardSkinId: drop.CosmeticID, Amount: uint64(drop.Amount)}
			}
			result.AcquiredItemStats.DroppedCardSkins = append(result.AcquiredItemStats.DroppedCardSkins, stock())
			result.AcquiredItems.CardSkinStocks = append(result.AcquiredItems.CardSkinStocks, stock())
			result.AcceptedItems.CardSkinStocks = append(result.AcceptedItems.CardSkinStocks, stock())
		}
	}
	includeItemState(result, profile, cardIDs)
}

func hasCardFrameStock(values []*cardframe.CardFrameStock, cardID, frameID string) bool {
	for _, value := range values {
		if value.GetCardId() == cardID && value.GetCardFrameId() == frameID {
			return true
		}
	}
	return false
}

func hasCardSkinStock(values []*cardskin.CardSkinStock, cardID, skinID string) bool {
	for _, value := range values {
		if value.GetCardId() == cardID && value.GetCardSkinId() == skinID {
			return true
		}
	}
	return false
}
