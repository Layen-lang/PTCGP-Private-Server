package playerapi

import (
	"context"
	"errors"
	"hash/fnv"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	feedpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/feed"
	friendpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/friend"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	itemacquisitionpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item_acquisition"
	languagepb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/wonderpick"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (s startupFeedServer) GetTimelineV1(ctx context.Context, _ *api.FeedGetTimelineV1_Types_Request) (*api.FeedGetTimelineV1_Types_Response, error) {
	timeline, power, err := s.feedTimeline(ctx)
	if err != nil {
		return nil, err
	}
	return &api.FeedGetTimelineV1_Types_Response{Timeline: timeline, ChallengePower: power}, nil
}

func (s startupFeedServer) RenewTimelineV1(ctx context.Context, _ *api.FeedRenewTimelineV1_Types_Request) (*api.FeedRenewTimelineV1_Types_Response, error) {
	timeline, power, err := s.feedTimeline(ctx)
	if err != nil {
		return nil, err
	}
	return &api.FeedRenewTimelineV1_Types_Response{Timeline: timeline, ChallengePower: power}, nil
}

func (s startupFeedServer) ChallengeV1(ctx context.Context, request *api.FeedChallengeV1_Types_Request) (*api.FeedChallengeV1_Types_Response, error) {
	result, profile, err := s.challengeFeed(ctx, request.GetFeedId(), request.GetTransactionId(), request.GetRevivalItems())
	if err != nil {
		return nil, err
	}
	won := s.wonElement(result, languageForProfile(profile))
	response := &api.FeedChallengeV1_Types_Response{PickedCards: won.cards, PickedSubstitutionItem: won.items, ChallengePower: protoChallengePower(result.Power), ItemAcquisitionResult: s.feedAcquisition(profile, result)}
	if result.Won.CardID != "" {
		response.UpdatedCardStocks = matchingCardStocks(profile, result.Won.CardID)
	}
	return response, nil
}

func (s startupFeedServer) ChallengeV2(ctx context.Context, request *api.FeedChallengeV2_Types_Request) (*api.FeedChallengeV2_Types_Response, error) {
	result, profile, err := s.challengeFeed(ctx, request.GetFeedId(), "v2:"+request.GetFeedId(), nil)
	if err != nil {
		return nil, err
	}
	timeline, _, err := s.feedTimeline(ctx)
	if err != nil {
		return nil, err
	}
	won := s.wonElement(result, languageForProfile(profile))
	return &api.FeedChallengeV2_Types_Response{PickedCards: won.cards, PickedSubstitutionItem: won.items, Timeline: timeline, ItemAcquisitionResult: s.feedAcquisition(profile, result)}, nil
}

