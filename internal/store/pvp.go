package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// PvpRankState is a player's ranked-match progress in one season.
type PvpRankState struct {
	PlayerID, SeasonID           string
	Points, Wins, Losses, Streak int64
	UpdatedAt                    time.Time
}

// PvpEmblemState is a player's progress in one emblem event.
type PvpEmblemState struct {
	PlayerID, EventID string
	Wins, Battles     int64
	UpdatedAt         time.Time
}

// PvpRecord is one finished versus battle of a player.
type PvpRecord struct {
	PlayerID, Mode, BattleID string
	OpponentID, OpponentName string
	Result                   int32
	FinishedAt               time.Time
}

// PvpProgressEdit sets only the counters supplied by the profile editor.
type PvpProgressEdit struct {
	SeasonID     string `json:"seasonId"`
	SeasonPoints *int64 `json:"seasonPoints"`
	SeasonWins   *int64 `json:"seasonWins"`
	SeasonLosses *int64 `json:"seasonLosses"`
	EventID      string `json:"eventId"`
	EventWins    *int64 `json:"eventWins"`
}

// EditPvpProgress applies a profile edit atomically, retaining unedited counters.
func (s *Store) EditPvpProgress(ctx context.Context, playerID string, edit PvpProgressEdit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	if edit.SeasonPoints != nil || edit.SeasonWins != nil || edit.SeasonLosses != nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO player_pvp_rank(player_id,season_id,points,wins,losses,updated_at)
VALUES(?1,?2,coalesce(?3,0),coalesce(?4,0),coalesce(?5,0),?6)
ON CONFLICT(player_id,season_id) DO UPDATE SET points=coalesce(?3,points),wins=coalesce(?4,wins),losses=coalesce(?5,losses),updated_at=?6`,
			playerID, edit.SeasonID, edit.SeasonPoints, edit.SeasonWins, edit.SeasonLosses, now)
		if err != nil {
			return fmt.Errorf("edit ranked progress: %w", err)
		}
	}
	if edit.EventWins != nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO player_pvp_emblem(player_id,event_id,wins,battles,updated_at) VALUES(?1,?2,?3,?3,?4)
ON CONFLICT(player_id,event_id) DO UPDATE SET wins=excluded.wins,battles=max(battles,excluded.wins),updated_at=excluded.updated_at`,
			playerID, edit.EventID, edit.EventWins, now)
		if err != nil {
			return fmt.Errorf("edit emblem progress: %w", err)
		}
	}
	return tx.Commit()
}

// PvpRank returns a player's season state, zero when they never played it.
func (s *Store) PvpRank(ctx context.Context, playerID, seasonID string) (PvpRankState, error) {
	state := PvpRankState{PlayerID: playerID, SeasonID: seasonID}
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT points,wins,losses,streak,updated_at FROM player_pvp_rank WHERE player_id=? AND season_id=?`, playerID, seasonID).Scan(&state.Points, &state.Wins, &state.Losses, &state.Streak, &updated)
	if isNoRows(err) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("read ranked progress: %w", err)
	}
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	return state, nil
}

// SavePvpRank stores a player's season state.
func (s *Store) SavePvpRank(ctx context.Context, state PvpRankState) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO player_pvp_rank(player_id,season_id,points,wins,losses,streak,updated_at) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(player_id,season_id) DO UPDATE SET points=excluded.points,wins=excluded.wins,losses=excluded.losses,streak=excluded.streak,updated_at=excluded.updated_at`,
		state.PlayerID, state.SeasonID, state.Points, state.Wins, state.Losses, state.Streak, s.now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("save ranked progress: %w", err)
	}
	return nil
}

