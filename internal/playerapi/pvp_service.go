package playerapi

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	api "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/player_api"
	deckpb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/deck"
	itemacquisition "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/item_acquisition"
	language "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/language"
	pvppb "github.com/Layen-lang/PTCGP-Private-Server/internal/proto/takasho/schema/lettuce_server/resource/pvp"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/protocol"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// battleServerPort is the port StartBattle hands out with the Player API
// host: the local server serves the battle stream next to the Player API.
const battleServerPort = 443

// pvpService connects the PvP Player API services to the process-wide
// battle hub shared by every device of this panel.
type pvpService struct {
	players *player.Manager
	hub     *battle.Hub
	host    string
	now     func() time.Time
}

func newPvpService(players *player.Manager, profile protocol.Profile) *pvpService {
	// The client connects to Host + ":" + Port with gRPC, which needs the scheme.
	service := &pvpService{players: players, hub: battle.Default(), host: "https://" + profile.PlayerAPIHost, now: time.Now}
	service.hub.Configure(func(options *battle.Options) {
		if options.PickBot == nil {
			options.PickBot = service.pickBot
		}
	})
	return service
}

func (s *pvpService) pollMillis() int64 {
	return s.hub.PollInterval().Milliseconds()
}

// participant describes the current player for matchmaking.
func (s *pvpService) participant(ctx context.Context, ref *pvppb.PvpBattleDeck) (battle.Player, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return battle.Player{}, err
	}
	profile, err := s.players.Profile(ctx, current.ID)
	if err != nil {
		return battle.Player{}, status.Error(codes.Internal, "local profile unavailable")
	}
	deck, err := s.deck(ctx, current.ID, ref)
	if err != nil {
		return battle.Player{}, err
	}
	return battle.Player{
		PlayerID:  current.ID,
		Nickname:  profile.Player.DisplayName,
		IconID:    profile.Settings.IconID,
		MessageID: profile.Settings.MessageID,
		Level:     uint64(profile.Player.Level),
		EmblemIDs: profile.EmblemIDs,
		Serial:    s.players.EmulatorSerial(ctx),
		Deck:      deck,
	}, nil
}

// deck resolves a battle deck: one of the player's decks or a rental deck.
func (s *pvpService) deck(ctx context.Context, playerID string, ref *pvppb.PvpBattleDeck) (battle.Deck, error) {
	switch ref.GetType() {
	case pvppb.PvpBattleDeck_Types_DECK_TYPE_MY_DECK:
		decks, err := s.players.Decks(ctx, playerID)
		if err != nil {
			return battle.Deck{}, status.Error(codes.Internal, "cannot load local decks")
		}
		for _, deck := range decks {
			if deck.ID == ref.GetMyDeckId() {
				return battleDeck(deck), nil
			}
		}
		return battle.Deck{}, status.Error(codes.NotFound, "deck not found")
	case pvppb.PvpBattleDeck_Types_DECK_TYPE_RENTAL_DECK, pvppb.PvpBattleDeck_Types_DECK_TYPE_RENTAL_DECK_V2:
		data, err := s.players.PvpData()
		if err != nil {
			return battle.Deck{}, status.Error(codes.Internal, "PvP master data unavailable")
		}
		rental, ok := data.RentalDecks[ref.GetRentalDeckId()]
		if !ok || len(rental.Cards) == 0 {
			return battle.Deck{}, status.Error(codes.NotFound, "rental deck not found")
		}
		return battle.Deck{Cards: rental.Cards, Energies: rental.Energies, ShieldID: rental.ShieldID, PlayMatID: rental.PlayMat, CoinID: rental.CoinID, RentalDeckID: rental.ID}, nil
	}
	return battle.Deck{}, status.Error(codes.InvalidArgument, "a battle deck is required")
}

func battleDeck(deck store.Deck) battle.Deck {
	ids := make([]string, 0, len(deck.Cards))
	for id := range deck.Cards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	result := battle.Deck{Energies: deck.EnergyTypes, ShieldID: deck.ShieldID, PlayMatID: deck.PlayMatID, CoinID: deck.CoinSkinID, MyDeckID: deck.ID}
	for _, id := range ids {
		for count := int64(0); count < deck.Cards[id]; count++ {
			result.Cards = append(result.Cards, id)
		}
	}
	return result
}

// pickBot chooses a ranked bot from the active season's bot group.
func (s *pvpService) pickBot(player battle.Player) (battle.Bot, bool) {
	data, err := s.players.PvpData()
	if err != nil {
		return battle.Bot{}, false
	}
	var candidates []string
	if season, ok := data.ActiveSeason(s.now()); ok {
		candidates = data.BotGroups[season.BotGroupID]
	}
	if len(candidates) == 0 {
		for id := range data.BotDecks {
			candidates = append(candidates, id)
		}
		sort.Strings(candidates)
	}
	if len(candidates) == 0 {
		return battle.Bot{}, false
	}
	// Vary the bot between battles without needing shared state.
	index := int(s.now().UnixNano()/int64(time.Millisecond)) % len(candidates)
	return battle.Bot{BotID: candidates[index], DeckID: candidates[index]}, true
}

// start returns the battle credentials, mapping hub errors to gRPC codes.
func (s *pvpService) start(ctx context.Context) (battle.StartInfo, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return battle.StartInfo{}, err
	}
	info, err := s.hub.StartBattle(current.ID)
	switch {
	case errors.Is(err, battle.ErrNoMatch):
		return info, status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, battle.ErrNoEngine):
		return info, status.Error(codes.Unavailable, err.Error())
	case err != nil:
		return info, status.Error(codes.Internal, err.Error())
	}
	return info, nil
}