func (s startupFeedServer) HealChallengePowerV1(ctx context.Context, request *api.FeedHealChallengePowerV1_Types_Request) (*api.FeedHealChallengePowerV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	if request.GetItems() == nil {
		return nil, status.Error(codes.InvalidArgument, "challenge power heal items are required")
	}
	chargers := map[string]int64{}
	for _, charger := range request.GetItems().GetChargers() {
		if charger != nil {
			chargers["CHALLENGE_CHARGER_110030"] += int64(charger.GetAmount())
		}
	}
	state, err := s.players.HealChallengePower(ctx, current.ID, chargers, request.GetItems().GetVcAmount())
	if err != nil {
		if errors.Is(err, store.ErrInsufficientInventory) || errors.Is(err, store.ErrRuleViolation) {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	profile, _ := s.players.Profile(ctx, current.ID)
	return &api.FeedHealChallengePowerV1_Types_Response{ChallengePower: protoChallengePower(state), ItemAcquisitionResult: emptyItemAcquisitionResult(profile)}, nil
}

func (s startupFeedServer) SnoopV1(ctx context.Context, request *api.FeedSnoopV1_Types_Request) (*api.FeedSnoopV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	state, err := s.wonder.Snoop(ctx, current.ID, request.GetFeedId(), restoreItems(request.GetRevivalItems()))
	if err != nil {
		return nil, wonderPickError(err)
	}
	timeline, _, err := s.feedTimeline(ctx)
	if err != nil {
		return nil, err
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot load snoop item state")
	}
	return &api.FeedSnoopV1_Types_Response{ChallengePower: protoChallengePower(state), Timeline: timeline, ItemAcquisitionResult: snoopItemAcquisitionResult(profile)}, nil
}

func (s startupFeedServer) feedTimeline(ctx context.Context) (*feedpb.FeedTimeline, *feedpb.ChallengePower, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, nil, err
	}
	viewer, err := s.players.ProfileSummary(ctx, current.ID)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, "cannot load local profile")
	}
	list, err := s.wonder.Timeline(ctx, current.ID)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, "cannot load feed timeline")
	}
	social, err := s.players.SocialSnapshot(ctx, current.ID)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, "cannot load local friends")
	}
	// The game keeps its list until RenewAfter. The server decides itself when
	// to renew, so the game may always ask again and see changes at once.
	timeline := &feedpb.FeedTimeline{TimelineId: "local-feed", RenewAfter: timestamppb.New(list.Now)}
	language := languageForProfile(player.Profile{Settings: viewer.Settings})
	for _, pick := range list.Picks {
		contents := s.feedContents(pick, language)
		info := &feedpb.FeedChallengeInfo{StartAt: timestamppb.New(pick.CreatedAt), EndAt: timestamppb.New(pick.EndsAt), RemainingCount: 1, RequireFeedStamina: pick.Cost, NextChallengeNum: 1, IsSnooping: pick.Snooping}
		if pick.Picked >= 0 {
			info.RemainingCount, info.NextChallengeNum = 0, 2
		}
		switch pick.Kind {
		case store.WonderRare:
			timeline.LuckyFeeds = append(timeline.LuckyFeeds, &feedpb.LuckyFeed{LuckyFeedId: pick.ID, Contents: contents, ChallengeInfo: info, LuckyFeedType: feedpb.LuckyFeed_Types_LUCKY_FEED_TYPE_EVENT})
		case store.WonderBonus:
			timeline.FreeFeeds = append(timeline.FreeFeeds, &feedpb.FreeFeed{FreeFeedId: pick.ID, Contents: contents, ChallengeInfo: info})
		default:
			owner := &feedpb.FeedSharedPlayer{PlayerId: pick.OwnerID, Nickname: pick.OwnerName, IconId: pick.OwnerIcon, IsFriend: pick.Friend}
			owner.IsRequestingFriend = socialStatus(social, pick.OwnerID) == friendpb.FriendStatus_FRIEND_STATUS_SENT_REQUEST
			timeline.SomeoneFeeds = append(timeline.SomeoneFeeds, &feedpb.SomeoneFeed{SomeoneFeedId: pick.ID, Contents: contents, ChallengeInfo: info, PackId: pick.PackID, Player: owner})
		}
	}
	return timeline, protoChallengePower(list.Power), nil
}

func (s startupFeedServer) feedContents(pick store.WonderPick, language languagepb.Language) *feedpb.FeedContents {
	contents := &feedpb.FeedContents{Lang: language}
	for index, element := range pick.Elements {
		won := index == pick.Picked
		if element.Item != nil {
			contents.SubstitutionItems = append(contents.SubstitutionItems, &feedpb.FeedElementSubstitutionItem{Item: s.elementItems(element, language), Disable: won})
			continue
		}
		contents.Cards = append(contents.Cards, &feedpb.FeedElementCard{CardId: element.CardID, Lang: language, Disable: won, ExpansionId: element.ExpansionID})
	}
	return contents
}

func (s startupFeedServer) elementItems(element store.WonderElement, language languagepb.Language) *itempb.InventoryItems {
	items := &itempb.InventoryItems{}
	appendInventoryChange(items, *element.Item, s.players.Catalog(), language)
	return items
}

