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
	"google.golang.org/protobuf/types/known/timestamppb"
)

// pvpRankServer serves ranked matches: local opponents first, the season's
// bots when nobody else is waiting, and season points kept per profile.
type pvpRankServer struct {
	api.UnimplementedPvpRankServer
	pvp *pvpService
}

// season returns the open ranked season, or the latest started one so local
// ranked matches keep working between seasons.
func (s *pvpService) season() (catalog.RankSeason, error) {
	data, err := s.players.PvpData()
	if err != nil {
		return catalog.RankSeason{}, status.Error(codes.Internal, "PvP master data unavailable")
	}
	if season, ok := data.CurrentSeason(s.now()); ok {
		return season, nil
	}
	return catalog.RankSeason{}, status.Error(codes.FailedPrecondition, "no ranked season in master data")
}

func (s *pvpService) rankState(ctx context.Context, playerID string) (store.PvpRankState, catalog.RankSeason, error) {
	season, err := s.season()
	if err != nil {
		return store.PvpRankState{}, season, err
	}
	state, err := s.players.PvpRank(ctx, playerID, season.ID)
	if err != nil {
		return state, season, status.Error(codes.Internal, "ranked progress unavailable")
	}
	return state, season, nil
}

func seasonProfile(state store.PvpRankState, season catalog.RankSeason) *pvppb.SeasonProfile {
	rank := season.Rank(state.Points)
	profile := &pvppb.SeasonProfile{SeasonId: season.ID, Point: state.Points, MainRank: pvppb.MainRankType(rank.MainRank), SubRank: pvppb.SubRankType(rank.SubRank), NumberOfWins: state.Wins, NumberOfLosses: state.Losses}
	if total := state.Wins + state.Losses; total > 0 {
		profile.WinRatePer10000 = int32(state.Wins * 10000 / total)
	}
	return profile
}

// applyRank moves a player's points after a ranked battle.
func applyRank(state *store.PvpRankState, season catalog.RankSeason, result battle.Result) *pvppb.RankPointShift {
	before := season.Rank(state.Points)
	shift := &pvppb.RankPointShift{PointBefore: state.Points, MainRankBefore: pvppb.MainRankType(before.MainRank), SubRankBefore: pvppb.SubRankType(before.SubRank)}
	switch result {
	case battle.ResultWin:
		bonus := int64(0)
		if len(before.WinBonus) > 0 {
			index := int(state.Streak)
			if index >= len(before.WinBonus) {
				index = len(before.WinBonus) - 1
			}
			bonus = before.WinBonus[index]
		}
		state.Points += before.WinPoint + bonus
		state.Streak++
		state.Wins++
		shift.AcquisitionPoints = before.WinPoint
		shift.BonusPoints = bonus
	case battle.ResultLose:
		state.Points -= before.LosePoint
		if !before.Relegation && state.Points < before.MinPoint {
			state.Points = before.MinPoint
		}
		if state.Points < 0 {
			state.Points = 0
		}
		state.Streak = 0
		state.Losses++
		shift.AcquisitionPoints = -before.LosePoint
	}
	after := season.Rank(state.Points)
	shift.PointAfter = state.Points
	shift.MainRankAfter = pvppb.MainRankType(after.MainRank)
	shift.SubRankAfter = pvppb.SubRankType(after.SubRank)
	shift.Promoted = after.Order > before.Order
	shift.Relegated = after.Order < before.Order
	return shift
}

// settleRank records the battle and, the first time, moves the points.
func (s *pvpService) settleRank(ctx context.Context, info battle.FinishInfo) (*pvppb.RankPointShift, []store.ShopInventoryChange, error) {
	state, season, err := s.rankState(ctx, info.Self.PlayerID)
	if err != nil {
		return nil, nil, err
	}
	granted, _, added, err := s.settleBattle(ctx, info)
	if err != nil {
		return nil, nil, err
	}
	if !added {
		rank := season.Rank(state.Points)
		return &pvppb.RankPointShift{PointBefore: state.Points, PointAfter: state.Points, MainRankBefore: pvppb.MainRankType(rank.MainRank), SubRankBefore: pvppb.SubRankType(rank.SubRank), MainRankAfter: pvppb.MainRankType(rank.MainRank), SubRankAfter: pvppb.SubRankType(rank.SubRank)}, nil, nil
	}
	shift := applyRank(&state, season, info.Result)
	if err := s.players.SavePvpRank(ctx, state); err != nil {
		return nil, nil, status.Error(codes.Internal, "cannot save ranked progress")
	}
	return shift, granted, nil
}

