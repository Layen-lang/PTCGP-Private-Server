package configuration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/binarypatch"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamerev"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/protocol"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/testprofile"
)

func TestBuiltInSettingsNeedNoFile(t *testing.T) {
	root := t.TempDir()
	c, err := Load(filepath.Join(root, LocalName))
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != root || c.Runtime.Database != filepath.Join(root, "data", "ptcgp.db") || c.Runtime.LauncherAddress != "127.0.0.1:8080" {
		t.Fatalf("defaults not resolved from %s: %+v", root, c.Runtime)
	}
	if c.Protocol != protocol.SDKVersion || c.Client.ResponseProtocolVersion != protocol.ResponseProtocolVersion || c.Android.Package != GamePackage {
		t.Fatalf("built-in protocol or game: %+v", c)
	}
	if c.HasGame() || c.Data.MasterData != "" || c.Data.Images != "" {
		t.Fatal("unprepared data must stay empty")
	}
}

func TestLocalSettingsOverrideDefaults(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, LocalName)
	for file, data := range map[string]string{
		// "retired" is a setting this release no longer knows; game values
		// are not settings.
		path: `{"runtime":{"launcherAddress":"127.0.0.1:9090","retired":true},"data":{"masterData":"fixtures/master"},"client":{"sdkVersion":"v1.0.0"},"schemaVersion":1}`,
		filepath.Join(root, "data", "device.json"): `{"serial":"chosen-device"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Runtime.LauncherAddress != "127.0.0.1:9090" || c.Runtime.AdminAddress != "127.0.0.1:8081" || c.Android.Serial != "chosen-device" {
		t.Fatalf("local settings were not applied: %+v", c)
	}
	if c.Data.MasterData != filepath.Join(root, "fixtures", "master") || c.Protocol != protocol.SDKVersion {
		t.Fatalf("data path or protocol: %+v", c)
	}
	if err := os.WriteFile(path, []byte(`{"runtime":{"adminAddress":"0.0.0.0:8081"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("public administration accepted")
	}
}

func TestActiveGameProfileIsApplied(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, LocalName)
	client := testprofile.Baseline()
	game := gamerev.Profile{
		SchemaVersion: 1,
		Revision:      gamerev.Revision{AppVersion: client.AppVersion, VersionCode: 7, Asset: "0123456789abcdef", Master: "fedcba9876543210"},
		Client:        client,
		Patch: binarypatch.Manifest{
			Name: "fixture", Version: client.AppVersion, Library: "libfixture.so",
			SourceSHA256: strings.Repeat("b", 64), TargetSHA256: strings.Repeat("c", 64),
			Offset: 1, ExpectedHex: "00", ReplacementHex: "01", Rationale: "test",
		},
		RedirectHosts: []string{"api.example.test"},
	}
	game.Client.AndroidAssetAladdinHash, game.Client.MasterMemoryAladdinHash = game.Revision.Asset, game.Revision.Master
	key := strings.Repeat("d", 64)
	write := func(p gamerev.Profile) {
		for name, value := range map[string]any{"active.json": map[string]string{"key": key}, filepath.Join(key, gamerev.ProfileFile): p} {
			data, _ := json.Marshal(value)
			target := filepath.Join(GenerationRoot(root), name)
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(game)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !c.HasGame() || c.Client.AndroidAssetAladdinHash != game.Revision.Asset || !slices.Contains(c.Android.RedirectHosts, "api.example.test") || !slices.Contains(c.Android.RedirectHosts, "pokemon-webapi.appspot.com") {
		t.Fatalf("game profile not applied: %+v", c)
	}
	game.Patch.Version = "9.9.9"
	write(game)
	if c, err = Load(path); err != nil || c.HasGame() {
		t.Fatalf("patch for another game version applied: %v", err)
	}
}

func TestInstalledProgramKeepsDataInParent(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "current")
	if err := os.MkdirAll(filepath.Join(program, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(root, "Update.exe"), filepath.Join(program, "bin", "ptcgp-server.exe")} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if Root(program) != root {
		t.Fatalf("root of an installed program: %q", Root(program))
	}
	if checkout := t.TempDir(); Root(checkout) != checkout {
		t.Fatal("a source checkout holds its own data")
	}
	t.Setenv("PTCGP_PROGRAM_DIR", "")
	t.Setenv("PTCGP_SERVER_CONFIG", "")
	t.Chdir(filepath.Join(program, "bin"))
	if got := ProgramDirectory(); got != program {
		t.Fatalf("program directory %q", got)
	}
	if got := DefaultPath(); got != filepath.Join(root, LocalName) {
		t.Fatalf("settings file %q", got)
	}
}
