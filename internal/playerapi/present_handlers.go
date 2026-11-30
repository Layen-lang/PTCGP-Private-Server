package playerapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardframe "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_frame"
	cardskin "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card_skin"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	languagepb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	orderpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/order"
	packpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pack"
	presentpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/present"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type startupPresentBoxServer struct {
	api.UnimplementedPresentBoxServer
	players *player.Manager
	packs   *packlab.Engine
	master  *catalog.Catalog
}

func (s startupPresentBoxServer) GetNewArrivalV1(ctx context.Context, _ *api.PresentBoxGetNewArrivalV1_Types_Request) (*api.PresentBoxGetNewArrivalV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	hasNew, err := s.players.HasNewPresents(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load present arrival state")
	}
	return &api.PresentBoxGetNewArrivalV1_Types_Response{HasNewArrival: hasNew}, nil
}

func (s startupPresentBoxServer) ListV1(ctx context.Context, request *api.PresentBoxListV1_Types_Request) (*api.PresentBoxListV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	offset, err := decodePageToken(request.GetPageToken())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid page token")
	}
	values, err := s.players.PendingPresents(ctx, current.ID, offset, store.PresentPageSize+1)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot list presents")
	}
	response := &api.PresentBoxListV1_Types_Response{}
	if len(values) > store.PresentPageSize {
		values = values[:store.PresentPageSize]
		response.NextPageToken = encodePageToken(offset + store.PresentPageSize)
	}
	view := s.newPresentView(ctx, current.ID)
	for _, value := range values {
		item, decodeErr := view.item(ctx, value)
		if decodeErr != nil {
			return nil, status.Error(codes.Internal, "cannot decode present")
		}
		response.Presents = append(response.Presents, item)
	}
	if err := s.players.MarkPresentsViewed(ctx, current.ID); err != nil {
		return nil, status.Error(codes.Internal, "cannot update present arrival state")
	}
	return response, nil
}

func (s startupPresentBoxServer) ListHistoriesV1(ctx context.Context, request *api.PresentBoxListHistoriesV1_Types_Request) (*api.PresentBoxListHistoriesV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	offset, err := decodePageToken(request.GetPageToken())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid page token")
	}
	values, err := s.players.PresentHistories(ctx, current.ID, offset, store.PresentPageSize+1)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot list present histories")
	}
	response := &api.PresentBoxListHistoriesV1_Types_Response{}
	if len(values) > store.PresentPageSize {
		values = values[:store.PresentPageSize]
		response.NextPageToken = encodePageToken(offset + store.PresentPageSize)
	}
	view := s.newPresentView(ctx, current.ID)
	for _, value := range values {
		item, decodeErr := view.item(ctx, value)
		if decodeErr != nil {
			return nil, status.Error(codes.Internal, "cannot decode present history")
		}
		response.Histories = append(response.Histories, &api.PresentBoxListHistoriesV1_Types_Response_Types_History{Present: item, ReceivedAt: timestamppb.New(value.ReceivedAt)})
	}
	return response, nil
}

