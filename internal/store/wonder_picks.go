package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Kinds and sources of Wonder Picks.
const (
	WonderPlayer = "player" // a pack opened by another player
	WonderRare   = "rare"   // a rare pick (the game's "lucky" feed)
	WonderBonus  = "bonus"  // a bonus pick (the game's "free" feed)

	WonderFromAccount   = "account"   // shared by another local account
	WonderFromSimulated = "simulated" // drawn by the server
	WonderFromAdmin     = "custom"    // composed in the application
)

// ErrWonderPickExpired reports a pick that ended and was not restored.
var ErrWonderPickExpired = errors.New("wonder pick has expired")

// WonderElement is one of the choices of a pick: a card or an item.
type WonderElement struct {
	CardID      string               `json:"cardId,omitempty"`
	ExpansionID string               `json:"expansionId,omitempty"`
	Item        *ShopInventoryChange `json:"item,omitempty"`
}

// WonderPick is one entry of a player's Wonder Pick list. Forced is the
// element that will be won and Picked the one that was, or -1.
type WonderPick struct {
	ID, PlayerID, Kind, Source    string
	EntryID, PackID               string
	OwnerID, OwnerName, OwnerIcon string
	Cost                          int64
	Elements                      []WonderElement
	Forced, Picked                int
	Snooping                      bool
	// Friend tells the owner is a friend of the player. It is not stored.
	Friend            bool
	CreatedAt, EndsAt time.Time
	snoopCost         sql.NullInt64
}

// WonderPickSettings applies to every local account.
type WonderPickSettings struct {
	SimulatedPlayers bool  `json:"simulatedPlayers"`
	RarePerMil       int64 `json:"rarePerMil"`
	BonusPerMil      int64 `json:"bonusPerMil"`
	// FreePicks makes every pick cost no stamina.
	FreePicks bool `json:"freePicks"`
}

// SharedPack is a pack another local account shared.
type SharedPack struct {
	EntryID, OwnerID, PackID string
	CreatedAt                time.Time
}

// Now is the time the store dates its entries with.
func (s *Store) Now() time.Time { return s.now().UTC() }

// WonderPickSettings returns the saved settings, if any.
func (s *Store) WonderPickSettings(ctx context.Context) (WonderPickSettings, bool, error) {
	var value WonderPickSettings
	err := s.db.QueryRowContext(ctx, `SELECT simulated_players,rare_per_mil,bonus_per_mil,free_picks FROM wonder_pick_settings WHERE singleton=1`).Scan(&value.SimulatedPlayers, &value.RarePerMil, &value.BonusPerMil, &value.FreePicks)
	if errors.Is(err, sql.ErrNoRows) {
		return WonderPickSettings{}, false, nil
	}
	return value, err == nil, err
}

// SaveWonderPickSettings replaces the settings. Turning simulated players off
// also removes their picks that nobody used; turning them on again renews every
// list the next time it is opened.
func (s *Store) SaveWonderPickSettings(ctx context.Context, value WonderPickSettings) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if value.SimulatedPlayers {
		if _, err := tx.ExecContext(ctx, `DELETE FROM wonder_pick_renewals WHERE EXISTS(SELECT 1 FROM wonder_pick_settings WHERE simulated_players=0)`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO wonder_pick_settings(singleton,simulated_players,rare_per_mil,bonus_per_mil,free_picks) VALUES(1,?,?,?,?) ON CONFLICT(singleton) DO UPDATE SET simulated_players=excluded.simulated_players,rare_per_mil=excluded.rare_per_mil,bonus_per_mil=excluded.bonus_per_mil,free_picks=excluded.free_picks`, value.SimulatedPlayers, value.RarePerMil, value.BonusPerMil, value.FreePicks); err != nil {
		return err
	}
	if !value.SimulatedPlayers {
		if _, err := tx.ExecContext(ctx, `DELETE FROM wonder_picks WHERE source=? AND kind=? AND picked_index IS NULL AND snoop_cost IS NULL`, WonderFromSimulated, WonderPlayer); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const wonderColumns = `pick_id,player_id,kind,source,COALESCE(entry_id,''),pack_id,owner_id,owner_name,owner_icon,cost,elements,COALESCE(forced_index,-1),COALESCE(picked_index,-1),snoop_cost,created_at,ends_at`

func scanWonderPick(row interface{ Scan(...any) error }) (WonderPick, error) {
	var value WonderPick
	var elements string
	var created, ends int64
	if err := row.Scan(&value.ID, &value.PlayerID, &value.Kind, &value.Source, &value.EntryID, &value.PackID, &value.OwnerID, &value.OwnerName, &value.OwnerIcon, &value.Cost, &elements, &value.Forced, &value.Picked, &value.snoopCost, &created, &ends); err != nil {
		return WonderPick{}, err
	}
	value.Snooping = value.snoopCost.Valid
	value.CreatedAt, value.EndsAt = time.Unix(created, 0).UTC(), time.Unix(ends, 0).UTC()
	if err := json.Unmarshal([]byte(elements), &value.Elements); err != nil {
		return WonderPick{}, fmt.Errorf("decode wonder pick %q: %w", value.ID, err)
	}
	return value, nil
}

// WonderPicks returns the visible picks of a player ending after since, the
// longest-lasting first.
func (s *Store) WonderPicks(ctx context.Context, playerID string, since time.Time) ([]WonderPick, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+wonderColumns+` FROM wonder_picks WHERE player_id=? AND hidden=0 AND ends_at>? ORDER BY ends_at DESC,created_at DESC,pick_id`, playerID, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []WonderPick
	for rows.Next() {
		value, err := scanWonderPick(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

// WonderPickOwner returns the simulated player who shared a pick with a player.
func (s *Store) WonderPickOwner(ctx context.Context, playerID, ownerID string) (name, icon string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT owner_name,owner_icon FROM wonder_picks WHERE player_id=? AND owner_id=? AND source<>? LIMIT 1`, playerID, ownerID, WonderFromAccount).Scan(&name, &icon)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, icon, err
}