// finish reports a battle result to the current player.
func (s *pvpService) finish(ctx context.Context, token string, loseDeclaration bool, botResult battle.Result) (battle.FinishInfo, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return battle.FinishInfo{}, err
	}
	info, err := s.hub.Finish(current.ID, token, loseDeclaration, botResult)
	switch {
	case errors.Is(err, battle.ErrUnknownToken):
		return info, status.Error(codes.NotFound, err.Error())
	case errors.Is(err, battle.ErrNotFinished):
		return info, status.Error(codes.FailedPrecondition, err.Error())
	case err != nil:
		return info, status.Error(codes.Internal, err.Error())
	}
	return info, nil
}

func matchingStatus(value battle.MatchStatus) pvppb.MatchingStatus {
	return pvppb.MatchingStatus(value)
}

// useRentalDeck counts a rental deck use, as solo battles do.
func (s *pvpService) useRentalDeck(ctx context.Context, self battle.Player) (int64, error) {
	if self.Deck.RentalDeckID == "" {
		return 0, nil
	}
	used, err := s.players.UseRentalDeck(ctx, self.PlayerID, self.Deck.RentalDeckID)
	if err != nil {
		// Version 2 rental decks have no use limit.
		return 0, nil
	}
	if err := s.players.AddAction(ctx, self.PlayerID, player.ActionRentalDeckUse, self.Deck.RentalDeckID, 1, true); err != nil {
		return 0, status.Error(codes.Internal, "cannot record rental deck action")
	}
	return used, nil
}

// settle records a finished battle once per player and reports whether it
// was new, so a repeated FinishBattle never grants its rewards twice.
func (s *pvpService) settle(ctx context.Context, info battle.FinishInfo) (bool, error) {
	if info.BattleID == "" {
		return false, nil
	}
	opponent := info.Opponent.Nickname
	opponentID := info.Opponent.PlayerID
	if info.Bot != nil {
		opponentID = info.Bot.DeckID
		if data, err := s.players.PvpData(); err == nil {
			opponent = data.BotDecks[info.Bot.DeckID].Name
		}
	}
	added, err := s.players.AddPvpRecord(ctx, store.PvpRecord{PlayerID: info.Self.PlayerID, Mode: info.Mode.String(), BattleID: info.BattleID, OpponentID: opponentID, OpponentName: opponent, Result: int32(info.Result)})
	if err != nil {
		return false, status.Error(codes.Internal, "cannot record the battle")
	}
	if added && info.Result == battle.ResultWin {
		key := player.ActionPVPWon
		if info.Mode == battle.ModeRank {
			key = player.ActionPVPRankWon
		}
		if err := s.players.AddAction(ctx, info.Self.PlayerID, key, "", 1, true); err != nil {
			return false, status.Error(codes.Internal, "cannot record PvP win")
		}
	}
	return added, nil
}

// acquisition returns the player's resources after a battle.
func (s *pvpService) acquisition(ctx context.Context, playerID string) (*itemacquisition.ItemAcquisitionResult, error) {
	profile, err := s.players.Profile(ctx, playerID)
	if err != nil {
		return nil, status.Error(codes.Internal, "local profile unavailable")
	}
	return emptyItemAcquisitionResult(profile), nil
}

// records returns a player's recent battles of a mode for the history lists.
func (s *pvpService) records(ctx context.Context, mode battle.Mode) ([]*pvppb.PvpBattleRecord, error) {
	current, err := currentPlayer(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.players.PvpRecords(ctx, current.ID, mode.String(), 30)
	if err != nil {
		return nil, status.Error(codes.Internal, "cannot list versus battles")
	}
	result := make([]*pvppb.PvpBattleRecord, 0, len(stored))
	for _, record := range stored {
		result = append(result, &pvppb.PvpBattleRecord{
			BattleId:         record.BattleID,
			Result:           pvppb.PvPResult(record.Result),
			BattleFinishedAt: timestamppb.New(record.FinishedAt),
			Self:             &pvppb.BattleRecordPlayerInfo{PlayerName: current.DisplayName},
			Opponent:         &pvppb.BattleRecordPlayerInfo{PlayerName: record.OpponentName},
		})
	}
	return result, nil
}

// opponentDeck is shown on the result screen.
func (s *pvpService) opponentDeck(ctx context.Context, opponent battle.Player) *deckpb.Deck {
	if opponent.PlayerID == "" || len(opponent.Deck.Cards) == 0 {
		return nil
	}
	lang := language.Language(0)
	if profile, err := s.players.Profile(ctx, opponent.PlayerID); err == nil {
		lang = languageForProfile(profile)
	}
	deck := store.Deck{ID: opponent.Deck.MyDeckID, Cards: map[string]int64{}, EnergyTypes: opponent.Deck.Energies, ShieldID: opponent.Deck.ShieldID, PlayMatID: opponent.Deck.PlayMatID, CoinSkinID: opponent.Deck.CoinID, MainCards: map[string]int32{}}
	for _, card := range opponent.Deck.Cards {
		deck.Cards[card]++
	}
	return protoDeck(deck, s.players.Catalog(), lang)
}

func registerPvpServers(server grpc.ServiceRegistrar, service *pvpService) {
	api.RegisterPvpCasualServer(server, pvpCasualServer{rules: newPrivateMatchRules(), pvp: service})
	api.RegisterPvpRankServer(server, pvpRankServer{pvp: service})
	api.RegisterPvpEventServer(server, pvpEventServer{pvp: service})
}
