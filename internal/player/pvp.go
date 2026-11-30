package player

import (
	"context"
	mathrand "math/rand/v2"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

// Player returns the local profile identified by playerID.
func (m *Manager) Player(ctx context.Context, playerID string) (store.Player, error) {
	return m.state.Player(ctx, playerID)
}

// EditPvpProgress applies the panel's changes to season and event progress.
func (m *Manager) EditPvpProgress(ctx context.Context, playerID string, edit store.PvpProgressEdit) error {
	return m.state.EditPvpProgress(ctx, playerID, edit)
}

// PvpRank returns a player's ranked progress in a season.
func (m *Manager) PvpRank(ctx context.Context, playerID, seasonID string) (store.PvpRankState, error) {
	return m.state.PvpRank(ctx, playerID, seasonID)
}

// SavePvpRank stores a player's ranked progress.
func (m *Manager) SavePvpRank(ctx context.Context, state store.PvpRankState) error {
	return m.state.SavePvpRank(ctx, state)
}

// PvpEmblem returns a player's progress in an emblem event.
func (m *Manager) PvpEmblem(ctx context.Context, playerID, eventID string) (store.PvpEmblemState, error) {
	return m.state.PvpEmblem(ctx, playerID, eventID)
}

// SavePvpEmblem stores a player's emblem event progress.
func (m *Manager) SavePvpEmblem(ctx context.Context, state store.PvpEmblemState) error {
	return m.state.SavePvpEmblem(ctx, state)
}

// AddPvpRecord records a finished versus battle once, granting its rewards
// only when the record is new.
func (m *Manager) AddPvpRecord(ctx context.Context, record store.PvpRecord, rewards []store.ShopInventoryChange) (bool, error) {
	return m.state.AddPvpRecord(ctx, record, rewards)
}

// ClaimPvpRewards grants rewards identified by claimID once.
func (m *Manager) ClaimPvpRewards(ctx context.Context, playerID, claimID string, rewards []store.ShopInventoryChange) (bool, error) {
	return m.state.ClaimPvpRewards(ctx, playerID, claimID, rewards)
}

// PvpRewards resolves PvpBattleReward IDs into changes. With roll, each row
// is granted with its ProbabilityPerMil; the IDs that granted something are
// returned. Packs go to the present box ("Versus reward").
func (m *Manager) PvpRewards(rewardIDs []string, roll bool) ([]store.ShopInventoryChange, []string, error) {
	if len(rewardIDs) == 0 {
		return nil, nil, nil
	}
	data, err := m.PvpData()
	if err != nil {
		return nil, nil, err
	}
	var changes []store.ShopInventoryChange
	var granted []string
	for _, rewardID := range rewardIDs {
		dropped := false
		for _, row := range data.Rewards[rewardID] {
			if roll && row.ProbabilityPerMil < 1000 && (row.ProbabilityPerMil <= 0 || mathrand.IntN(1000) >= row.ProbabilityPerMil) {
				continue
			}
			change, err := m.rewardChange(row.ItemType, row.ItemID, row.Amount, PresentRouteOverflowPvp)
			if err != nil {
				return nil, nil, err
			}
			changes = append(changes, change)
			dropped = true
		}
		if dropped {
			granted = append(granted, rewardID)
		}
	}
	return changes, granted, nil
}

// ExpChange is an experience reward.
func ExpChange(amount int64) []store.ShopInventoryChange {
	if amount <= 0 {
		return nil
	}
	return []store.ShopInventoryChange{{Kind: "exp", Amount: amount}}
}

// DecorationChange grants a profile icon or emblem.
func (m *Manager) DecorationChange(id string) ([]store.ShopInventoryChange, error) {
	if id == "" {
		return nil, nil
	}
	change, err := m.rewardChange(6, id, 1, 0)
	if err != nil {
		return nil, err
	}
	return []store.ShopInventoryChange{change}, nil
}

// PvpRecords lists a player's recent versus battles of a mode.
func (m *Manager) PvpRecords(ctx context.Context, playerID, mode string, limit int) ([]store.PvpRecord, error) {
	return m.state.PvpRecords(ctx, playerID, mode, limit)
}