func (s pvpRankServer) RequestMatchingV1(ctx context.Context, request *api.PvpRankRequestMatchingV1_Types_Request) (*api.PvpRankRequestMatchingV1_Types_Response, error) {
	participant, err := s.pvp.participant(ctx, request.GetDeck())
	if err != nil {
		return nil, err
	}
	state, season, err := s.pvp.rankState(ctx, participant.PlayerID)
	if err != nil {
		return nil, err
	}
	rank := season.Rank(state.Points)
	participant.MainRank, participant.SubRank = rank.MainRank, rank.SubRank
	s.pvp.hub.RequestMatching(participant, battle.ModeRank, season.ID)
	return &api.PvpRankRequestMatchingV1_Types_Response{PollingIntervalMs: s.pvp.pollMillis()}, nil
}

func (s pvpRankServer) DeleteMatchingV1(ctx context.Context, _ *api.PvpRankDeleteMatchingV1_Types_Request) (*api.PvpRankDeleteMatchingV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	s.pvp.hub.CancelMatching(current.ID)
	return &api.PvpRankDeleteMatchingV1_Types_Response{}, nil
}

func (s pvpRankServer) GetMatchingResultV1(ctx context.Context, _ *api.PvpRankGetMatchingResultV1_Types_Request) (*api.PvpRankGetMatchingResultV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	return &api.PvpRankGetMatchingResultV1_Types_Response{Status: matchingStatus(s.pvp.hub.MatchingStatus(current.ID))}, nil
}

func (s pvpRankServer) StartBattleV1(ctx context.Context, _ *api.PvpRankStartBattleV1_Types_Request) (*api.PvpRankStartBattleV1_Types_Response, error) {
	info, err := s.pvp.start(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.pvp.players.AddAction(ctx, info.Self.PlayerID, player.ActionPVPRankTry, "", 1, true); err != nil {
		return nil, status.Error(codes.Internal, "cannot record ranked action")
	}
	match := &pvppb.PvpRankEstablishedMatch{BattleId: info.BattleID, Self: rankMatchedPlayer(info.Self)}
	if info.Bot != nil {
		match.IsBot = true
		match.BotDeckId = info.Bot.DeckID
		return &api.PvpRankStartBattleV1_Types_Response{AuthInfo: &pvppb.PvpRankBattleServerAuthInfo{}, Match: match}, nil
	}
	match.OpponentPlayer = rankMatchedPlayer(info.Opponent)
	return &api.PvpRankStartBattleV1_Types_Response{
		AuthInfo: &pvppb.PvpRankBattleServerAuthInfo{Host: s.pvp.host, Port: battleServerPort, AuthToken: info.AuthToken},
		Match:    match,
	}, nil
}

func (s pvpRankServer) FinishBattleV1(ctx context.Context, request *api.PvpRankFinishBattleV1_Types_Request) (*api.PvpRankFinishBattleV1_Types_Response, error) {
	info, err := s.pvp.finish(ctx, request.GetFinishBattleToken(), false, battle.Result(request.GetBotBattleResult()))
	if err != nil {
		return nil, err
	}
	shift, granted, err := s.pvp.settleRank(ctx, info)
	if err != nil {
		return nil, err
	}
	acquisition, err := s.pvp.acquisition(ctx, info.Self.PlayerID, granted)
	if err != nil {
		return nil, err
	}
	return &api.PvpRankFinishBattleV1_Types_Response{
		ItemAcquisitionResult: acquisition,
		Result:                pvppb.PvPResult(info.Result),
		PointShift:            shift,
		RankRecorded:          true,
		OpponentDeck:          s.pvp.opponentDeck(ctx, info.Opponent),
		OpponentRentalDeckId:  info.Opponent.Deck.RentalDeckID,
	}, nil
}

// DeclareLossV1 ends the player's current ranked battle as a loss.
func (s pvpRankServer) DeclareLossV1(ctx context.Context, _ *api.PvpRankDeclareLossV1_Types_Request) (*api.PvpRankDeclareLossV1_Types_Response, error) {
	info, err := s.pvp.finish(ctx, "", true, battle.ResultLose)
	if err != nil {
		return nil, err
	}
	shift, _, err := s.pvp.settleRank(ctx, info)
	if err != nil {
		return nil, err
	}
	return &api.PvpRankDeclareLossV1_Types_Response{Result: pvppb.PvPResult(info.Result), PointShift: shift}, nil
}

func (s pvpRankServer) GetCurrentSeasonProfileV1(ctx context.Context, _ *api.PvpRankGetCurrentSeasonProfileV1_Types_Request) (*api.PvpRankGetCurrentSeasonProfileV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	state, season, err := s.pvp.rankState(ctx, current.ID)
	if err != nil {
		return nil, err
	}
	return &api.PvpRankGetCurrentSeasonProfileV1_Types_Response{
		Profile:              seasonProfile(state, season),
		CurrentWinningStreak: state.Streak,
		IsFirstTime:          state.Wins+state.Losses == 0,
		RankingUnavailable:   true,
	}, nil
}

// seasonRewards grants, once per season, the rewards and emblem of the final
// rank of a player who took part in it. It returns what it granted.
func (s *pvpService) seasonRewards(ctx context.Context, state store.PvpRankState, season catalog.RankSeason) ([]store.ShopInventoryChange, error) {
	if state.UpdatedAt.IsZero() {
		return nil, nil
	}
	rank := season.Rank(state.Points)
	rewards, _, err := s.players.PvpRewards(rank.RewardIDs, false)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot resolve the season rewards")
	}
	emblem, err := s.players.DecorationChange(rank.EmblemID)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot resolve the season emblem")
	}
	rewards = append(rewards, emblem...)
	if len(rewards) == 0 {
		return nil, nil
	}
	claimed, err := s.players.ClaimPvpRewards(ctx, state.PlayerID, "season:"+season.ID, rewards)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot grant the season rewards")
	}
	if !claimed {
		return nil, nil
	}
	return rewards, nil
}