// ReceiveV1 receives presents one by one, within the present box limits.
// A pack present is opened on receipt: its result carries the unpack orders
// and the cards land in the inventory like any pack opening.
func (s startupPresentBoxServer) ReceiveV1(ctx context.Context, request *api.PresentBoxReceiveV1_Types_Request) (*api.PresentBoxReceiveV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	limits := s.players.PresentBoxSettings()
	ids := append([]string(nil), request.GetPresentIds()...)
	if request.GetPresentId() != "" {
		ids = append([]string{request.GetPresentId()}, ids...)
	}
	ids = uniquePresentIDs(ids)
	maxReceive := limits.MaxReceiveLimit
	if maxReceive <= 0 || maxReceive > store.PresentPageSize {
		maxReceive = store.PresentPageSize
	}
	if len(ids) == 0 || len(ids) > maxReceive {
		return nil, status.Errorf(codes.InvalidArgument, "between 1 and %d presents are required", maxReceive)
	}
	view := s.newPresentView(ctx, current.ID)
	aggregate := emptyItemAcquisitionResult()
	response := &api.PresentBoxReceiveV1_Types_Response{}
	receivedCards := map[string]int64{}
	openedPacks := 0
	for _, id := range ids {
		result := &api.PresentBoxReceiveV1_Types_Response_Types_Result{PresentId: id}
		inventory, packResult, failure := s.receiveOne(ctx, current.ID, id, view, limits, &openedPacks)
		if failure != nil {
			result.Failure = failure
			response.Results = append(response.Results, result)
			continue
		}
		for _, card := range inventory.GetCardInstances() {
			if card.GetAmount() > 0 {
				receivedCards[card.GetCardInstance().GetCardId()] += card.GetAmount()
			}
		}
		result.IsSuccesse = true
		result.IsPack = packResult != nil
		result.PackResult = packResult
		result.ItemAcquisitionResult = emptyItemAcquisitionResult()
		result.ItemAcquisitionResult.AcquiredItems = proto.Clone(inventory).(*itempb.InventoryItems)
		result.ItemAcquisitionResult.AcceptedItems = proto.Clone(inventory).(*itempb.InventoryItems)
		proto.Merge(aggregate.AcquiredItems, inventory)
		proto.Merge(aggregate.AcceptedItems, inventory)
		response.Results = append(response.Results, result)
	}
	if len(response.Results) == 1 {
		response.Result = response.Results[0]
		response.IsPack = response.Result.GetIsPack()
		response.PackResult = response.Result.GetPackResult()
	}
	drops := recordCardAcquisitions(ctx, s.players, current.ID, receivedCards)
	if updated, loadErr := s.players.Profile(ctx, current.ID); loadErr == nil {
		aggregate.ItemState = emptyItemAcquisitionResult(updated).ItemState
		includeItemState(aggregate, updated, nil, aggregate.AcquiredItems)
		applyCardDrops(aggregate, drops, updated)
	}
	response.ItemAcquisitionResult = aggregate
	return response, nil
}

// receiveOne receives one present and returns what it gave, or why it failed.
func (s startupPresentBoxServer) receiveOne(ctx context.Context, playerID, presentID string, view *presentView, limits catalog.PresentBoxSettings, openedPacks *int) (*itempb.InventoryItems, *api.PresentBoxReceiveV1_Types_Response_Types_PackResult, *api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure) {
	failure := func(err error) *api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure {
		return &api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure{Reason: presentFailureReason(err)}
	}
	value, err := s.players.PendingPresent(ctx, playerID, presentID)
	if err != nil {
		return nil, nil, failure(err)
	}
	if !value.ExpiresAt.IsZero() && !time.Now().Before(value.ExpiresAt) {
		return nil, nil, failure(store.ErrExpired)
	}
	if value.Award.Kind != "pack" {
		if _, err := view.item(ctx, value); err != nil {
			return nil, nil, failure(err)
		}
		// Receiving can lower the award (the daily thanks ticket limit).
		received, err := s.players.ReceivePresent(ctx, playerID, presentID)
		if err != nil {
			return nil, nil, failure(err)
		}
		item, err := view.item(ctx, received)
		if err != nil {
			return nil, nil, failure(err)
		}
		return inventoryFromPresent(item), nil, nil
	}
	count := int(max(value.Award.Amount, 1))
	if limits.MaxReceivePackLimit > 0 && *openedPacks+count > limits.MaxReceivePackLimit {
		// Too many packs for one request: the present stays in the box.
		return nil, nil, &api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure{Reason: api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure_Types_FAILURE_REASON_OVERFLOW}
	}
	inventory, packResult, err := s.openPresentPack(ctx, playerID, value, count, view.language)
	if err != nil {
		slog.WarnContext(ctx, "present pack was not opened", "present_id", presentID, "error", err)
		return nil, nil, failure(err)
	}
	if _, err := s.players.ReceivePresent(ctx, playerID, presentID); err != nil {
		return nil, nil, failure(err)
	}
	*openedPacks += count
	return inventory, packResult, nil
}

// presentPackCeilPoints is the Pack Point reward of one pack, as for a pack
// bought in the pack shop (PackShopProduct.json OnePackCeilPoint).
const presentPackCeilPoints = 5

