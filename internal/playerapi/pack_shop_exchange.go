package playerapi

import (
	"context"
	"errors"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	cardpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/card"
	itempb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (s packShopServer) ExchangeV1(ctx context.Context, request *api.PackShopExchangeV1_Types_Request) (*api.PackShopExchangeV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	remaining, replay, err := s.players.ExchangePackPoints(ctx, current.ID, request.GetTransactionId(), request.GetPackCeilPointSharedGroupId(), request.GetCardId(), int64(request.GetAmount()))
	if err != nil {
		if errors.Is(err, store.ErrInsufficientInventory) {
			return nil, status.Error(codes.FailedPrecondition, "not enough pack points")
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	var drops []player.CardDrop
	if !replay {
		drops = recordCardAcquisitions(ctx, s.players, current.ID, map[string]int64{request.GetCardId(): int64(request.GetAmount())})
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot reload local profile")
	}
	acquisition := emptyItemAcquisitionResult(profile)
	if !replay {
		definition, _ := s.players.CardDefinition(request.GetCardId())
		card := &itempb.CardInstance{CardInstance: &cardpb.CardInstance{CardId: definition.ID, Lang: languageForProfile(profile), ExpansionId: firstExpansionID(definition.ExpansionIDs)}, Amount: int64(request.GetAmount())}
		acquisition.AcquiredItems.CardInstances = append(acquisition.AcquiredItems.CardInstances, card)
		acquisition.AcceptedItems.CardInstances = append(acquisition.AcceptedItems.CardInstances, proto.Clone(card).(*itempb.CardInstance))
	}
	includeItemState(acquisition, profile, []string{request.GetCardId()}, acquisition.AcquiredItems)
	applyCardDrops(acquisition, drops, profile)
	return &api.PackShopExchangeV1_Types_Response{PackCeilPoint: &itempb.PackCeilPoint{Amount: remaining, PackCeilPointSharedGroupId: request.GetPackCeilPointSharedGroupId()}, ItemAcquisitionResult: acquisition}, nil
}
