package wonderpick

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/packlab"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testfixture"
)

func at(when time.Time) []any {
	raw := make([]byte, 4)
	binary.BigEndian.PutUint32(raw, uint32(when.Unix()))
	return []any{map[string]any{"$data": hex.EncodeToString(raw), "$ext": -1}}
}

// feedTables describes an event that ended yesterday, as imported data does
// once it is older than the last event it knows.
func feedTables() map[string]any {
	now := time.Now()
	return map[string]any{
		"Schedule.json": []any{
			map[string]any{"ScheduleID": "OPEN", "OpenAt": at(now.Add(-time.Hour)), "CloseAt": at(now), "IsNoClose": true},
			map[string]any{"ScheduleID": "OLD", "OpenAt": at(now.Add(-90 * 24 * time.Hour)), "CloseAt": at(now.Add(-80 * 24 * time.Hour))},
			map[string]any{"ScheduleID": "LAST", "OpenAt": at(now.Add(-9 * 24 * time.Hour)), "CloseAt": at(now.Add(-24 * time.Hour))},
		},
		"FeedStaminaConsumption.json": []any{map[string]any{"Rarity": 100, "ChallengeNum": 1, "ConsumptionAmount": 2}},
		"FeedPlayerPackSetting.json":  []any{map[string]any{"PackID": "PACK_A", "PackSharing": 3, "ScheduleID": "OPEN"}, map[string]any{"PackID": "PACK_B", "PackSharing": 2, "ScheduleID": "OPEN"}},
		"FeedSubstitutionItem.json":   []any{map[string]any{"SubstitutionItemID": "HOURGLASS", "ItemType": 5, "ItemID": "CHALLENGE_CHARGER_110030", "ItemAmount": 1}},
		"FeedSharedFreePack.json": []any{
			map[string]any{"FreeFeedDurationMinute": 60, "ProbabilityWeight": 1, "ScheduleID": "OLD", "PokemonCardIDs": []string{"PK_10_000050_00"}, "SubstitutionItemIDs": []string{"HOURGLASS", "HOURGLASS", "HOURGLASS", "HOURGLASS"}},
			map[string]any{"FreeFeedDurationMinute": 60, "ProbabilityWeight": 1, "ScheduleID": "LAST", "PokemonCardIDs": []string{"PK_10_000010_00"}, "SubstitutionItemIDs": []string{"HOURGLASS", "HOURGLASS", "HOURGLASS", "HOURGLASS"}},
		},
		"FeedSharedNPCPack.json": []any{map[string]any{"LuckyFeedDurationMinute": 30, "ProbabilityWeight": 1, "ScheduleID": "LAST", "PokemonCardIDs": []string{"PK_10_000010_00", "PK_10_000010_00", "PK_10_000010_00", "PK_10_000010_00", "PK_10_000020_00"}, "RequiredChallengePower": 1, "UseRequiredChallengePower": true}},
	}
}