// openPresentPack draws and commits the packs of a present. The opening is
// keyed by the present, so a retry after a failed receipt reuses it.
func (s startupPresentBoxServer) openPresentPack(ctx context.Context, playerID string, value store.Present, count int, language languagepb.Language) (*itempb.InventoryItems, *api.PresentBoxReceiveV1_Types_Response_Types_PackResult, error) {
	pack, err := s.master.Pack(value.Award.ID)
	if err != nil {
		return nil, nil, err
	}
	var drawn store.PackOpening
	for attempts := 0; len(drawn.Packs) < count && attempts < count+2; attempts++ {
		batch := 1
		if count-len(drawn.Packs) >= 10 {
			batch = 10
		}
		preview, err := s.packs.Preview(ctx, packlab.PreviewInput{PlayerID: playerID, PackID: pack.ID, RequestedCount: batch})
		if err != nil {
			return nil, nil, err
		}
		if drawn.Mode == "" {
			drawn = preview
			drawn.Packs = nil
		}
		drawn.Packs = append(drawn.Packs, preview.Packs...)
	}
	if len(drawn.Packs) < count {
		return nil, nil, errors.New("pack draw returned too few packs")
	}
	drawn.Packs = drawn.Packs[:count]
	drawn.PlayerID, drawn.PackID, drawn.TransactionID = playerID, pack.ID, "present:"+value.ID
	drawn.RequestedCount, drawn.ReturnedCount = count, count
	drawn.Free, drawn.PowerCost, drawn.ShineDustReward, drawn.ExperienceReward = true, 0, 0, 0
	drawn.CeilPointReward = 0
	ceilGroup := ""
	if pack.CeilGroupID != "" && pack.CeilGroupID != "TUTORIAL" {
		ceilGroup = pack.CeilGroupID
		drawn.CeilPointReward = int64(count) * presentPackCeilPoints
	}
	committed, replayed, err := s.players.CommitPackOpening(ctx, store.CommitPackOpening{Opening: drawn, CeilGroup: ceilGroup})
	if err != nil {
		return nil, nil, err
	}
	if !replayed {
		_ = s.players.AddAction(ctx, playerID, player.ActionPackOpened, pack.ID, int64(len(committed.Packs)), true)
		_ = s.players.AddAction(ctx, playerID, player.ActionPackOpenTotal, "", int64(len(committed.Packs)), true)
		_ = s.players.AddAction(ctx, playerID, player.ActionPackByExpansion, pack.ExpansionID, int64(len(committed.Packs)), true)
	}
	inventory := &itempb.InventoryItems{}
	result := &api.PresentBoxReceiveV1_Types_Response_Types_PackResult{}
	for index, opened := range committed.Packs {
		produces := &orderpb.OrderResources{PackTableId: opened.TableID}
		for _, cardID := range opened.Cards {
			instance := &itempb.CardInstance{CardInstance: tutorialCardInstance(s.players, cardID, language), Amount: 1}
			produces.CardInstances = append(produces.CardInstances, instance)
			inventory.CardInstances = append(inventory.CardInstances, proto.Clone(instance).(*itempb.CardInstance))
		}
		result.UnpackOrders = append(result.UnpackOrders, &packpb.PackUnpackOrder{
			TransactionId: committed.TransactionID, OrderId: fmt.Sprintf("%s-%03d", committed.ID, index+1), OrderedAt: timestamppb.New(committed.CreatedAt),
			Consumes: &orderpb.OrderResources{Packs: []*itempb.Pack{{Id: pack.ID, Amount: 1}}}, Produces: produces, Lang: language, PackTableId: opened.TableID,
		})
	}
	if committed.CeilPointReward > 0 && ceilGroup != "" {
		inventory.PackCeilPoints = append(inventory.PackCeilPoints, &itempb.PackCeilPoint{Amount: committed.CeilPointReward, PackCeilPointSharedGroupId: ceilGroup})
	}
	return inventory, result, nil
}

// presentView builds PresentItem messages for one player: card language,
// catalog lookups, route messages and sender profiles are resolved once.
type presentView struct {
	players  *player.Manager
	master   player.CatalogView
	language languagepb.Language
	senders  map[string]*presentpb.PresentItem_Types_Sender
}

func (s startupPresentBoxServer) newPresentView(ctx context.Context, playerID string) *presentView {
	view := &presentView{players: s.players, master: s.players.Catalog(), language: languagepb.Language_LANGUAGE_FR, senders: map[string]*presentpb.PresentItem_Types_Sender{}}
	if summary, err := s.players.ProfileSummary(ctx, playerID); err == nil {
		if value, ok := languageForLocale(summary.Settings.Language); ok {
			view.language = value
		}
	}
	return view
}

func (v *presentView) item(ctx context.Context, value store.Present) (*presentpb.PresentItem, error) {
	result := &presentpb.PresentItem{}
	if len(value.Payload) > 0 {
		if err := proto.Unmarshal(value.Payload, result); err != nil {
			return nil, err
		}
	} else {
		result = presentItemFromAward(value.Award, value.Route, v.master, v.language)
	}
	result.PresentId = value.ID
	result.CreatedAt = timestamppb.New(value.CreatedAt)
	if value.ExpiresAt.IsZero() {
		result.IsForever = true
		result.ExpiredAt = nil
	} else {
		result.IsForever = false
		result.ExpiredAt = timestamppb.New(value.ExpiresAt)
	}
	if value.SenderID != "" && result.Sender == nil {
		result.Sender = v.sender(ctx, value.SenderID)
	}
	return result, nil
}