// UnlistedSharedPacks returns the packs the other local accounts shared
// recently that are not yet in the player's list, latest first.
func (s *Store) UnlistedSharedPacks(ctx context.Context, playerID string) ([]SharedPack, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.entry_id,f.player_id,o.pack_id,f.created_at FROM feed_entries f JOIN pack_openings o ON o.opening_id=f.opening_id WHERE f.player_id<>? AND f.created_at>? AND NOT EXISTS(SELECT 1 FROM wonder_picks w WHERE w.player_id=? AND w.entry_id=f.entry_id) ORDER BY f.created_at DESC,f.entry_id`, playerID, s.Now().Add(-FeedLifetime).Unix(), playerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []SharedPack
	for rows.Next() {
		var value SharedPack
		var created int64
		if err := rows.Scan(&value.EntryID, &value.OwnerID, &value.PackID, &created); err != nil {
			return nil, err
		}
		value.CreatedAt = time.Unix(created, 0).UTC()
		result = append(result, value)
	}
	return result, rows.Err()
}

// SharedPackCards returns the cards of a shared pack.
func (s *Store) SharedPackCards(ctx context.Context, entryID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.card_id FROM pack_opening_cards c JOIN feed_entries f ON f.opening_id=c.opening_id WHERE f.entry_id=? AND c.pack_index=0 ORDER BY c.slot_index`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var cardID string
		if err := rows.Scan(&cardID); err != nil {
			return nil, err
		}
		result = append(result, cardID)
	}
	return result, rows.Err()
}

// WonderPicksRenewedAt returns when the player's list was last renewed.
func (s *Store) WonderPicksRenewedAt(ctx context.Context, playerID string) (time.Time, error) {
	var renewed int64
	err := s.db.QueryRowContext(ctx, `SELECT renewed_at FROM wonder_pick_renewals WHERE player_id=?`, playerID).Scan(&renewed)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return time.Unix(renewed, 0).UTC(), err
}

// AddWonderPicks adds picks to a player's list.
func (s *Store) AddWonderPicks(ctx context.Context, playerID string, picks []WonderPick) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertWonderPicks(ctx, tx, playerID, picks); err != nil {
		return err
	}
	return tx.Commit()
}

// RenewWonderPicks adds the picks of a renewal and forgets those that ended
// before expired. previous is the renewal the picks were prepared after: when
// another request renewed the list meanwhile, nothing changes.
func (s *Store) RenewWonderPicks(ctx context.Context, playerID string, previous, expired time.Time, picks []WonderPick) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.Now().Unix()
	var result sql.Result
	if previous.IsZero() {
		result, err = tx.ExecContext(ctx, `INSERT INTO wonder_pick_renewals(player_id,renewed_at) VALUES(?,?) ON CONFLICT(player_id) DO NOTHING`, playerID, now)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE wonder_pick_renewals SET renewed_at=? WHERE player_id=? AND renewed_at=?`, now, playerID, previous.Unix())
	}
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM wonder_picks WHERE player_id=? AND ends_at<=?`, playerID, expired.Unix()); err != nil {
		return err
	}
	if err := insertWonderPicks(ctx, tx, playerID, picks); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearSimulatedWonderPicks removes the unused picks drawn by the server and
