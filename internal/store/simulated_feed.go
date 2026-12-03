package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type SimulatedFeed struct {
	PackID, Trainer string
	Cards           []string
}

// EnsureSimulatedFeed adds two offers per hour and backfills the live window for
// profiles opening Wonder Pick for the first time or returning after a break.
func (s *Store) EnsureSimulatedFeed(ctx context.Context, playerID string, draw func(int64) (SimulatedFeed, error)) error {
	const offersPerHour = 2
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for hour := now.Truncate(time.Hour); hour.After(now.Add(-FeedLifetime)); hour = hour.Add(-time.Hour) {
		for slot := range offersPerHour {
			ordinal := hour.Unix()/3600*offersPerHour + int64(slot)
			key := fmt.Sprintf("simulated-feed:%s:%d", playerID, ordinal)
			feedID := uuid.NewSHA1(uuid.NameSpaceOID, []byte(key)).String()
			var exists int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM simulated_feed_entries WHERE feed_id=?`, feedID).Scan(&exists)
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			offer, err := draw(ordinal)
			if err != nil {
				return err
			}
			if offer.PackID == "" || offer.Trainer == "" || len(offer.Cards) != 5 {
				return fmt.Errorf("%w: invalid simulated Wonder Pick", ErrRuleViolation)
			}
			cards, err := json.Marshal(offer.Cards)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO feed_entries(entry_id,player_id,created_at) VALUES(?,?,?)`, feedID, playerID, hour.Unix()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO simulated_feed_entries(feed_id,pack_id,nickname,cards_json) VALUES(?,?,?,?)`, feedID, offer.PackID, offer.Trainer, string(cards)); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM feed_entries WHERE player_id=? AND opening_id IS NULL AND created_at<=?
		AND EXISTS(SELECT 1 FROM simulated_feed_entries n WHERE n.feed_id=entry_id)
		AND NOT EXISTS(SELECT 1 FROM feed_snoops fs WHERE fs.feed_id=entry_id)
		AND NOT EXISTS(SELECT 1 FROM feed_challenges fc WHERE fc.feed_id=entry_id)`, playerID, now.Add(-FeedLifetime).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