func (v *presentView) sender(ctx context.Context, playerID string) *presentpb.PresentItem_Types_Sender {
	if cached, ok := v.senders[playerID]; ok {
		return cached
	}
	sender := &presentpb.PresentItem_Types_Sender{PlayerId: playerID}
	if summary, err := v.players.ProfileSummary(ctx, playerID); err == nil {
		sender.Nickname, sender.IconId = summary.Player.DisplayName, summary.Settings.IconID
	}
	v.senders[playerID] = sender
	return sender
}

// presentItemFromAward describes a stored award as the game's PresentItem.
// An award without amount is a message-only present (thanks, likes).
func presentItemFromAward(award store.PresentAward, route int32, master player.CatalogView, language languagepb.Language) *presentpb.PresentItem {
	result := &presentpb.PresentItem{PresentRoute: presentpb.PresentItem_Types_PresentRoute(route), MessageMsid: master.PresentMessages[route], IsForever: true}
	if award.Kind == "" || award.Amount <= 0 {
		result.IsEmpty = true
		return result
	}
	amount := uint64(award.Amount)
	switch award.Kind {
	case "pack":
		result.Item = &presentpb.PresentItem_Pack{Pack: &itempb.Pack{Id: award.ID, Amount: amount}}
		return result
	case "card_skin":
		result.Item = &presentpb.PresentItem_CardSkin{CardSkin: &cardskin.CardSkinStock{CardId: award.ID, CardSkinId: award.SubID, Amount: amount}}
		return result
	case "card_frame":
		result.Item = &presentpb.PresentItem_CardFrame{CardFrame: &cardframe.CardFrameStock{CardId: award.ID, CardFrameId: award.SubID, Amount: amount}}
		return result
	case "card":
		// A shared card keeps its sender's language (SubID).
		if parsed, err := strconv.ParseInt(award.SubID, 10, 32); err == nil && parsed >= 1 && parsed <= 12 {
			language = languagepb.Language(parsed)
		}
	}
	inventory := &itempb.InventoryItems{}
	appendInventoryChange(inventory, store.ShopInventoryChange{Kind: award.Kind, ID: award.ID, SubID: award.SubID, Amount: award.Amount}, master, language)
	switch {
	case len(inventory.CardInstances) > 0:
		result.Item = &presentpb.PresentItem_Card{Card: inventory.CardInstances[0]}
	case len(inventory.Currencies) > 0:
		result.Item = &presentpb.PresentItem_Currency{Currency: inventory.Currencies[0]}
	case len(inventory.PokeGolds) > 0:
		result.Item = &presentpb.PresentItem_PokeGold{PokeGold: inventory.PokeGolds[0]}
	case len(inventory.ProfileDecorations) > 0:
		result.Item = &presentpb.PresentItem_ProfileDecoration{ProfileDecoration: inventory.ProfileDecorations[0]}
	case len(inventory.RentalDecks) > 0:
		result.Item = &presentpb.PresentItem_RentalDeck{RentalDeck: inventory.RentalDecks[0]}
	case len(inventory.ThemeDeckRecipes) > 0:
		result.Item = &presentpb.PresentItem_ThemeDeckRecipe{ThemeDeckRecipe: inventory.ThemeDeckRecipes[0]}
	case len(inventory.PackPowerChargers) > 0:
		result.Item = &presentpb.PresentItem_PackPowerCharger{PackPowerCharger: inventory.PackPowerChargers[0]}
	case len(inventory.ChallengePowerChargers) > 0:
		result.Item = &presentpb.PresentItem_ChallengePowerCharger{ChallengePowerCharger: inventory.ChallengePowerChargers[0]}
	case len(inventory.EventPowerChargers) > 0:
		result.Item = &presentpb.PresentItem_EventPowerCharger{EventPowerCharger: inventory.EventPowerChargers[0]}
	case len(inventory.TradePowerChargers) > 0:
		result.Item = &presentpb.PresentItem_TradePowerCharger{TradePowerCharger: inventory.TradePowerChargers[0]}
	case len(inventory.RewardTickets) > 0:
		result.Item = &presentpb.PresentItem_RewardTicket{RewardTicket: inventory.RewardTickets[0]}
	case len(inventory.RevivalClocks) > 0:
		result.Item = &presentpb.PresentItem_RevivalClock{RevivalClock: inventory.RevivalClocks[0]}
	case len(inventory.TradeItems) > 0:
		result.Item = &presentpb.PresentItem_TradeItem{TradeItem: inventory.TradeItems[0]}
	case len(inventory.SpecialPackTickets) > 0:
		result.Item = &presentpb.PresentItem_SpecialPackTicket{SpecialPackTicket: inventory.SpecialPackTickets[0]}
	case len(inventory.PeripheralGoods) > 0:
		result.Item = &presentpb.PresentItem_PeripheralGoods{PeripheralGoods: inventory.PeripheralGoods[0]}
	default:
		result.IsEmpty = true
	}
	return result
}