// lets the next request renew the list at once.
func (s *Store) ClearSimulatedWonderPicks(ctx context.Context, playerID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM wonder_picks WHERE player_id=? AND source=? AND picked_index IS NULL AND snoop_cost IS NULL`, playerID, WonderFromSimulated); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM wonder_pick_renewals WHERE player_id=?`, playerID); err != nil {
		return err
	}
	return tx.Commit()
}

func insertWonderPicks(ctx context.Context, tx *sql.Tx, playerID string, picks []WonderPick) error {
	for _, pick := range picks {
		if pick.ID == "" {
			id, err := randomUUID()
			if err != nil {
				return err
			}
			pick.ID = id
		}
		elements, err := json.Marshal(pick.Elements)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO wonder_picks(pick_id,player_id,kind,source,entry_id,pack_id,owner_id,owner_name,owner_icon,cost,elements,forced_index,created_at,ends_at) VALUES(?,?,?,?,NULLIF(?,''),?,?,?,?,?,?,NULLIF(?,-1),?,?) ON CONFLICT(player_id,entry_id) DO NOTHING`,
			pick.ID, playerID, pick.Kind, pick.Source, pick.EntryID, pick.PackID, pick.OwnerID, pick.OwnerName, pick.OwnerIcon, pick.Cost, string(elements), pick.Forced, pick.CreatedAt.Unix(), pick.EndsAt.Unix()); err != nil {
			return fmt.Errorf("add wonder pick: %w", err)
		}
	}
	return nil
}

// ForceWonderPick chooses the element a pick will give, or -1 for chance.
func (s *Store) ForceWonderPick(ctx context.Context, playerID, pickID string, index int) error {
	return s.changeUnusedWonderPick(ctx, `UPDATE wonder_picks SET forced_index=NULLIF(?,-1) WHERE player_id=? AND pick_id=? AND picked_index IS NULL AND hidden=0`, index, playerID, pickID)
}

// HideWonderPick takes a pick out of a player's list.
func (s *Store) HideWonderPick(ctx context.Context, playerID, pickID string) error {
	return s.changeUnusedWonderPick(ctx, `UPDATE wonder_picks SET hidden=1,snoop_cost=NULL WHERE player_id=? AND pick_id=? AND picked_index IS NULL AND hidden=0`, playerID, pickID)
}

func (s *Store) changeUnusedWonderPick(ctx context.Context, query string, args ...any) error {
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return ErrNotFound
	}
	return nil
}

func wonderPickTx(ctx context.Context, tx *sql.Tx, playerID, pickID string) (WonderPick, error) {
	pick, err := scanWonderPick(tx.QueryRowContext(ctx, `SELECT `+wonderColumns+` FROM wonder_picks WHERE player_id=? AND pick_id=? AND hidden=0`, playerID, pickID))
	if errors.Is(err, sql.ErrNoRows) {
		return WonderPick{}, fmt.Errorf("%w: wonder pick", ErrNotFound)
	}
	return pick, err
}

func spendChallengePowerTx(ctx context.Context, tx *sql.Tx, playerID string, state *ChallengeState, cost int64, now time.Time) error {
	if state.Power < cost {
		return fmt.Errorf("%w: challenge power", ErrInsufficientInventory)
	}
	if state.Power >= ChallengePowerLimit && cost > 0 {
		// Recharging starts when the stamina leaves its limit.
		state.UpdatedAt = now
	}
	state.Power -= cost
	_, err := tx.ExecContext(ctx, `UPDATE player_challenge_state SET power=?,power_updated_at=? WHERE player_id=?`, state.Power, state.UpdatedAt.Unix(), playerID)
	return err
}

// WonderCommit is the use of a pick. Index is the element won by chance, used
// when no element was forced. Restore is what an expired pick costs to restore.
type WonderCommit struct {
	PlayerID, PickID, TransactionID string
	Index                           int
	Cost, Experience                int64
	Restore                         *ShopInventoryChange
}

// SnoopWonderPick reserves the stamina of a pick until it is used.
func (s *Store) SnoopWonderPick(ctx context.Context, input WonderCommit) (ChallengeState, error) {
	if _, err := s.ChallengeState(ctx, input.PlayerID); err != nil {
		return ChallengeState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChallengeState{}, err
	}
	defer tx.Rollback()
	now := s.Now()
	state, err := challengeStateTx(ctx, tx, input.PlayerID, now)
	if err != nil {
		return ChallengeState{}, err
	}
	pick, err := wonderPickTx(ctx, tx, input.PlayerID, input.PickID)
	if err != nil {
		return ChallengeState{}, err
	}
	if pick.Snooping {
		return state, nil
	}
	if pick.Picked >= 0 {
		return ChallengeState{}, fmt.Errorf("%w: wonder pick already used", ErrRuleViolation)
	}
	var other int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM wonder_picks WHERE player_id=? AND snoop_cost IS NOT NULL AND hidden=0`, input.PlayerID).Scan(&other); err != nil {
		return ChallengeState{}, err
	}
	if other != 0 {
		return ChallengeState{}, fmt.Errorf("%w: another wonder pick is open", ErrRuleViolation)
	}
	if err := restoreWonderPickTx(ctx, tx, input, pick, now); err != nil {
		return ChallengeState{}, err
	}
	if err := spendChallengePowerTx(ctx, tx, input.PlayerID, &state, input.Cost, now); err != nil {
		return ChallengeState{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wonder_picks SET snoop_cost=? WHERE pick_id=?`, input.Cost, pick.ID); err != nil {
		return ChallengeState{}, err
	}
	return state, tx.Commit()
}

// restoreWonderPickTx charges the restoration of an expired pick.
func restoreWonderPickTx(ctx context.Context, tx *sql.Tx, input WonderCommit, pick WonderPick, now time.Time) error {
	if now.Before(pick.EndsAt) {
		return nil
	}
	if input.Restore == nil {
		return ErrWonderPickExpired
	}
	return changeShopInventory(ctx, tx, input.PlayerID, *input.Restore, -1, now.Unix())
}

// CommitWonderPick uses a pick once: it spends the stamina and grants the won
// element. A repeated request returns the first result with replay set.
func (s *Store) CommitWonderPick(ctx context.Context, input WonderCommit) (pick WonderPick, state ChallengeState, replay bool, err error) {
	fail := func(err error) (WonderPick, ChallengeState, bool, error) {
		return WonderPick{}, ChallengeState{}, false, err
	}
	if input.TransactionID == "" {
		return fail(fmt.Errorf("%w: wonder pick transaction is required", ErrRuleViolation))
	}
	if _, err := s.ChallengeState(ctx, input.PlayerID); err != nil {
		return fail(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	now := s.Now()
	if state, err = challengeStateTx(ctx, tx, input.PlayerID, now); err != nil {
		return fail(err)
	}
	if pick, err = wonderPickTx(ctx, tx, input.PlayerID, input.PickID); err != nil {
		return fail(err)
	}
	if pick.Picked >= 0 {
		return pick, state, true, nil
	}
	index := input.Index
	if pick.Forced >= 0 {
		index = pick.Forced
	}
	if index < 0 || index >= len(pick.Elements) {
		return fail(fmt.Errorf("%w: invalid wonder pick element %d", ErrRuleViolation, index))
	}
	// A snooped pick was restored and paid for when it was opened.
	if !pick.Snooping {
		if err := restoreWonderPickTx(ctx, tx, input, pick, now); err != nil {
			return fail(err)
		}
		if err := spendChallengePowerTx(ctx, tx, input.PlayerID, &state, input.Cost, now); err != nil {
			return fail(err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wonder_picks SET picked_index=?,transaction_id=?,snoop_cost=NULL WHERE pick_id=?`, index, input.TransactionID, pick.ID); err != nil {
		return fail(err)
	}
	pick.Picked, pick.Snooping = index, false
	grant := ShopInventoryChange{Kind: "card", ID: pick.Elements[index].CardID, Amount: 1}
	if item := pick.Elements[index].Item; item != nil {
		grant = *item
	}
	for _, change := range []ShopInventoryChange{grant, {Kind: "exp", Amount: input.Experience}} {
		if err := changeShopInventory(ctx, tx, input.PlayerID, change, 1, now.Unix()); err != nil {
			return fail(err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now.Unix(), input.PlayerID); err != nil {
		return fail(err)
	}
	return pick, state, false, tx.Commit()
}
