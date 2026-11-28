package player

import (
	"context"
	"sort"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

// CardDrop is a Gold Frame or Flair granted automatically by a card copy
// milestone (CardFrameDropSetting.json / CardSkinDropSetting.json).
type CardDrop struct {
	ID, CardID, CosmeticID string
	Kind                   catalog.CosmeticKind
	Amount                 int64
}

// RecordCardAcquisitions is called once after any flow that gives cards to a
// player. It advances the cumulative GET_CARDS counters, which also drive card
// missions and trophies, then grants the milestone drops those cards reached.
func (m *Manager) RecordCardAcquisitions(ctx context.Context, playerID string, counts map[string]int64) ([]CardDrop, error) {
	cardIDs := make([]string, 0, len(counts))
	var total int64
	for cardID, count := range counts {
		if count > 0 {
			cardIDs = append(cardIDs, cardID)
			total += count
		}
	}
	if len(cardIDs) == 0 {
		return nil, nil
	}
	sort.Strings(cardIDs)
	increments := make([]store.ActionTotal, 0, len(cardIDs)+1)
	for _, cardID := range cardIDs {
		increments = append(increments, store.ActionTotal{Key: ActionGetCards, Target: cardID, Count: counts[cardID]})
	}
	increments = append(increments, store.ActionTotal{Key: ActionCardGetTotal, Count: total})
	if err := m.state.AddActions(ctx, playerID, increments, true); err != nil {
		return nil, err
	}
	return m.GrantCardDrops(ctx, playerID, cardIDs)
}

// GrantCardDrops evaluates the milestone drops of the given cards without
// changing any counter. Drops already received are never granted again.
func (m *Manager) GrantCardDrops(ctx context.Context, playerID string, cardIDs []string) ([]CardDrop, error) {
	var candidates []store.CardDropClaim
	kinds := map[string]catalog.CosmeticKind{}
	for _, cardID := range cardIDs {
		for _, drop := range m.catalog.CardMilestoneDrops(cardID) {
			kinds[drop.ID] = drop.Kind
			candidates = append(candidates, store.CardDropClaim{
				ID: drop.ID, CardID: drop.CardID, CosmeticID: drop.CosmeticID,
				Frame: drop.Kind == catalog.CosmeticCardFrame, Amount: drop.Amount, Threshold: drop.Threshold,
			})
		}
	}
	granted, err := m.state.ClaimCardDrops(ctx, playerID, ActionGetCards, candidates)
	if err != nil {
		return nil, err
	}
	result := make([]CardDrop, 0, len(granted))
	for _, drop := range granted {
		result = append(result, CardDrop{ID: drop.ID, CardID: drop.CardID, CosmeticID: drop.CosmeticID, Kind: kinds[drop.ID], Amount: drop.Amount})
	}
	return result, nil
}