// GetSeasonResultV1 is requested when opening Ranked during a result announcement.
func (s pvpRankServer) GetSeasonResultV1(ctx context.Context, _ *api.PvpRankGetSeasonResultV1_Types_Request) (*api.PvpRankGetSeasonResultV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	data, err := s.pvp.players.PvpData()
	if err != nil {
		return nil, status.Error(codes.Internal, "PvP master data unavailable")
	}
	season, ok := data.ResultSeason(s.pvp.now())
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "no ranked season results are open")
	}
	state, err := s.pvp.players.PvpRank(ctx, current.ID, season.ID)
	if err != nil {
		return nil, status.Error(codes.Internal, "ranked progress unavailable")
	}
	granted, err := s.pvp.seasonRewards(ctx, state, season)
	if err != nil {
		return nil, err
	}
	acquisition, err := s.pvp.acquisition(ctx, current.ID, granted)
	if err != nil {
		return nil, err
	}
	return &api.PvpRankGetSeasonResultV1_Types_Response{
		Profile:               seasonProfile(state, season),
		ItemAcquisitionResult: acquisition,
		IsJoined:              !state.UpdatedAt.IsZero(),
	}, nil
}

func (s pvpRankServer) ListRecentBattleRecordsV1(ctx context.Context, _ *api.PvpRankListRecentBattleRecordsV1_Types_Request) (*api.PvpRankListRecentBattleRecordsV1_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.pvp.players.PvpRecords(ctx, current.ID, battle.ModeRank.String(), 30)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot list ranked battles")
	}
	response := &api.PvpRankListRecentBattleRecordsV1_Types_Response{}
	for _, record := range stored {
		response.BattleRecords = append(response.BattleRecords, &pvppb.PvpRankBattleRecords{
			BattleId:       record.BattleID,
			PvpResult:      pvppb.PvPResult(record.Result),
			CompletedAt:    timestamppb.New(record.FinishedAt),
			PlayerName:     record.OpponentName,
			SelfPlayer:     &pvppb.BattleRecordPlayerInfo{PlayerName: current.DisplayName},
			OpponentPlayer: &pvppb.BattleRecordPlayerInfo{PlayerName: record.OpponentName},
		})
	}
	return response, nil
}

// Local profiles have no worldwide ranking.
func (s pvpRankServer) GetCurrentSeasonRankingV1(ctx context.Context, _ *api.PvpRankGetCurrentSeasonRankingV1_Types_Request) (*api.PvpRankGetCurrentSeasonRankingV1_Types_Response, error) {
	if _, err := currentPlayer(ctx); err != nil {
		return nil, err
	}
	return &api.PvpRankGetCurrentSeasonRankingV1_Types_Response{IsOpen: true, RankingUnavailable: true}, nil
}

func rankMatchedPlayer(value battle.Player) *pvppb.PvpRankMatchedPlayer {
	return &pvppb.PvpRankMatchedPlayer{
		PlayerId:    value.PlayerID,
		Nickname:    value.Nickname,
		IconId:      value.IconID,
		PlayerLevel: int64(value.Level),
		MainRank:    pvppb.MainRankType(value.MainRank),
		SubRank:     pvppb.SubRankType(value.SubRank),
		EmblemIds:   value.EmblemIDs,
		MessageId:   value.MessageID,
	}
}
