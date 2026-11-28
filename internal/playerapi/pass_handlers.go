package playerapi

import (
	"context"
	"fmt"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	passpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pass"
	marketpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// passServer reports the passes granted from the desktop application as
// active, auto-renewing monthly subscriptions.
type passServer struct {
	api.UnimplementedPassServer
	players *player.Manager
}

func (s passServer) GetEntitlementsV1(ctx context.Context, _ *api.PassGetEntitlementsV1_Types_Request) (*api.PassGetEntitlementsV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	passes, err := s.players.Passes(ctx, current.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "local passes unavailable")
	}
	response := &api.PassGetEntitlementsV1_Types_Response{}
	now := time.Now().UTC()
	for _, subscription := range passes {
		entitlement := passEntitlement(current.ID, subscription, now)
		response.AvailableEntitlements = append(response.AvailableEntitlements, entitlement)
		response.Histories = append(response.Histories, &passpb.PassEntitlementHistory{PassId: subscription.PassID, Entitlements: []*passpb.PassEntitlement{entitlement}})
	}
	return response, nil
}

// passEntitlement describes the current month of a subscription: it renews
// every month from the day the pass was granted and never lapses.
func passEntitlement(playerID string, subscription store.PassSubscription, now time.Time) *passpb.PassEntitlement {
	months := 1
	for !subscription.StartedAt.AddDate(0, months, 0).After(now) {
		months++
	}
	period := passpb.PassEntitlement_Types_PERIOD_INITIAL
	if months > 1 {
		period = passpb.PassEntitlement_Types_PERIOD_RENEW
	}
	return &passpb.PassEntitlement{
		PassId:                subscription.PassID,
		Market:                marketpb.Market_MARKET_GOOGLE,
		ProductId:             subscription.PassID,
		UniqueOrderId:         fmt.Sprintf("local-%s-%s-%d", playerID, subscription.PassID, subscription.StartedAt.Unix()),
		StartsAt:              timestamppb.New(subscription.StartedAt.AddDate(0, months-1, 0)),
		EndsAt:                timestamppb.New(subscription.StartedAt.AddDate(0, months, 0)),
		AutoRenewing:          true,
		AutoRenewingUpdatedAt: timestamppb.New(subscription.StartedAt),
		Period:                period,
		LinkType:              passpb.PassEntitlement_Types_LINK_TYPE_DEFAULT,
	}
}
