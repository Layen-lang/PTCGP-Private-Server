package player

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

// PresentItem routes of the rewards the server sends to the present box.
const (
	PresentRouteShopBonus             int32 = 60
	PresentRouteShopPurchase          int32 = 61
	PresentRouteOverflowMission       int32 = 70
	PresentRouteOverflowSoloBattle    int32 = 71
	PresentRouteOverflowPvp           int32 = 72
	PresentRouteTutorial              int32 = 80
	presentRouteFallbackForPackReward       = PresentRouteOverflowMission
)

// rewardChange converts one master-data reward (the ItemType, ItemID and
// Amount columns shared by missions, the item shop, level-up, tutorial and
// battle reward tables) into an inventory change.
//
// Packs cannot be held in the inventory: they are delivered to the present
// box with packRoute and opened when the player receives them.
func (m *Manager) rewardChange(itemType int, itemID string, amount int64, packRoute int32) (store.ShopInventoryChange, error) {
	change := store.ShopInventoryChange{ID: itemID, Amount: amount}
	if amount <= 0 {
		return store.ShopInventoryChange{}, validation("reward %q has no amount", itemID)
	}
	switch itemType {
	case 0, 1: // Pokémon card, Trainer card
		if _, err := m.catalog.Card(itemID); err != nil {
			return store.ShopInventoryChange{}, validation("%v", err)
		}
		change.Kind = "card"
	case 3, 4, 5, 9, 12, 14, 16, 17, 22:
		// Event, pack and challenge hourglasses, goods (play mats, deck
		// shields, coins, binders, boards), tickets, rewind watches, trade
		// hourglasses and items, hidden event items.
		item, err := m.catalog.Item(itemID)
		if err != nil {
			return store.ShopInventoryChange{}, validation("%v", err)
		}
		change.Kind, change.SubID = "item", string(item.Kind)
	case 6: // profile icon or emblem
		cosmetic, err := m.catalog.Cosmetic(itemID)
		if err != nil || cosmetic.Kind != catalog.CosmeticProfileDecoration {
			return store.ShopInventoryChange{}, validation("unknown profile decoration %q", itemID)
		}
		change.Kind = "profile_decoration"
	case 7: // currencies; free Poké Gold has its own balance
		if itemID == "POKEGOLD_FREE" {
			change.Kind = "poke_gold"
			break
		}
		if _, err := m.catalog.Currency(itemID); err != nil {
			return store.ShopInventoryChange{}, validation("%v", err)
		}
		change.Kind = "currency"
	case 8: // pack
		if _, err := m.catalog.Pack(itemID); err != nil {
			return store.ShopInventoryChange{}, validation("%v", err)
		}
		if packRoute == 0 {
			packRoute = presentRouteFallbackForPackReward
		}
		change.Kind = "pack"
		return asPresent(change, packRoute), nil
	case 10: // rental deck
		if _, err := m.catalog.RentalDeck(itemID); err != nil {
			return store.ShopInventoryChange{}, validation("%v", err)
		}
		change.Kind = "rental_deck"
	case 11: // experience
		change.Kind, change.ID = "exp", ""
	case 13, 15: // theme deck recipe
		change.Kind = "theme_deck_recipe"
	default:
		return store.ShopInventoryChange{}, validation("unsupported reward type %d for %q", itemType, itemID)
	}
	return change, nil
}

// ItemChange converts one master-data item into the inventory change that
// grants it. Packs are refused: they are presents, not held items.
func (m *Manager) ItemChange(itemType int, itemID string, amount int64) (store.ShopInventoryChange, error) {
	change, err := m.rewardChange(itemType, itemID, amount, 0)
	if err == nil && change.Route != 0 {
		return store.ShopInventoryChange{}, validation("item %q cannot be held", itemID)
	}
	return change, err
}

// asPresent sends a change to the present box instead of the inventory.
func asPresent(change store.ShopInventoryChange, route int32) store.ShopInventoryChange {
	change.Route = route
	if change.PresentID == "" {
		change.PresentID = newPresentID()
	}
	return change
}

func newPresentID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("present identifier: %v", err))
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	value := hex.EncodeToString(raw[:])
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:]
}

func (m *Manager) presentMessages() map[int32]string {
	result := map[int32]string{}
	for _, route := range []int32{10, 20, 30, 40, 50, 60, 61, 70, 71, 72, 80, 90, 100, 120, 121, 122, 130, 140} {
		if msid := m.catalog.PresentMessageMSID(route); msid != "" {
			result[route] = msid
		}
	}
	return result
}