func newEngine(t *testing.T, tables map[string]any) (*Engine, *player.Manager, store.Player) {
	t.Helper()
	root := testfixture.MasterData(t)
	for name, rows := range tables {
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, locale := range []string{"fr_FR", "en_US"} {
			if err := os.WriteFile(filepath.Join(root, locale, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return openEngine(t, root)
}

func openEngine(t *testing.T, root string) (*Engine, *player.Manager, store.Player) {
	t.Helper()
	ctx := context.Background()
	master, err := catalog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	viewer, err := state.CreatePlayer(ctx, "Viewer", 1, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	players := player.New(state, master)
	return New(state, master, players, packlab.New(state, master)), players, viewer
}

func certain(t *testing.T, engine *Engine) {
	t.Helper()
	if err := engine.SaveSettings(context.Background(), store.WonderPickSettings{SimulatedPlayers: true, RarePerMil: 1000, BonusPerMil: 1000}); err != nil {
		t.Fatal(err)
	}
}

// live returns the picks that have not ended.
func live(timeline Timeline) []store.WonderPick {
	var result []store.WonderPick
	for _, pick := range timeline.Picks {
		if !timeline.Expired(pick) {
			result = append(result, pick)
		}
	}
	return result
}

func byKind(timeline Timeline) map[string][]store.WonderPick {
	result := map[string][]store.WonderPick{}
	for _, pick := range live(timeline) {
		result[pick.Kind] = append(result[pick.Kind], pick)
	}
	return result
}

func TestTimelineFillsTheListAndKeepsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, _, viewer := newEngine(t, feedTables())
	certain(t, engine)
	first, err := engine.Timeline(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	kinds := byKind(first)
	if len(live(first)) != 12 || len(first.Picks) != 16 || len(kinds[store.WonderRare]) != 1 || len(kinds[store.WonderBonus]) != 1 {
		t.Fatalf("%d picks, %d rare, %d bonus", len(first.Picks), len(kinds[store.WonderRare]), len(kinds[store.WonderBonus]))
	}
	for _, pick := range kinds[store.WonderPlayer] {
		if len(pick.Elements) != Elements || pick.Cost != 2 || pick.PackID != "PACK_A" || pick.OwnerName == "" || pick.OwnerIcon == "" {
			t.Fatalf("simulated pick = %+v", pick)
		}
		if left := pick.EndsAt.Sub(pick.CreatedAt); left < renewPeriod || left > store.FeedLifetime || left%renewPeriod != 0 {
			t.Fatalf("simulated pick lasts %s", left)
		}
	}
	bonus := kinds[store.WonderBonus][0]
	if bonus.Cost != 0 || bonus.Elements[0].CardID != "PK_10_000010_00" || bonus.Elements[1].Item == nil {
		t.Fatalf("bonus pick = %+v", bonus)
	}
	if rare := kinds[store.WonderRare][0]; rare.Cost != 1 {
		t.Fatalf("rare pick costs %d", rare.Cost)
	}
	second, err := engine.Timeline(ctx, viewer.ID)
	if err != nil || len(second.Picks) != len(first.Picks) || second.Picks[0].ID != first.Picks[0].ID {
		t.Fatalf("the list changed before its renewal: err=%v", err)
	}
	if name, _, err := engine.Owner(ctx, viewer.ID, kinds[store.WonderPlayer][0].OwnerID); err != nil || name == "" {
		t.Fatalf("simulated owner %q err=%v", name, err)
	}
	if err := engine.Renew(ctx, viewer.ID); err != nil {
		t.Fatal(err)
	}
	if third, err := engine.Timeline(ctx, viewer.ID); err != nil || len(live(third)) != 12 || third.Picks[0].ID == first.Picks[0].ID {
		t.Fatalf("the list was not renewed: err=%v", err)
	}
}

func TestPickGivesCardOrItem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, players, viewer := newEngine(t, feedTables())
	certain(t, engine)
	timeline, err := engine.Timeline(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	kinds := byKind(timeline)
	bonus := kinds[store.WonderBonus][0]
	if err := engine.Force(ctx, viewer.ID, bonus.ID, 3); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Pick(ctx, viewer.ID, bonus.ID, "tx-bonus", Restore{})
	if err != nil || result.Won.Item == nil || result.Experience != 0 || result.Power.Power != store.ChallengePowerLimit {
		t.Fatalf("bonus result=%+v err=%v", result, err)
	}
	normal := kinds[store.WonderPlayer][0]
	if result, err = engine.Pick(ctx, viewer.ID, normal.ID, "tx-card", Restore{}); err != nil || result.Won.CardID == "" || result.Experience != 30 || result.Power.Power != store.ChallengePowerLimit-2 {
		t.Fatalf("card result=%+v err=%v", result, err)
	}
	profile, err := players.Profile(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	hourglasses := int64(0)
	for _, item := range profile.Items {
		if item.Definition.ID == "CHALLENGE_CHARGER_110030" {
			hourglasses = item.Quantity
		}
	}
	if len(profile.Cards) != 1 || hourglasses != 1 {
		t.Fatalf("cards=%+v hourglasses=%d", profile.Cards, hourglasses)
	}
	if timeline, err = engine.Timeline(ctx, viewer.ID); err != nil || len(live(timeline)) != 12 {
		t.Fatalf("used picks must stay until they end: %d err=%v", len(timeline.Picks), err)
	}
}

func TestFreePicksCostNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, _, viewer := newEngine(t, feedTables())
	if err := engine.SaveSettings(ctx, store.WonderPickSettings{SimulatedPlayers: true, FreePicks: true}); err != nil {
		t.Fatal(err)
	}
	timeline, err := engine.Timeline(ctx, viewer.ID)
	if err != nil || timeline.Picks[0].Cost != 0 {
		t.Fatalf("timeline err=%v", err)
	}
	result, err := engine.Pick(ctx, viewer.ID, timeline.Picks[0].ID, "tx", Restore{})
	if err != nil || result.Power.Power != store.ChallengePowerLimit || result.Experience != 30 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := engine.SaveSettings(ctx, store.WonderPickSettings{}); err != nil {
		t.Fatal(err)
	}
	if timeline, err = engine.Timeline(ctx, viewer.ID); err != nil || len(timeline.Picks) != 1 {
		t.Fatalf("without simulated players: %d picks err=%v", len(timeline.Picks), err)
	}
	if err := engine.SaveSettings(ctx, store.WonderPickSettings{SimulatedPlayers: true}); err != nil {
		t.Fatal(err)
	}
	if timeline, err = engine.Timeline(ctx, viewer.ID); err != nil || len(live(timeline)) != 12 {
		t.Fatalf("simulated players back: %d picks err=%v", len(timeline.Picks), err)
	}
	if err := engine.SaveSettings(ctx, store.WonderPickSettings{RarePerMil: 1001}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("chance above 100%%: %v", err)
	}
}

func TestComposedPickTakesASimulatedPlace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, _, viewer := newEngine(t, feedTables())
	if _, err := engine.Timeline(ctx, viewer.ID); err != nil {
		t.Fatal(err)
	}
	cards := []string{"PK_10_000050_00", "PK_10_000020_00", "PK_10_000010_00", "PK_10_000040_00", "PK_10_000030_00"}
	preview, err := engine.Preview(ctx, Composition{Cards: cards[:3], Forced: 2, Owner: "Kota"})
	if err != nil {
		t.Fatal(err)
	}
	if pick := preview.Picks[0]; pick.OwnerName != "Kota" || pick.PackID == "" || pick.Forced != 0 || pick.Picked != -1 || pick.Cost < 1 || len(pick.Elements) != 3 || preview.Expired(pick) {
		t.Fatalf("preview = %+v", pick)
	}
	if first := preview.Picks[0]; first.OwnerIcon == "" {
		t.Fatal("the player has no icon")
	} else if again, err := engine.Preview(ctx, Composition{Forced: -1, Owner: "Kota", OwnerIcon: first.OwnerIcon}); err != nil || again.Picks[0].Kind != store.WonderPlayer || again.Picks[0].OwnerIcon != first.OwnerIcon {
		t.Fatalf("preview without cards = %+v, %v", again, err)
	}
	for _, input := range []Composition{{Forced: 0}, {Forced: -1, OwnerIcon: "NOPE"}, {Cards: cards[:2], Forced: 2}, {Cards: cards[:1], Forced: -1, Owner: "a nickname too long"}} {
		if _, err := engine.Preview(ctx, input); !errors.Is(err, ErrInvalid) {
			t.Errorf("preview of %+v: %v", input, err)
		}
	}
	if err := engine.Compose(ctx, viewer.ID, Composition{Cards: cards, Forced: 2, Minutes: 60, Owner: "Kota"}); err != nil {
		t.Fatal(err)
	}
	timeline, err := engine.Timeline(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, pick := range timeline.Picks {
		if pick.Source == store.WonderFromAdmin {
			found = true
			if pick.PackID == "" || pick.OwnerName != "Kota" || pick.Forced != 0 || pick.Elements[0].CardID != cards[2] {
				t.Fatalf("composed pick = %+v", pick)
			}
			if result, err := engine.Pick(ctx, viewer.ID, pick.ID, "tx", Restore{}); err != nil || result.Won.CardID != cards[2] {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		}
	}
	if !found || len(live(timeline)) > 12 {
		t.Fatalf("composed pick listed=%v among %d", found, len(timeline.Picks))
	}
	for _, input := range []Composition{{Cards: cards[:4], Forced: -1, Minutes: 60}, {Cards: cards, Forced: 5, Minutes: 60}, {Cards: cards, Forced: -1}, {Cards: append([]string{"NOPE"}, cards[1:]...), Forced: -1, Minutes: 60}} {
		if err := engine.Compose(ctx, viewer.ID, input); !errors.Is(err, ErrInvalid) {
			t.Errorf("composition %+v: %v", input, err)
		}
	}
}

func TestExpiredPicksCanBeRestored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, _, viewer := newEngine(t, feedTables())
	timeline, err := engine.Timeline(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	var expired []store.WonderPick
	for _, pick := range timeline.Picks {
		if timeline.Expired(pick) {
			expired = append(expired, pick)
		}
	}
	if len(expired) != 4 {
		t.Fatalf("%d expired picks", len(expired))
	}
	if _, err := engine.Pick(ctx, viewer.ID, expired[0].ID, "tx", Restore{}); !errors.Is(err, store.ErrWonderPickExpired) {
		t.Fatalf("expired pick used without restoring it: %v", err)
	}
	// Nothing to pay the restoration with.
	if _, err := engine.Pick(ctx, viewer.ID, expired[3].ID, "tx-gold", Restore{PokeGold: 7}); !errors.Is(err, store.ErrInsufficientInventory) {
		t.Fatalf("restored without Poké Gold: %v", err)
	}
}

func TestFriendPicks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, players, viewer := newEngine(t, feedTables())
	friend, err := engine.state.CreatePlayer(ctx, "Buddy", 1, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := players.SendFriendRequests(ctx, friend.ID, []string{viewer.ID}); err != nil {
		t.Fatal(err)
	}
	if err := players.ApproveFriendRequest(ctx, viewer.ID, friend.ID); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for range 10 {
		if err := engine.Renew(ctx, viewer.ID); err != nil {
			t.Fatal(err)
		}
		timeline, err := engine.Timeline(ctx, viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		friends := 0
		for _, pick := range live(timeline) {
			if pick.Friend {
				friends++
				if pick.OwnerID != friend.ID || pick.OwnerName != "Buddy" {
					t.Fatalf("friend pick = %+v", pick)
				}
			}
		}
		if friends > 4 || len(live(timeline)) != 12 {
			t.Fatalf("%d friend picks among %d", friends, len(live(timeline)))
		}
		seen += friends
	}
	if seen == 0 {
		t.Fatal("friends never share a pick")
	}
	data, err := engine.catalog.WonderPicks()
	if err != nil || !data.FriendsOnly("PACK_B") || data.FriendsOnly("PACK_A") {
		t.Fatalf("sharing rules err=%v", err)
	}
}

// Data imported before the Wonder Pick tables existed still works.
func TestTimelineWithoutFeedTables(t *testing.T) {
	t.Parallel()
	engine, _, viewer := newEngine(t, nil)
	timeline, err := engine.Timeline(context.Background(), viewer.ID)
	if err != nil || len(live(timeline)) != 12 {
		t.Fatalf("%d picks err=%v", len(timeline.Picks), err)
	}
}

// TestTimelineFromLocalGeneration draws lists from an imported generation; set
// PTCGP_MASTER_DIR to its master/output directory.
func TestTimelineFromLocalGeneration(t *testing.T) {
	root := os.Getenv("PTCGP_MASTER_DIR")
	if root == "" {
		t.Skip("PTCGP_MASTER_DIR not set")
	}
	ctx := context.Background()
	engine, _, viewer := openEngine(t, root)
	certain(t, engine)
	costs, packs := map[int64]int{}, map[string]int{}
	started := time.Now()
	for range 20 {
		timeline, err := engine.Timeline(ctx, viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		kinds := byKind(timeline)
		if len(timeline.Picks) != 16 || len(kinds[store.WonderRare]) != 1 || len(kinds[store.WonderBonus]) != 1 {
			t.Fatalf("%d picks, %d rare, %d bonus", len(timeline.Picks), len(kinds[store.WonderRare]), len(kinds[store.WonderBonus]))
		}
		for _, pick := range timeline.Picks {
			if len(pick.Elements) != Elements {
				t.Fatalf("pick = %+v", pick)
			}
			costs[pick.Cost]++
			packs[pick.PackID]++
		}
		if err := engine.Renew(ctx, viewer.ID); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("20 lists in %s, costs %v, packs %v", time.Since(started), costs, packs)
}

// Special packs are sold for tickets only: their cards still make a player's
// pick, not a rare one.
func TestComposedPickKnowsPacksSoldForTickets(t *testing.T) {
	t.Parallel()
	for _, special := range []bool{true, false} {
		tables := feedTables()
		tables["PackShopProduct.json"] = []any{}
		if special {
			tables["SpecialPackShopProduct.json"] = []any{map[string]any{"SpecialPackShopProductID": "SP1", "PackID": "PACK_A", "SpecialTicketItemID": "SPPACK_CHARGER_170010", "RequiredTicketAmount": 12}}
		}
		engine, _, _ := newEngine(t, tables)
		preview, err := engine.Preview(context.Background(), Composition{Cards: []string{"PK_10_000010_00"}, Forced: -1})
		if err != nil {
			t.Fatal(err)
		}
		pick := preview.Picks[0]
		if special && (pick.Kind != store.WonderPlayer || pick.PackID != "PACK_A" || pick.OwnerName == "") || !special && pick.Kind != store.WonderRare {
			t.Fatalf("sold for tickets=%v: %+v", special, pick)
		}
	}
}
