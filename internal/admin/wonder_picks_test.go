package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/wonderpick"
)

func TestWonderPickAdministration(t *testing.T) {
	t.Parallel()
	handler, players, state := newFixture(t)
	defer state.Close()
	handler.wonder = wonderpick.New(state, handler.catalogs.Default(), players, handler.packs)
	profile, err := state.CreatePlayer(context.Background(), "Viewer", 1, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, want int) wonderListView {
		t.Helper()
		response := request(handler, method, path, body, "http://127.0.0.1:8080", "same-origin")
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, response.Code, want, response.Body.String())
		}
		var view wonderListView
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	root := "/api/players/" + profile.ID + "/wonder-picks"
	list := call(http.MethodGet, root, "", http.StatusOK)
	if len(list.Picks) != 16 || list.Power != 5 || !list.Settings.SimulatedPlayers || list.Settings.BonusPerMil != 200 {
		t.Fatalf("list = %+v", list)
	}
	if pick := list.Picks[0]; pick.Owner == "" || pick.Pack == "" || len(pick.Elements) != 5 || pick.Elements[0].Name == "" || pick.Forced != -1 {
		t.Fatalf("pick = %+v", pick)
	}
	if pick := list.Picks[0]; pick.CreatedAt.IsZero() || list.NextPowerAt != nil || pick.Elements[0].Owned != 0 {
		t.Fatalf("pick = %+v, next power %v", pick, list.NextPowerAt)
	}
	path := root + "/" + list.Picks[0].ID
	if forced := call(http.MethodPut, path, `{"forced":3}`, http.StatusOK); forced.Picks[0].Forced != 3 {
		t.Fatalf("forced = %+v", forced.Picks[0])
	}
	call(http.MethodPut, path, `{"forced":5}`, http.StatusBadRequest)
	if removed := call(http.MethodDelete, path, "", http.StatusOK); len(removed.Picks) != 15 {
		t.Fatalf("%d picks after a removal", len(removed.Picks))
	}
	call(http.MethodDelete, path, "", http.StatusNotFound)
	response := request(handler, http.MethodPost, root+"/preview", `{"cards":["PK_10_000020_00","PK_10_000010_00"],"forced":0,"owner":"Kota"}`, "http://127.0.0.1:8080", "same-origin")
	var preview wonderPickView
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || preview.Owner != "Kota" || preview.Forced != 1 || preview.Cost < 1 || len(preview.Elements) != 2 || preview.Expired {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	call(http.MethodPost, root+"/preview", `{"cards":[],"forced":0}`, http.StatusBadRequest)
	if unchanged := call(http.MethodGet, root, "", http.StatusOK); len(unchanged.Picks) != 15 {
		t.Fatalf("a preview changed the list: %d picks", len(unchanged.Picks))
	}
	composed := call(http.MethodPost, root, `{"cards":["PK_10_000010_00","PK_10_000010_00","PK_10_000020_00","PK_10_000030_00","PK_10_000040_00"],"forced":0,"minutes":240}`, http.StatusOK)
	if len(composed.Picks) != 16 {
		t.Fatalf("%d picks after a composition", len(composed.Picks))
	}
	call(http.MethodPost, root, `{"cards":[],"forced":0,"minutes":240}`, http.StatusBadRequest)
	call(http.MethodPost, root+"/renew", "", http.StatusOK)
	call(http.MethodPost, root+"/refill", "", http.StatusOK)
	call(http.MethodPut, "/api/wonder-picks/settings", `{"simulatedPlayers":false,"rarePerMil":0,"bonusPerMil":0,"freePicks":true}`, http.StatusOK)
	if last := call(http.MethodGet, root, "", http.StatusOK); len(last.Picks) != 1 || last.Picks[0].Source != "custom" || last.Picks[0].Cost != 0 {
		t.Fatalf("list without simulated players = %+v", last.Picks)
	}
	if last := call(http.MethodGet, root, "", http.StatusOK); last.Settings.BonusPerMil != 0 || last.Game.BonusPerMil != 200 || !last.Game.SimulatedPlayers {
		t.Fatalf("settings = %+v, game = %+v", last.Settings, last.Game)
	}
	call(http.MethodPut, "/api/wonder-picks/settings", `{"rarePerMil":5000}`, http.StatusBadRequest)
	response = request(handler, http.MethodGet, "/api/wonder-picks/nicknames", "", "http://127.0.0.1:8080", "same-origin")
	var names []string
	if err := json.Unmarshal(response.Body.Bytes(), &names); err != nil || len(names) != wonderNicknames || names[0] == "" {
		t.Fatalf("nicknames = %q, %v", names, err)
	}
	call(http.MethodGet, "/api/players/missing/wonder-picks", "", http.StatusNotFound)
}

func TestPromotionalCards(t *testing.T) {
	t.Parallel()
	expansions := map[string]catalog.Expansion{"A1": {ID: "A1"}, "P": {ID: "P", Promotion: true}}
	for _, test := range []struct {
		ids  []string
		want bool
	}{{nil, false}, {[]string{"P"}, true}, {[]string{"A1"}, false}, {[]string{"P", "A1"}, false}} {
		if got := promotional(test.ids, expansions); got != test.want {
			t.Errorf("promotional(%v) = %v", test.ids, got)
		}
	}
}
