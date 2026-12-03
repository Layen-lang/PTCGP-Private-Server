package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPocketLocalPremiumConversionIsOneTimeAndPreservesStamina(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-local.db")
	state, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { state.Close() }()
	account, err := state.CreatePlayer(ctx, "Local", 39, 28885, true)
	if err != nil {
		t.Fatal(err)
	}
	const started = int64(1700000000)
	const updated = int64(1700000600)
	if _, err := state.db.ExecContext(ctx, "INSERT INTO player_premium_pass(player_id,enabled,started_at,changed_at,power,power_updated_at) VALUES(?,1,?,?,1,?)", account.ID, started, started, updated); err != nil {
		t.Fatal(err)
	}
	if _, err := state.db.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version=100101"); err != nil {
		t.Fatal(err)
	}
	state.Close()
	state, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := state.PremiumPass(ctx, account.ID)
	if err != nil || !pass.Enabled || pass.Power != 1 || pass.StartedAt.Unix() != started || pass.UpdatedAt.Unix() != updated {
		t.Fatalf("lost local Premium: %v %v", pass, err)
	}
	saved, err := state.Player(ctx, account.ID)
	if err != nil || saved.Level != 39 || saved.Experience != 28885 {
		t.Fatalf("profile changed: %v %v", saved, err)
	}
	if err := state.SetPremiumPass(ctx, account.ID, false); err != nil {
		t.Fatal(err)
	}
	state.Close()
	state, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	pass, err = state.PremiumPass(ctx, account.ID)
	if err != nil || pass.Enabled {
		t.Fatalf("reopen re-enabled migrated pass: %v %v", pass, err)
	}
	// The legacy row remains available for rollback, not as a second live source.
	var oldPower, oldEnabled int
	if err := state.db.QueryRowContext(ctx, "SELECT power,enabled FROM player_premium_pass WHERE player_id=?", account.ID).Scan(&oldPower, &oldEnabled); err != nil || oldPower != 1 || oldEnabled != 1 {
		t.Fatalf("legacy rollback data changed: %d %d %v", oldPower, oldEnabled, err)
	}
}