func (s startupFeedServer) challengeFeed(ctx context.Context, feedID, transactionID string, revival *feedpb.FeedRevivalItems) (wonderpick.Result, player.Profile, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return wonderpick.Result{}, player.Profile{}, err
	}
	result, err := s.wonder.Pick(ctx, current.ID, feedID, transactionID, restoreItems(revival))
	if err != nil {
		return result, player.Profile{}, wonderPickError(err)
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return result, player.Profile{}, status.Error(codes.Internal, "cannot load challenge reward")
	}
	return result, profile, nil
}

func restoreItems(items *feedpb.FeedRevivalItems) wonderpick.Restore {
	return wonderpick.Restore{RevivalClocks: int64(items.GetRevivalClock().GetAmount()), PokeGold: items.GetVcAmount()}
}

func wonderPickError(err error) error {
	switch {
	case errors.Is(err, store.ErrInsufficientInventory), errors.Is(err, store.ErrWonderPickExpired):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrRuleViolation), errors.Is(err, wonderpick.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, "cannot use the wonder pick")
	}
}

func protoChallengePower(state store.ChallengeState) *feedpb.ChallengePower {
	return &feedpb.ChallengePower{Amount: state.Power, LastAutoHealedAt: timestamppb.New(state.UpdatedAt), AutoHealLimit: store.ChallengePowerLimit, HealSecPerPower: int64(store.ChallengePowerPeriod.Seconds()), ManualHealLimit: 8}
}

type wonElement struct {
	cards []*cardpb.CardInstance
	items *itempb.InventoryItems
}

func (s startupFeedServer) wonElement(result wonderpick.Result, language languagepb.Language) wonElement {
	if result.Won.Item != nil {
		return wonElement{items: s.elementItems(result.Won, language)}
	}
	return wonElement{cards: []*cardpb.CardInstance{{CardId: result.Won.CardID, Lang: language, ExpansionId: result.Won.ExpansionID}}, items: &itempb.InventoryItems{}}
}

func (s startupFeedServer) feedAcquisition(profile player.Profile, result wonderpick.Result) *itemacquisitionpb.ItemAcquisitionResult {
	change := store.ShopInventoryChange{Kind: "card", ID: result.Won.CardID, Amount: 1}
	if result.Won.Item != nil {
		change = *result.Won.Item
	}
	acquisition := acquisitionWithCardDrops(profile, []store.ShopInventoryChange{change, {Kind: "exp", Amount: result.Experience}}, s.players.Catalog(), result.Drops)
	for _, items := range []*itempb.InventoryItems{acquisition.AcquiredItems, acquisition.AcceptedItems} {
		for _, card := range items.GetCardInstances() {
			if card.GetCardInstance().GetCardId() == result.Won.CardID {
				card.CardInstance.ExpansionId = result.Won.ExpansionID
			}
		}
	}
	return acquisition
}

// simulatedProfile builds the profile of a player invented for a Wonder Pick.
func simulatedProfile(ctx context.Context, wonder *wonderpick.Engine, viewerID, playerID string) (player.Profile, bool) {
	name, icon, err := wonder.Owner(ctx, viewerID, playerID)
	if err != nil {
		return player.Profile{}, false
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(playerID))
	return player.Profile{Player: store.Player{ID: playerID, DisplayName: name, Level: 5 + int(hash.Sum32()%45), CreatedAt: time.Now()}, Settings: store.Settings{IconID: icon}}, true
}

func snoopItemAcquisitionResult(profile player.Profile) *itemacquisitionpb.ItemAcquisitionResult {
	result := emptyItemAcquisitionResult()
	result.ItemState.RevivalClocks = protoResources(profile, &resourceFilter{}).GetRevivalClocks()
	return result
}

func matchingCardStocks(profile player.Profile, cardID string) []*cardpb.CardStock {
	for _, stock := range protoResources(profile, &resourceFilter{cards: map[string]bool{cardID: true}}).GetCardStocks() {
		if stock.GetCardId() == cardID {
			return []*cardpb.CardStock{stock}
		}
	}
	return nil
}
