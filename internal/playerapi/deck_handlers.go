package playerapi

import (
	"context"

	cardcatalog "github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	deckpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/deck"
	friendpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/friend"
	language "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	pokemon "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pokemon"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type deckServer struct {
	api.UnimplementedDeckServer
	players *player.Manager
}

func (s deckServer) GetListV1(ctx context.Context, _ *api.DeckGetListV1_Types_Request) (*api.DeckGetListV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	decks, err := s.players.Decks(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load local decks")
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load local profile")
	}
	response := &api.DeckGetListV1_Types_Response{}
	for _, deck := range decks {
		response.Decks = append(response.Decks, protoDeck(deck, s.players.Catalog(), languageForProfile(profile)))
	}
	return response, nil
}

func (s deckServer) GetRentalDecksV1(ctx context.Context, _ *api.DeckGetRentalDecksV1_Types_Request) (*api.DeckGetRentalDecksV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	states, err := s.players.RentalDecks(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load rental decks")
	}
	response := &api.DeckGetRentalDecksV1_Types_Response{}
	for _, state := range states {
		response.RentalDecks = append(response.RentalDecks, &deckpb.RentalDeckStatus{RentalDeckId: state.ID, UsedCount: uint64(state.UsedCount), ObtainedAt: timestamppb.New(state.ObtainedAt)})
	}
	return response, nil
}

func (s deckServer) SaveV1(ctx context.Context, request *api.DeckSaveV1_Types_Request) (*api.DeckSaveV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	input := request.GetDeck()
	if input == nil {
		return nil, status.Error(codes.InvalidArgument, "deck is required")
	}
	presentation, err := proto.Marshal(input)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "cannot encode deck presentation")
	}
	deck := store.Deck{ID: input.GetDeckId(), Name: input.GetDeckName(), Cards: make(map[string]int64), CaseType: int32(input.GetDeckCaseType()), ShieldID: input.GetDeckShieldId(), CoinSkinID: input.GetCoinSkinId(), PlayMatID: input.GetPlayMatId(), DisplayOrder: input.GetDisplayOrder(), Presentation: presentation, MainCards: make(map[string]int32), PublicSetting: int32(input.GetPublicSetting())}
	for _, energy := range input.GetEnergyTypes() {
		deck.EnergyTypes = append(deck.EnergyTypes, int32(energy))
	}
	for _, slot := range input.GetSlots() {
		if slot.GetCardInstance().GetCardId() != "" {
			deck.Cards[slot.GetCardInstance().GetCardId()]++
			if slot.GetMainCardType() != 0 {
				deck.MainCards[slot.GetCardInstance().GetCardId()] = int32(slot.GetMainCardType())
			}
		}
	}
	stored, err := s.players.SaveDeck(ctx, current.ID, deck)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := s.players.AddAction(ctx, current.ID, player.ActionDeckCreated, "", 1, true); err != nil {
		return nil, status.Error(codes.Internal, "cannot record deck action")
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load local profile")
	}
	return &api.DeckSaveV1_Types_Response{Deck: protoDeck(stored, s.players.Catalog(), languageForProfile(profile))}, nil
}