func inventoryFromPresent(value *presentpb.PresentItem) *itempb.InventoryItems {
	result := &itempb.InventoryItems{}
	switch item := value.GetItem().(type) {
	case *presentpb.PresentItem_Card:
		result.CardInstances = append(result.CardInstances, item.Card)
	case *presentpb.PresentItem_EventPowerCharger:
		result.EventPowerChargers = append(result.EventPowerChargers, item.EventPowerCharger)
	case *presentpb.PresentItem_PackPowerCharger:
		result.PackPowerChargers = append(result.PackPowerChargers, item.PackPowerCharger)
	case *presentpb.PresentItem_SpecialPackTicket:
		result.SpecialPackTickets = append(result.SpecialPackTickets, item.SpecialPackTicket)
	case *presentpb.PresentItem_ChallengePowerCharger:
		result.ChallengePowerChargers = append(result.ChallengePowerChargers, item.ChallengePowerCharger)
	case *presentpb.PresentItem_PeripheralGoods:
		result.PeripheralGoods = append(result.PeripheralGoods, item.PeripheralGoods)
	case *presentpb.PresentItem_ProfileDecoration:
		result.ProfileDecorations = append(result.ProfileDecorations, item.ProfileDecoration)
	case *presentpb.PresentItem_Currency:
		result.Currencies = append(result.Currencies, item.Currency)
	case *presentpb.PresentItem_PokeGold:
		result.PokeGolds = append(result.PokeGolds, item.PokeGold)
	case *presentpb.PresentItem_RewardTicket:
		result.RewardTickets = append(result.RewardTickets, item.RewardTicket)
	case *presentpb.PresentItem_RevivalClock:
		result.RevivalClocks = append(result.RevivalClocks, item.RevivalClock)
	case *presentpb.PresentItem_RentalDeck:
		result.RentalDecks = append(result.RentalDecks, item.RentalDeck)
	case *presentpb.PresentItem_ThemeDeckRecipe:
		result.ThemeDeckRecipes = append(result.ThemeDeckRecipes, item.ThemeDeckRecipe)
	case *presentpb.PresentItem_TradePowerCharger:
		result.TradePowerChargers = append(result.TradePowerChargers, item.TradePowerCharger)
	case *presentpb.PresentItem_TradeItem:
		result.TradeItems = append(result.TradeItems, item.TradeItem)
	case *presentpb.PresentItem_TradeTicket:
		result.TradeTickets = append(result.TradeTickets, item.TradeTicket)
	case *presentpb.PresentItem_CardSkin:
		result.CardSkinStocks = append(result.CardSkinStocks, item.CardSkin)
	case *presentpb.PresentItem_CardFrame:
		result.CardFrameStocks = append(result.CardFrameStocks, item.CardFrame)
	}
	return result
}

func presentFailureReason(err error) api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure_Types_FailureReason {
	if errors.Is(err, store.ErrInsufficientInventory) {
		return api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure_Types_FAILURE_REASON_OVERFLOW
	}
	if errors.Is(err, store.ErrExpired) {
		return api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure_Types_FAILURE_REASON_EXPIRED
	}
	return api.PresentBoxReceiveV1_Types_Response_Types_Result_Types_Failure_Types_FAILURE_REASON_SKIP
}

func encodePageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(token string) (int, error) {
	if strings.TrimSpace(token) == "" {
		return 0, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, err
	}
	offset, err := strconv.Atoi(string(decoded))
	if err != nil || offset < 0 {
		return 0, errors.New("invalid offset")
	}
	return offset, nil
}

func uniquePresentIDs(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
