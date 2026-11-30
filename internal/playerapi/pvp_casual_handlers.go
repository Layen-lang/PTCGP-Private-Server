package playerapi

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	pvppb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pvp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// privateMatchRuleLifetime bounds how long a room password keeps its rule.
const privateMatchRuleLifetime = time.Hour

// pvpCasualServer serves random and private versus matches between local
// players, and the private-room rules they share.
type pvpCasualServer struct {
	api.UnimplementedPvpCasualServer
	rules *privateMatchRules
	pvp   *pvpService
}

type privateMatchRule struct {
	setting   *api.PrivateMatchRuleSetting
	expiresAt time.Time
}

type privateMatchRules struct {
	mu    sync.Mutex
	now   func() time.Time
	rules map[string]privateMatchRule
}

func newPrivateMatchRules() *privateMatchRules {
	return &privateMatchRules{now: time.Now, rules: make(map[string]privateMatchRule)}
}

// setup stores a copy of setting and reports whether the password had no live rule.
func (r *privateMatchRules) setup(password string, setting *api.PrivateMatchRuleSetting) (*api.PrivateMatchRuleSetting, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.prune(now)
	_, exists := r.rules[password]
	if setting == nil {
		setting = &api.PrivateMatchRuleSetting{}
	}
	stored := proto.Clone(setting).(*api.PrivateMatchRuleSetting)
	r.rules[password] = privateMatchRule{setting: stored, expiresAt: now.Add(privateMatchRuleLifetime)}
	return proto.Clone(stored).(*api.PrivateMatchRuleSetting), !exists
}

func (r *privateMatchRules) get(password string) (*api.PrivateMatchRuleSetting, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune(r.now())
	rule, ok := r.rules[password]
	if !ok {
		return nil, false
	}
	return proto.Clone(rule.setting).(*api.PrivateMatchRuleSetting), true
}

func (r *privateMatchRules) prune(now time.Time) {
	for password, rule := range r.rules {
		if !now.Before(rule.expiresAt) {
			delete(r.rules, password)
		}
	}
}

func privateMatchPassword(value string) (string, error) {
	password := strings.TrimSpace(value)
	if password == "" {
		return "", status.Error(codes.InvalidArgument, "password is required")
	}
	return password, nil
}

func (s pvpCasualServer) SetupPrivateMatchRuleV1(ctx context.Context, request *api.PvpCasualSetupPrivateMatchRuleV1_Types_Request) (*api.PvpCasualSetupPrivateMatchRuleV1_Types_Response, error) {
	if _, err := currentPlayer(ctx); err != nil {
		return nil, err
	}
	password, err := privateMatchPassword(request.GetPassword())
	if err != nil {
		return nil, err
	}
	setting, created := s.rules.setup(password, request.GetRuleSetting())
	return &api.PvpCasualSetupPrivateMatchRuleV1_Types_Response{RuleSetting: setting, IsNew: created}, nil
}

// GetPrivateMatchRuleV1 returns no setting when the password has no live rule,
// which the client treats as an unrestricted room.
func (s pvpCasualServer) GetPrivateMatchRuleV1(ctx context.Context, request *api.PvpCasualGetPrivateMatchRuleV1_Types_Request) (*api.PvpCasualGetPrivateMatchRuleV1_Types_Response, error) {
	if _, err := currentPlayer(ctx); err != nil {
		return nil, err
	}
	password, err := privateMatchPassword(request.GetPassword())
	if err != nil {
		return nil, err
	}
	setting, _ := s.rules.get(password)
	return &api.PvpCasualGetPrivateMatchRuleV1_Types_Response{RuleSetting: setting}, nil
}

// The histories list the player's local versus battles.
func (s pvpCasualServer) ListPublicMatchBattleRecordsV1(ctx context.Context, _ *api.PvpCasualListPublicMatchBattleRecordsV1_Types_Request) (*api.PvpCasualListPublicMatchBattleRecordsV1_Types_Response, error) {
	records, err := s.pvp.records(ctx, battle.ModeCasualRandom)
	if err != nil {
		return nil, err
	}
	return &api.PvpCasualListPublicMatchBattleRecordsV1_Types_Response{Records: records}, nil
}

func (s pvpCasualServer) ListPrivateMatchBattleRecordsV1(ctx context.Context, _ *api.PvpCasualListPrivateMatchBattleRecordsV1_Types_Request) (*api.PvpCasualListPrivateMatchBattleRecordsV1_Types_Response, error) {
	records, err := s.pvp.records(ctx, battle.ModeCasualPrivate)
	if err != nil {
		return nil, err
	}
	return &api.PvpCasualListPrivateMatchBattleRecordsV1_Types_Response{Records: records}, nil
}