func (s deckServer) DeleteV1(ctx context.Context, request *api.DeckDeleteV1_Types_Request) (*api.DeckDeleteV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.players.DeleteDeck(ctx, current.ID, int64(request.GetDeckId())); err != nil {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	return &api.DeckDeleteV1_Types_Response{}, nil
}

func (s deckServer) ChangeOrderV1(ctx context.Context, request *api.DeckChangeOrderV1_Types_Request) (*api.DeckChangeOrderV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	orders := make(map[int64]int64, len(request.GetOrders()))
	for _, order := range request.GetOrders() {
		orders[int64(order.GetDeckId())] = order.GetOrder()
	}
	if err := s.players.ChangeDeckOrder(ctx, current.ID, orders); err != nil {
		return nil, status.Error(codes.Internal, "cannot reorder local decks")
	}
	return &api.DeckChangeOrderV1_Types_Response{}, nil
}

// GetSomeoneDecksV1 exposes the first deck of every local friend. Friends and
// decks are index-aligned because SomeoneDeck carries no owner identifier.
func (s deckServer) GetSomeoneDecksV1(ctx context.Context, _ *api.DeckGetSomeoneDecksV1_Types_Request) (*api.DeckGetSomeoneDecksV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	social, err := s.players.SocialSnapshot(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load local friends")
	}
	catalog := s.players.Catalog()
	response := &api.DeckGetSomeoneDecksV1_Types_Response{}
	for _, link := range social.Friends {
		decks, err := s.players.Decks(ctx, link.PlayerID)
		if err != nil {
			return nil, status.Error(codes.Internal, "cannot load friend decks")
		}
		if len(decks) == 0 {
			continue
		}
		profile, err := s.players.Profile(ctx, link.PlayerID)
		if err != nil {
			continue
		}
		response.Friends = append(response.Friends, &friendpb.Friend{PlayerId: link.PlayerID, BecameFriendsAt: timestamppb.New(link.Since), Profile: profileSpine(profile)})
		response.SomeoneDecks = append(response.SomeoneDecks, someoneDeck(decks[0], catalog))
	}
	return response, nil
}

// CountSomeoneDeckV1 acknowledges a copied deck; popularity is not ranked locally.
func (deckServer) CountSomeoneDeckV1(ctx context.Context, request *api.DeckCountSomeoneDeckV1_Types_Request) (*api.DeckCountSomeoneDeckV1_Types_Response, error) {
	if _, err := currentPlayer(ctx); err != nil {
		return nil, err
	}
	if request.GetSomeoneDeck() == nil {
		return nil, status.Error(codes.InvalidArgument, "someone_deck is required")
	}
	return &api.DeckCountSomeoneDeckV1_Types_Response{}, nil
}

func someoneDeck(value store.Deck, catalog player.CatalogView) *deckpb.SomeoneDeck {
	result := &deckpb.SomeoneDeck{}
	for _, energy := range value.EnergyTypes {
		result.EnergyTypes = append(result.EnergyTypes, pokemon.EnergyType(energy))
	}
	for _, card := range catalog.Cards {
		for count := int64(0); count < value.Cards[card.ID]; count++ {
			if card.Kind == cardcatalog.TrainerCard {
				result.TrainerIds = append(result.TrainerIds, card.ID)
			} else {
				result.PokemonIds = append(result.PokemonIds, card.ID)
			}
		}
	}
	return result
}

func protoDeck(value store.Deck, catalog player.CatalogView, language language.Language) *deckpb.Deck {
	result := &deckpb.Deck{DeckId: value.ID, DeckName: value.Name, DeckCaseType: deckpb.DeckCaseType(value.CaseType), DeckShieldId: value.ShieldID, CoinSkinId: value.CoinSkinID, PlayMatId: value.PlayMatID, DisplayOrder: value.DisplayOrder, PublicSetting: deckpb.PublicSetting(value.PublicSetting)}
	for _, energy := range value.EnergyTypes {
		result.EnergyTypes = append(result.EnergyTypes, pokemon.EnergyType(energy))
	}
	// Card counts remain authoritative. Keep the client's slot order, cover-card
	// roles, language, expansion and cosmetics when the saved slots still match.
	var saved deckpb.Deck
	if len(value.Presentation) > 0 && proto.Unmarshal(value.Presentation, &saved) == nil && deckSlotsMatch(saved.GetSlots(), value.Cards) {
		result.Slots = saved.Slots
		result.PublicSetting = saved.PublicSetting
		return result
	}
	expansions := make(map[string]string, len(catalog.Cards))
	pokemonCards := make(map[string]bool, len(catalog.Cards))
	for _, card := range catalog.Cards {
		pokemonCards[card.ID] = card.Kind == cardcatalog.PokemonCard
		if len(card.ExpansionIDs) > 0 {
			expansions[card.ID] = card.ExpansionIDs[0]
		}
	}
	var slot uint64 = 1
	for _, card := range catalog.Cards {
		for count := int64(0); count < value.Cards[card.ID]; count++ {
			result.Slots = append(result.Slots, &deckpb.DeckSlot{SlotNumber: slot, CardInstance: &cardpb.CardInstance{CardId: card.ID, Lang: language, ExpansionId: expansions[card.ID]}})
			slot++
		}
	}
	if len(value.MainCards) > 0 {
		used := make(map[string]bool)
		for _, slot := range result.Slots {
			id := slot.GetCardInstance().GetCardId()
			if !used[id] {
				slot.MainCardType = deckpb.DeckMainCardType(value.MainCards[id])
				used[id] = true
			}
		}
		return result
	}
	// Older saves did not retain cover choices. Prefer Pokemon for their covers.
	var covers []*deckpb.DeckSlot
	for _, slot := range result.Slots {
		if pokemonCards[slot.GetCardInstance().GetCardId()] {
			covers = append(covers, slot)
		}
	}
	if len(covers) == 0 {
		covers = result.Slots
	}
	for i, slot := range covers {
		if i >= 3 {
			break
		}
		slot.MainCardType = deckpb.DeckMainCardType(i + 1)
	}
	return result
}

// deckSlotsMatch prevents stale or damaged presentation data from changing cards.
func deckSlotsMatch(slots []*deckpb.DeckSlot, cards map[string]int64) bool {
	counts := make(map[string]int64, len(cards))
	numbers := make(map[uint64]bool, len(slots))
	for _, slot := range slots {
		id := slot.GetCardInstance().GetCardId()
		number := slot.GetSlotNumber()
		if id == "" || cards[id] <= 0 || number == 0 || number > 20 || numbers[number] {
			return false
		}
		numbers[number] = true
		counts[id]++
	}
	for id, quantity := range cards {
		if quantity != counts[id] {
			return false
		}
	}
	return true
}
