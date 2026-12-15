package gamemods

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

func boosters(enabled bool, raw string) Settings {
	return Settings{Modifications: map[string]Entry{"boosters": {Enabled: enabled, Settings: json.RawMessage(raw)}}}
}

func TestBoosterSettingsValidation(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"cards":20,"packCounts":[15,50]}`:  true,
		`{"cards":20,"packCounts":[150,99]}`: true,
		`{"cards":20,"packCounts":[]}`:       true,
		`{"cards":500,"packCounts":[]}`:      true,
		`{"cards":10000,"packCounts":[]}`:    false,
		`{"cards":0,"packCounts":[]}`:        false,
		`{"cards":20,"packCounts":[10]}`:     false,
		`{"cards":20,"packCounts":[105]}`:    false,
		`{"cards":20,"packCounts":[15,150]}`: false,
		`{"cards":20,"packCounts":[15,15]}`:  false,
	} {
		if err := boosters(true, raw).Validate(); (err == nil) != ok {
			t.Errorf("%s: error %v, want valid %v", raw, err, ok)
		}
	}
	// Disabled modifications keep any settings.
	if err := boosters(false, `{"cards":99}`).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsAreCanonicalForTheBuildKey(t *testing.T) {
	cfg := configuration.Config{}
	cfg.Client.AndroidAssetAladdinHash, cfg.Client.MasterMemoryAladdinHash = "a3f18ae638944c4a", "88bf93add75e5e52"
	a, _ := boosters(true, `{"packCounts":[50, 15],"cards":20}`).normalized()
	b, _ := boosters(true, `{"cards":20,"packCounts":[15,50]}`).normalized()
	idA, _ := buildID("1", cfg, a)
	idB, _ := buildID("1", cfg, b)
	if idA != idB {
		t.Fatalf("same settings give builds %s and %s", idA, idB)
	}
	cfg.Client.AndroidAssetAladdinHash = "0000000000000000"
	if idC, _ := buildID("1", cfg, a); idC == idA {
		t.Fatal("a game update must change the build")
	}
	if idD, _ := buildID("2", cfg, a); idD == idA {
		t.Fatal("a new engine must change the build")
	}
}

func TestDevicesHaveTheirOwnLimits(t *testing.T) {
	s := Open(t.TempDir())
	limits := Limits{PackCounts: []int{1, 3, 10, 25}, MaxCards: 20}
	if err := s.setInstalled("emulator-5554", &Installation{Build: "b", Asset: "mod-a", Master: "mod-m", Limits: limits}); err != nil {
		t.Fatal(err)
	}
	if l := s.DeviceLimits("emulator-5556"); l.MaxCards != 11 || len(l.PackCounts) != 10 {
		t.Fatalf("device without build: %+v", l)
	}
	if l := s.DeviceLimits("emulator-5554"); !l.Allows(25) || l.Allows(2) {
		t.Fatalf("device with build: %+v", l)
	}
	// The installation survives a restart.
	again := &Store{dir: s.dir, devices: map[string]Installation{}}
	if err := readJSON(s.dir+"/devices.json", &again.devices); err != nil || again.devices["emulator-5554"].Asset != "mod-a" {
		t.Fatalf("installations not saved: %v", err)
	}
}

func TestManifestLimits(t *testing.T) {
	m := Manifest{Constraints: map[string]json.RawMessage{"boosters": json.RawMessage(`{"maxCards":20,"packCounts":[1,3,10,25]}`)}}
	if l := m.Limits(); l.MaxCards != 20 || !l.Allows(25) || l.Allows(2) {
		t.Fatalf("%+v", l)
	}
	if l := (Manifest{}).Limits(); l.MaxCards != 11 || !l.Allows(10) {
		t.Fatalf("%+v", l)
	}
}

func TestBuildIndexesReplaceTheReleaseOnes(t *testing.T) {
	m := Manifest{
		Base:  Indexes{Asset: "a3f18ae638944c4a", Master: "88bf93add75e5e52"},
		Index: Indexes{Asset: "e67ab5d41b04a1c8", Master: "c7ff6455e6bcaf2f"},
		Files: []string{"Sharin.Resources/Default/blob/12/1234567890abcdef.aladin", indexPath("Default", "e67ab5d41b04a1c8"), indexPath("aladin", "c7ff6455e6bcaf2f")},
	}
	if got := placed(m, m.Files[1]); got != indexPath("Default", "a3f18ae638944c4a") {
		t.Fatalf("asset index placed at %s", got)
	}
	if got := placed(m, m.Files[2]); got != indexPath("aladin", "88bf93add75e5e52") {
		t.Fatalf("master index placed at %s", got)
	}
	if placed(m, m.Files[0]) != m.Files[0] || isIndex(m, m.Files[0]) {
		t.Fatal("a blob keeps its new name")
	}
}

func TestOnlyLookModificationsStayInOfficialMode(t *testing.T) {
	dark := Entry{Enabled: true, Official: true}
	s := Settings{Modifications: map[string]Entry{
		"darkMode": dark,
		"boosters": {Enabled: true, Settings: json.RawMessage(`{"cards":20,"packCounts":[15]}`)},
	}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	official := s.official()
	if len(official.Modifications) != 1 || !official.Modifications["darkMode"].Enabled {
		t.Fatalf("official = %+v, want darkMode only", official.Modifications)
	}
	// Opting in a modification the official servers would notice fails.
	s.Modifications["boosters"] = Entry{Enabled: true, Official: true, Settings: json.RawMessage(`{"cards":20,"packCounts":[15]}`)}
	if err := s.Validate(); err == nil {
		t.Fatal("boosters kept in official mode")
	}
	// Disabled modifications are not kept.
	dark.Enabled = false
	if o := (Settings{Modifications: map[string]Entry{"darkMode": dark}}).official(); len(o.enabled()) != 0 {
		t.Fatalf("disabled modification kept: %+v", o)
	}
}

func TestNativeModificationsAreNotBuilt(t *testing.T) {
	settings := Settings{Modifications: map[string]Entry{
		"darkMode": {Enabled: true},
		AutoBattle: {Enabled: true},
	}}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	built := settings.enabled()
	if len(built) != 1 || built[0]["id"] != "darkMode" {
		t.Fatalf("built modifications %v, want darkMode only", built)
	}
	if native := settings.native(); len(native) != 1 || native[0] != AutoBattle {
		t.Fatalf("native modifications %v", native)
	}
	only := settings.nativeOnly()
	if only == nil || len(only.enabled()) != 0 || !only.Modifications[AutoBattle].Enabled {
		t.Fatalf("native-only settings %+v", only)
	}
	if (Settings{Modifications: map[string]Entry{"darkMode": {Enabled: true}}}).nativeOnly() != nil {
		t.Fatal("no native modification must give nil")
	}
}

func TestNativeModulesFollowTheAppliedSettings(t *testing.T) {
	s := Open(t.TempDir())
	const serial = "emulator-5554"
	if len(s.NativeModules(serial, true)) != 0 {
		t.Fatal("nothing is applied yet")
	}
	local := Settings{Modifications: map[string]Entry{AutoBattle: {Enabled: true}}}
	if err := s.SaveSettings(serial, local); err != nil {
		t.Fatal(err)
	}
	if len(s.NativeModules(serial, true)) != 0 {
		t.Fatal("saved settings apply only with Apply")
	}
	if err := s.setApplied(serial, local.nativeOnly(), nil); err != nil {
		t.Fatal(err)
	}
	if modules := s.NativeModules(serial, true); len(modules) != 1 || modules[0] != nativemods.Auto {
		t.Fatalf("the applied auto-battle module must be the only one, got %v", modules)
	}
	if len(s.NativeModules(serial, false)) != 0 {
		t.Fatal("a Local-only modification must not stay in official mode")
	}
	st := s.Status(t.Context(), configuration.Config{}, serial)
	if st.Pending || !st.Applied || len(st.Modifications) != 1 || st.Modifications[0].ID != AutoBattle {
		t.Fatalf("status %+v", st)
	}
	online := Settings{Modifications: map[string]Entry{AutoBattle: {Enabled: true, Official: true}}}
	if err := s.SaveSettings(serial, online); err != nil {
		t.Fatal(err)
	}
	if !s.Status(t.Context(), configuration.Config{}, serial).Pending {
		t.Fatal("keeping it online must be pending until applied")
	}
	if err := s.setApplied(serial, online.nativeOnly(), nil); err != nil {
		t.Fatal(err)
	}
	if len(s.NativeModules(serial, false)) != 1 {
		t.Fatal("a modification kept online must stay in official mode")
	}
}

func TestDevicesHaveTheirOwnSettings(t *testing.T) {
	s := Open(t.TempDir())
	on := Settings{Modifications: map[string]Entry{"darkMode": {Enabled: true, Official: true}}}
	if err := s.SaveSettings("a", on); err != nil {
		t.Fatal(err)
	}
	if !s.Settings("a").Modifications["darkMode"].Enabled || s.Settings("b").Modifications["darkMode"].Enabled {
		t.Fatal("a device's settings must not change another's")
	}
}

func TestBoostersCannotStayOnline(t *testing.T) {
	err := Settings{Modifications: map[string]Entry{"boosters": {Enabled: true, Official: true}}}.Validate()
	if err == nil {
		t.Fatal("the boosters modification must not be kept in official mode")
	}
}

// Settings of earlier versions were shared by every device, and the
// auto-battle always stayed in official mode.
func TestSharedSettingsOfEarlierVersions(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]any{
		"settings": Settings{Modifications: map[string]Entry{AutoBattle: {Enabled: true}, "darkMode": {Enabled: true}}},
		"applied":  Settings{Modifications: map[string]Entry{AutoBattle: {Enabled: true}}},
	}
	if err := writeJSON(filepath.Join(dir, "settings.json"), legacy); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	for _, serial := range []string{"a", "b"} {
		if e := s.Settings(serial).Modifications[AutoBattle]; !e.Enabled || !e.Official {
			t.Fatalf("%s: auto-battle %+v", serial, e)
		}
		if e := s.Settings(serial).Modifications["darkMode"]; !e.Enabled || e.Official {
			t.Fatalf("%s: dark mode %+v", serial, e)
		}
		if len(s.NativeModules(serial, false)) != 1 {
			t.Fatalf("%s: the auto-battle must stay in official mode", serial)
		}
	}
}

func TestConfiguredLimitsJoinTheDevices(t *testing.T) {
	s := Open(t.TempDir())
	on := Settings{Modifications: map[string]Entry{"boosters": {Enabled: true}}}
	if err := s.setApplied("a", &on, &Limits{PackCounts: []int{1, 15}, MaxCards: 20}); err != nil {
		t.Fatal(err)
	}
	if err := s.setApplied("b", &on, &Limits{PackCounts: []int{1, 50}, MaxCards: 30}); err != nil {
		t.Fatal(err)
	}
	l := s.ConfiguredLimits()
	if !slices.Equal(l.PackCounts, []int{1, 15, 50}) || l.MaxCards != 30 {
		t.Fatalf("limits %+v", l)
	}
}

func TestRemovedModificationsAreDropped(t *testing.T) {
	store := Open(t.TempDir())
	old := Settings{Modifications: map[string]Entry{
		"darkMode": {Enabled: true},
		"retired":  {Enabled: true},
	}}
	store.state.Devices = map[string]deviceState{"a": {Settings: old, Applied: &old}}
	if _, ok := store.Settings("a").Modifications["retired"]; ok {
		t.Fatal("removed modification still in the settings")
	}
	applied := store.applied("a")
	if applied == nil || len(applied.Modifications) != 1 || !applied.Modifications["darkMode"].Enabled {
		t.Fatalf("applied = %+v", applied)
	}
	if err := applied.Validate(); err != nil {
		t.Fatal(err)
	}
}
