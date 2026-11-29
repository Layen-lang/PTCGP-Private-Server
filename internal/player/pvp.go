package player

import (
	"context"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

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

// AddPvpRecord records a finished versus battle once.
func (m *Manager) AddPvpRecord(ctx context.Context, record store.PvpRecord) (bool, error) {
	return m.state.AddPvpRecord(ctx, record)
}

// PvpRecords lists a player's recent versus battles of a mode.
func (m *Manager) PvpRecords(ctx context.Context, playerID, mode string, limit int) ([]store.PvpRecord, error) {
	return m.state.PvpRecords(ctx, playerID, mode, limit)
}