func (s pvpCasualServer) RequestPublicMatchingV2(ctx context.Context, request *api.PvpCasualRequestPublicMatchingV2_Types_Request) (*api.PvpCasualRequestPublicMatchingV2_Types_Response, error) {
	participant, err := s.pvp.participant(ctx, request.GetDeck())
	if err != nil {
		return nil, err
	}
	participant.Stance = int32(request.GetMatchingStance())
	s.pvp.hub.RequestMatching(participant, battle.ModeCasualRandom, "")
	return &api.PvpCasualRequestPublicMatchingV2_Types_Response{PollingIntervalMs: s.pvp.pollMillis()}, nil
}

func (s pvpCasualServer) RequestPrivateMatchingV2(ctx context.Context, request *api.PvpCasualRequestPrivateMatchingV2_Types_Request) (*api.PvpCasualRequestPrivateMatchingV2_Types_Response, error) {
	password, err := privateMatchPassword(request.GetPassword())
	if err != nil {
		return nil, err
	}
	participant, err := s.pvp.participant(ctx, request.GetDeck())
	if err != nil {
		return nil, err
	}
	s.pvp.hub.RequestMatching(participant, battle.ModeCasualPrivate, password)
	return &api.PvpCasualRequestPrivateMatchingV2_Types_Response{PollingIntervalMs: s.pvp.pollMillis()}, nil
}

func (s pvpCasualServer) DeleteMatchingV2(ctx context.Context, _ *api.PvpCasualDeleteMatchingV2_Types_Request) (*api.PvpCasualDeleteMatchingV2_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	s.pvp.hub.CancelMatching(current.ID)
	return &api.PvpCasualDeleteMatchingV2_Types_Response{}, nil
}

func (s pvpCasualServer) GetMatchingResultV2(ctx context.Context, _ *api.PvpCasualGetMatchingResultV2_Types_Request) (*api.PvpCasualGetMatchingResultV2_Types_Response, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	return &api.PvpCasualGetMatchingResultV2_Types_Response{Status: matchingStatus(s.pvp.hub.MatchingStatus(current.ID))}, nil
}

func (s pvpCasualServer) StartBattleV2(ctx context.Context, _ *api.PvpCasualStartBattleV2_Types_Request) (*api.PvpCasualStartBattleV2_Types_Response, error) {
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
	return &api.PvpCasualStartBattleV2_Types_Response{
		AuthInfo:            &api.PvpCasualBattleServerAuthInfo{Host: s.pvp.host, Port: battleServerPort, AuthToken: info.AuthToken},
		Match:               &api.PvpCasualEstablishedMatch{BattleId: info.BattleID, Self: casualMatchedPlayer(info.Self), Opponent: casualMatchedPlayer(info.Opponent)},
		RentalDeckUsedCount: used,
	}, nil
}

func (s pvpCasualServer) FinishBattleV1(ctx context.Context, request *api.PvpCasualFinishBattleV1_Types_Request) (*api.PvpCasualFinishBattleV1_Types_Response, error) {
	info, err := s.pvp.finish(ctx, request.GetFinishBattleToken(), request.GetLoseDeclaration(), battle.ResultDraw)
	if err != nil {
		return nil, err
	}
	granted, _, _, err := s.pvp.settleBattle(ctx, info)
	if err != nil {
		return nil, err
	}
	acquisition, err := s.pvp.acquisition(ctx, info.Self.PlayerID, granted)
	if err != nil {
		return nil, err
	}
	return &api.PvpCasualFinishBattleV1_Types_Response{
		ItemAcquisitionResult: acquisition,
		Result:                pvppb.PvPResult(info.Result),
		OpponentDeck:          s.pvp.opponentDeck(ctx, info.Opponent),
		OpponentRentalDeckId:  info.Opponent.Deck.RentalDeckID,
	}, nil
}

func casualMatchedPlayer(value battle.Player) *api.PvpCasualMatchedPlayer {
	return &api.PvpCasualMatchedPlayer{
		PlayerId:       value.PlayerID,
		Nickname:       value.Nickname,
		IconId:         value.IconID,
		PlayerLevel:    value.Level,
		EmblemIds:      value.EmblemIDs,
		MatchingStance: api.MatchingStance(value.Stance),
		MessageId:      value.MessageID,
	}
}
