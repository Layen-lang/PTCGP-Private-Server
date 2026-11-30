package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/player"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

// This exercises the desktop's GET/PUT contract against imported master data
// while keeping every test profile in a temporary database.
func TestPvpEditorFromLocalGeneration(t *testing.T) {
	root := os.Getenv("PTCGP_MASTER_DIR")
	if root == "" {
		t.Skip("PTCGP_MASTER_DIR not set")
	}
	master, err := catalog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "editor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	profile, _, err := state.EnsurePlayer(ctx, "editor-test")
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(player.New(state, master), &fakeLauncher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/players/" + profile.ID + "/pvp"
	call := func(method, body string, want int) pvpProfileView {
		t.Helper()
		response := request(h, method, path, body, "http://127.0.0.1:8080", "same-origin")
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.Code, want, response.Body.String())
		}
		var view pvpProfileView
		if want == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
		}
		return view
	}
	initial := call(http.MethodGet, "", http.StatusOK)
	if initial.Season == nil {
		t.Fatal("expected a local ranked season")
	}
	body := fmt.Sprintf(`{"seasonId":%q,"seasonPoints":75}`, initial.Season.ID)
	if saved := call(http.MethodPut, body, http.StatusOK); saved.Season == nil || saved.Season.Points != 75 {
		t.Fatalf("saved season = %+v", saved.Season)
	}
	call(http.MethodPut, `{"seasonPoints":1,"eventId":"unknown","eventWins":3}`, http.StatusBadRequest)
	call(http.MethodPut, `{"seasonId":"old","seasonPoints":0}`, http.StatusConflict)
	if view := call(http.MethodGet, "", http.StatusOK); view.Season.Points != 75 {
		t.Fatalf("rejected edit changed points to %d", view.Season.Points)
	}
	path = "/api/players/missing/pvp"
	call(http.MethodGet, "", http.StatusNotFound)
}
