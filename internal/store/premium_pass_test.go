package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPremiumStaminaRechargesDailyAndPausesWhileDisabled(t *testing.T) {
	ctx := context.Background()
	state, err := Open(ctx, filepath.Join(t.TempDir(), "premium.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	state.now = func() time.Time { return now }
	account, err := state.CreatePlayer(ctx, "Premium", 1, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	setPass := func(enabled bool) {
		t.Helper()
		if err := state.SetPremiumPass(ctx, account.ID, enabled); err != nil {
			t.Fatal(err)
		}
	}
	assertPower := func(want int64) {
		t.Helper()
		pass, err := state.PremiumPackPower(ctx, account.ID, 2, 24*time.Hour)
		if err != nil || !pass.Enabled || pass.Power != want {
			t.Fatalf("premium pack stamina = %v, %v, want %d", pass, err, want)
		}
	}
	setPass(true)
	assertPower(1)
	tx, err := state.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := spendPremiumPackPower(ctx, tx, account.ID, 1, 2, 24*time.Hour, now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(12 * time.Hour)
	setPass(true)
	assertPower(0)
	setPass(false)
	now = now.Add(48 * time.Hour)
	setPass(true)
	assertPower(0)
	now = now.Add(12 * time.Hour)
	assertPower(1)
	now = now.Add(72 * time.Hour)
	assertPower(2)
}
