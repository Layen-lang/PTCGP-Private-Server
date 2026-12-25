package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamemods"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

const (
	gameLibraryFolder = "/data/app/game/lib/arm64"
	gameLibrary       = gameLibraryFolder + "/lib.so"
)

// packagedGame is a device whose game keeps its native library in a split
// APK: the library folder holds only what the server puts there.
type packagedGame struct {
	official []byte
	files    map[string][]byte
	// speed is the game speed property.
	speed string
}

var quotedPath = regexp.MustCompile(`'(/[^']*)'`)

func (g *packagedGame) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if len(args) == 5 && args[2] == "push" {
		data, err := os.ReadFile(args[3])
		g.files[args[4]] = data
		return nil, err
	}
	call := strings.Join(args[2:], " ")
	switch {
	case strings.HasPrefix(call, "shell pm path"):
		return []byte("package:/data/app/game/base.apk\npackage:/data/app/game/split_config.arm64_v8a.apk"), nil
	case strings.HasPrefix(call, "shell dumpsys package"):
		return []byte("versionName=1.0.0"), nil
	}
	// The command of NativeRunner.shell, without its quoting.
	_, command, ok := strings.Cut(call, "sh -c '")
	if !ok {
		return nil, fmt.Errorf("unexpected command: %s", call)
	}
	command, _, _ = strings.Cut(command, "'; else su -c ")
	command = strings.ReplaceAll(command, `'"'"'`, "'")
	var paths []string
	for _, match := range quotedPath.FindAllStringSubmatch(command, -1) {
		paths = append(paths, match[1])
	}
	missing := errors.New("exit status 1: No such file or directory")
	switch {
	case strings.HasPrefix(command, "if test -f "):
		if _, ok := g.files[paths[0]]; ok {
			return []byte("extracted"), nil
		}
		return []byte("packaged"), nil
	case strings.HasPrefix(command, "test -f "):
		if _, ok := g.files[paths[0]]; !ok {
			return nil, missing
		}
		return nil, nil
	case strings.HasPrefix(command, "sha256sum "):
		data, ok := g.files[paths[0]]
		if !ok {
			return nil, missing
		}
		return []byte(fmt.Sprintf("%x  %s", sha256.Sum256(data), paths[0])), nil
	case strings.HasPrefix(command, "unzip -l "):
		if !strings.Contains(paths[0], "arm64_v8a") {
			return nil, missing
		}
		return nil, nil
	case strings.HasPrefix(command, "unzip -p "):
		g.files[gameLibrary] = g.official
		return nil, nil
	case strings.HasPrefix(command, "ls "):
		return []byte(strings.Join(g.folder(), "\n")), nil
	case strings.HasPrefix(command, "cp "), strings.HasPrefix(command, "mv "):
		data, ok := g.files[paths[0]]
		if !ok {
			return nil, missing
		}
		g.files[paths[1]] = data
		if strings.HasPrefix(command, "mv ") {
			delete(g.files, paths[0])
		}
		return nil, nil
	case strings.HasPrefix(command, "setprop debug.ptcgp.speed "):
		g.speed = strings.Trim(strings.TrimPrefix(command, "setprop debug.ptcgp.speed "), "'")
		return nil, nil
	case strings.HasPrefix(command, "rm -f "):
		for _, file := range paths {
			delete(g.files, file)
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected command: %s", command)
}

// folder lists the game's library folder.
func (g *packagedGame) folder() []string {
	names := []string{}
	for file := range g.files {
		if path.Dir(file) == gameLibraryFolder {
			names = append(names, path.Base(file))
		}
	}
	sort.Strings(names)
	return names
}

func packagedRunner(t *testing.T, official bool) (*NativeRunner, *packagedGame) {
	t.Helper()
	game := &packagedGame{official: []byte("official library"), files: map[string][]byte{}}
	r := testNativeRunner(t, &androidStateRunner{data: game.official})
	r.commands = game
	r.cfg.Runtime.Database = filepath.Join(t.TempDir(), "ptcgp.db")
	mods := fmt.Sprintf(`{"modifications":{"autoBattle":{"enabled":true,"official":%t,"settings":{}}}}`, official)
	dir := gamemods.Dir(r.cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := `{"devices":{"serial":{"settings":` + mods + `,"applied":` + mods + `}},"settings":{"modifications":{}}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	return r, game
}

func TestOfficialGameCodeInstallsWhenTheLibraryIsStillInTheAPK(t *testing.T) {
	if !nativemods.Available(nativemods.Auto) {
		t.Skip("this build has no game code libraries")
	}
	r, game := packagedRunner(t, true)
	// Applying again changes nothing.
	for range 2 {
		if err := r.SyncGameCode(context.Background(), "serial", false); err != nil {
			t.Fatal(err)
		}
		want := []string{"lib.so", nativemods.ModuleFile(nativemods.Auto), nativemods.Dependency}
		if got := game.folder(); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("library folder=%v, want %v", got, want)
		}
		loader, _ := nativemods.Loader()
		if string(game.files[gameLibrary]) != string(loader) {
			t.Fatal("the loader does not stand in place of the game library")
		}
		if string(game.files[dependencyPath(gameLibrary)]) != string(game.official) {
			t.Fatal("the official library was not kept behind the loader")
		}
	}
}

func TestGameCodeLeavesAPackagedLibraryAloneWithoutModules(t *testing.T) {
	r, game := packagedRunner(t, false)
	if err := r.SyncGameCode(context.Background(), "serial", false); err != nil {
		t.Fatal(err)
	}
	if got := game.folder(); len(got) != 0 {
		t.Fatalf("library folder=%v, want it empty", got)
	}
}

func TestLibraryExtractedReportsADeviceError(t *testing.T) {
	r := testNativeRunner(t, &androidStateRunner{})
	if _, err := r.libraryExtracted(context.Background(), "serial", gameLibrary); err == nil {
		t.Fatal("a device failure passed for a library still in the APK")
	}
}

func TestGameSpeedIsSetInLocalModeOnly(t *testing.T) {
	r, game := packagedRunner(t, false)
	store := gamemods.ForConfig(r.cfg)
	if err := store.SetGameSpeed("serial", 3); err == nil {
		t.Fatal("the speed of a game without the modification was changed")
	}
	mods := `{"modifications":{"gameSpeed":{"enabled":true,"settings":{"speed":2}}}}`
	r.cfg.Runtime.Database = filepath.Join(t.TempDir(), "ptcgp.db")
	state := `{"devices":{"serial":{"settings":` + mods + `,"applied":` + mods + `}},"settings":{"modifications":{}}}`
	dir := gamemods.Dir(r.cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	store = gamemods.ForConfig(r.cfg)
	sync := func(local bool, want string) {
		t.Helper()
		if err := r.SyncGameSpeed(context.Background(), "serial", local); err != nil {
			t.Fatal(err)
		}
		if game.speed != want {
			t.Fatalf("speed=%q, want %q", game.speed, want)
		}
	}
	sync(true, "2")
	if err := store.SetGameSpeed("serial", 5); err != nil {
		t.Fatal(err)
	}
	sync(true, "5")
	// Leaving local mode puts a game still running back to normal.
	if err := r.SyncGameCode(context.Background(), "serial", false); err != nil {
		t.Fatal(err)
	}
	if game.speed != "" || len(game.folder()) != 0 {
		t.Fatalf("official mode kept speed %q and files %v", game.speed, game.folder())
	}
}

// failingGameCode is a runner whose game code cannot be installed.
type failingGameCode struct{ fakeRunner }

func (*failingGameCode) SyncGameCode(context.Context, string, bool) error {
	return errors.New("no library")
}

func TestGameModsReportGameCodeThatWasNotInstalled(t *testing.T) {
	backend, _ := url.Parse("http://127.0.0.1:1")
	h := newHandler(t, &failingGameCode{}, backend)
	if err := h.syncGameCode(context.Background(), "serial", false); err == nil || err.Error() != "game code not installed: no library" {
		t.Fatalf("error=%v", err)
	}
}