// PvpEmblem returns a player's emblem event state, zero when never played.
func (s *Store) PvpEmblem(ctx context.Context, playerID, eventID string) (PvpEmblemState, error) {
	state := PvpEmblemState{PlayerID: playerID, EventID: eventID}
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT wins,battles,updated_at FROM player_pvp_emblem WHERE player_id=? AND event_id=?`, playerID, eventID).Scan(&state.Wins, &state.Battles, &updated)
	if isNoRows(err) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("read emblem event progress: %w", err)
	}
	state.UpdatedAt = time.Unix(updated, 0).UTC()
	return state, nil
}

// SavePvpEmblem stores a player's emblem event state.
func (s *Store) SavePvpEmblem(ctx context.Context, state PvpEmblemState) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO player_pvp_emblem(player_id,event_id,wins,battles,updated_at) VALUES(?,?,?,?,?)
ON CONFLICT(player_id,event_id) DO UPDATE SET wins=excluded.wins,battles=excluded.battles,updated_at=excluded.updated_at`,
		state.PlayerID, state.EventID, state.Wins, state.Battles, s.now().UTC().Unix())
	if err != nil {
		return fmt.Errorf("save emblem event progress: %w", err)
	}
	return nil
}

// AddPvpRecord records a finished battle once and, only when it is new,
// grants its rewards in the same transaction. It reports whether it was new.
func (s *Store) AddPvpRecord(ctx context.Context, record PvpRecord, rewards []ShopInventoryChange) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := s.now().UTC().Unix()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO player_pvp_records(player_id,mode,battle_id,opponent_id,opponent_name,result,finished_at) VALUES(?,?,?,?,?,?,?)`,
		record.PlayerID, record.Mode, record.BattleID, record.OpponentID, record.OpponentName, record.Result, now)
	if err != nil {
		return false, fmt.Errorf("record versus battle: %w", err)
	}
	if added, err := result.RowsAffected(); err != nil || added == 0 {
		return false, err
	}
	if err := applyPvpRewards(ctx, tx, record.PlayerID, rewards, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// ClaimPvpRewards grants rewards identified by claimID once, such as a
// season's final rank rewards. It reports whether this call granted them.
func (s *Store) ClaimPvpRewards(ctx context.Context, playerID, claimID string, rewards []ShopInventoryChange) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := s.now().UTC().Unix()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO player_pvp_claims(player_id,claim_id,claimed_at) VALUES(?,?,?)`, playerID, claimID, now)
	if err != nil {
		return false, fmt.Errorf("claim versus reward: %w", err)
	}
	if added, err := result.RowsAffected(); err != nil || added == 0 {
		return false, err
	}
	if err := applyPvpRewards(ctx, tx, playerID, rewards, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func applyPvpRewards(ctx context.Context, tx *sql.Tx, playerID string, rewards []ShopInventoryChange, now int64) error {
	if len(rewards) == 0 {
		return nil
	}
	for _, reward := range rewards {
		if err := changeShopInventory(ctx, tx, playerID, reward, 1, now); err != nil {
			return fmt.Errorf("grant versus reward %q: %w", reward.ID, err)
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE players SET state_version=state_version+1,updated_at=? WHERE player_id=?`, now, playerID)
	return err
}

// PvpRecords returns a player's most recent battles of a mode.
func (s *Store) PvpRecords(ctx context.Context, playerID, mode string, limit int) ([]PvpRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT battle_id,opponent_id,opponent_name,result,finished_at FROM player_pvp_records WHERE player_id=? AND mode=? ORDER BY finished_at DESC, record_id DESC LIMIT ?`, playerID, mode, limit)
	if err != nil {
		return nil, fmt.Errorf("list versus battles: %w", err)
	}
	defer rows.Close()
	var records []PvpRecord
	for rows.Next() {
		record := PvpRecord{PlayerID: playerID, Mode: mode}
		var finished int64
		if err := rows.Scan(&record.BattleID, &record.OpponentID, &record.OpponentName, &record.Result, &finished); err != nil {
			return nil, err
		}
		record.FinishedAt = time.Unix(finished, 0).UTC()
		records = append(records, record)
	}
	return records, rows.Err()
}
