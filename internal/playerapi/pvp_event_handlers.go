package playerapi

import (
	"context"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	pvppb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pvp"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// pvpEventServer serves emblem events: players of the same open event are
// paired, and wins unlock the event's emblems.
type pvpEventServer struct {
	api.UnimplementedPvpEventServer
	pvp *pvpService
}

// emblemEvent returns an open emblem event, the requested one when given.
func (s *pvpService) emblemEvent(id string) (catalog.EmblemEvent, error) {
	data, err := s.players.PvpData()
	if err != nil {
		return catalog.EmblemEvent{}, status.Error(codes.Internal, "PvP master data unavailable")
	}
	active := data.ActiveEmblemEvents(s.now())
	for _, event := range active {
		if id == "" || event.ID == id {
			return event, nil
		}
	}
	if id != "" {
		// A finished event's profile stays readable.
		for _, event := range data.EmblemEvents {
			if event.ID == id {
				return event, nil
			}
		}
	}
	return catalog.EmblemEvent{}, status.Error(codes.FailedPrecondition, "no emblem event is open")
}

// reachedStep returns the highest step reached with `wins`, if any.
func reachedStep(event catalog.EmblemEvent, wins int64) (catalog.EmblemEventStep, bool) {
	var reached catalog.EmblemEventStep
	found := false
	for _, step := range event.Steps {
		if wins >= step.Threshold {
			reached, found = step, true
		}
	}
	return reached, found
}

func (s pvpEventServer) RequestEmblemMatchingV2(ctx context.Context, request *api.PvpEventRequestEmblemMatchingV2_Types_Request) (*api.PvpEventRequestEmblemMatchingV2_Types_Response, error) {
	event, err := s.pvp.emblemEvent("")
	if err != nil {
		return nil, err
	}
	participant, err := s.pvp.participant(ctx, request.GetDeck())
	if err != nil {
		return nil, err
	}
	s.pvp.hub.RequestMatching(participant, battle.ModeEvent, event.ID)
	return &api.PvpEventRequestEmblemMatchingV2_Types_Response{PollingIntervalMs: s.pvp.pollMillis()}, nil
}

func (s pvpEventServer) DeleteMatchingV2(ctx context.Context, _ *api.PvpEventDeleteMatchingV2_Types_Request) (*api.PvpEventDeleteMatchingV2_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	s.pvp.hub.CancelMatching(current.ID)
	return &api.PvpEventDeleteMatchingV2_Types_Response{}, nil
}

func (s pvpEventServer) GetMatchingResultV2(ctx context.Context, _ *api.PvpEventGetMatchingResultV2_Types_Request) (*api.PvpEventGetMatchingResultV2_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	return &api.PvpEventGetMatchingResultV2_Types_Response{Status: matchingStatus(s.pvp.hub.MatchingStatus(current.ID))}, nil
}

func (s pvpEventServer) StartBattleV2(ctx context.Context, _ *api.PvpEventStartBattleV2_Types_Request) (*api.PvpEventStartBattleV2_Types_Response, error) {
	info, err := s.pvp.start(ctx)
	if err != nil {
		return nil, err
	}
	used, err := s.pvp.useRentalDeck(ctx, info.Self)
	if err != nil {
		return nil, err
	}
	if err := s.pvp.players.AddAction(ctx, info.Self.PlayerID, player.ActionPVPTry, "", 1, true); err != nil {
		return nil, status.Error(codes.Internal, "cannot record PvP action")
	}
	return &api.PvpEventStartBattleV2_Types_Response{
		AuthInfo:            &api.PvpEventBattleServerAuthInfo{Host: s.pvp.host, Port: battleServerPort, AuthToken: info.AuthToken},
		Match:               &api.PvpEventEstablishedMatch{BattleId: info.BattleID, Self: eventMatchedPlayer(info.Self), Opponent: eventMatchedPlayer(info.Opponent)},
		RentalDeckUsedCount: used,
	}, nil
}

func (s pvpEventServer) FinishBattleV1(ctx context.Context, request *api.PvpEventFinishBattleV1_Types_Request) (*api.PvpEventFinishBattleV1_Types_Response, error) {
	info, err := s.pvp.finish(ctx, request.GetFinishBattleToken(), request.GetLoseDeclaration(), battle.ResultDraw)
	if err != nil {
		return nil, err
	}
	granted, dropped, added, err := s.pvp.settleBattle(ctx, info)
	if err != nil {
		return nil, err
	}
	if added && info.Key != "" {
		steps, err := s.pvp.progressEmblem(ctx, info)
		if err != nil {
			return nil, err
		}
		granted = append(granted, steps...)
	}
	acquisition, err := s.pvp.acquisition(ctx, info.Self.PlayerID, granted)
	if err != nil {
		return nil, err
	}
	return &api.PvpEventFinishBattleV1_Types_Response{
		ItemAcquisitionResult: acquisition,
		Result:                pvppb.PvPResult(info.Result),
		OpponentDeck:          s.pvp.opponentDeck(ctx, info.Opponent),
		OpponentRentalDeckId:  info.Opponent.Deck.RentalDeckID,
		DroppedRewardIds:      dropped,
	}, nil
}

// progressEmblem counts the battle and grants, once each, the emblem and
// rewards of every step reached. It returns what it granted.
func (s *pvpService) progressEmblem(ctx context.Context, info battle.FinishInfo) ([]store.ShopInventoryChange, error) {
	event, err := s.emblemEvent(info.Key)
	if err != nil {
		return nil, nil
	}
	state, err := s.players.PvpEmblem(ctx, info.Self.PlayerID, event.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "emblem event progress unavailable")
	}
	before := state.Wins
	state.Battles++
	if info.Result == battle.ResultWin {
		state.Wins++
	}
	if err := s.players.SavePvpEmblem(ctx, state); err != nil {
		return nil, status.Error(codes.Internal, "cannot save emblem event progress")
	}
	var granted []store.ShopInventoryChange
	for _, step := range event.Steps {
		if step.Threshold <= 0 || step.Threshold > state.Wins {
			continue
		}
		var rewards []store.ShopInventoryChange
		if step.Threshold > before {
			// Emblems of steps reached earlier were already granted.
			if rewards, err = s.players.DecorationChange(step.EmblemItemID); err != nil {
				return nil, status.Error(codes.Internal, "cannot resolve the event emblem")
			}
		}
		items, _, err := s.players.PvpRewards(step.RewardIDs, false)
		if err != nil {
			return nil, status.Error(codes.Internal, "cannot resolve the event step rewards")
		}
		rewards = append(rewards, items...)
		if len(rewards) == 0 {
			continue
		}
		// Steps are claimed by ID, so an edited win count never grants twice.
		claimed, err := s.players.ClaimPvpRewards(ctx, info.Self.PlayerID, "event:"+event.ID+":"+step.ID, rewards)
		if err != nil {
			return nil, status.Error(codes.Internal, "cannot grant the event step rewards")
		}
		if claimed {
			granted = append(granted, rewards...)
		}
	}
	return granted, nil
}

func (s pvpEventServer) GetEmblemProfileV1(ctx context.Context, request *api.PvpEventGetEmblemProfileV1_Types_Request) (*api.PvpEventGetEmblemProfileV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	event, err := s.pvp.emblemEvent(request.GetEmblemEventId())
	if err != nil {
		return nil, err
	}
	state, err := s.pvp.players.PvpEmblem(ctx, current.ID, event.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "emblem event progress unavailable")
	}
	return emblemProfile(event, state), nil
}

func emblemProfile(event catalog.EmblemEvent, state store.PvpEmblemState) *api.PvpEventGetEmblemProfileV1_Types_Response {
	response := &api.PvpEventGetEmblemProfileV1_Types_Response{WinType: api.EmblemEventWinType_EMBLEM_EVENT_WIN_TYPE_COUNT, Value: state.Wins}
	if step, ok := reachedStep(event, state.Wins); ok {
		response.CurrentEmblemStepId = step.ID
	}
	if len(event.Steps) > 0 {
		last := event.Steps[len(event.Steps)-1]
		response.TerminalEmblemStepId, response.MaxValue = last.ID, last.Threshold
	}
	return response
}

func eventMatchedPlayer(value battle.Player) *api.PvpEventMatchedPlayer {
	return &api.PvpEventMatchedPlayer{
		PlayerId:    value.PlayerID,
		Nickname:    value.Nickname,
		IconId:      value.IconID,
		PlayerLevel: value.Level,
		EmblemIds:   value.EmblemIDs,
		MainRank:    pvppb.MainRankType(value.MainRank),
		SubRank:     pvppb.SubRankType(value.SubRank),
		MessageId:   value.MessageID,
	}
}
