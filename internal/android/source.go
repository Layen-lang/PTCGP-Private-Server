package android

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamerev"
)

// SystemRunner uses the same hidden ADB process as the Android controller.
func SystemRunner() Runner { return commandRunner{} }

type Source struct {
	Serial      string   `json:"serial"`
	Version     string   `json:"version"`
	VersionCode int64    `json:"versionCode"`
	ABI         string   `json:"abi"`
	Root        string   `json:"root"`
	Library     string   `json:"library"`
	UseSU       bool     `json:"useSU"`
	APKs        []string `json:"apks"`
}

func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// InstalledVersion also works for an unsupported game, allowing the updater to
// find its matching server before local mode is enabled.
func InstalledVersion(ctx context.Context, runner Runner, cfg configuration.Config) (string, error) {
	serial, err := Discover(ctx, runner, cfg.Android.Serial, cfg.Android.Package)
	if err != nil {
		return "", err
	}
	out, err := runner.Run(ctx, "adb", "-s", serial, "shell", "dumpsys package "+ShellQuote(cfg.Android.Package))
	if err != nil {
		return "", err
	}
	match := regexp.MustCompile(`\bversionName=([^\s]+)`).FindSubmatch(out)
	if len(match) != 2 {
		return "", fmt.Errorf("game version unavailable")
	}
	return string(match[1]), nil
}

// RestoreIndex, when set, puts back a release index the game deleted after
// switching to the index of a game modification build (relative to the
// game's files folder). Inspect then accepts the device again.
var RestoreIndex func(ctx context.Context, runner Runner, cfg configuration.Config, source Source, relative string) error

// ErrNotPrepared reports that no game data was prepared yet.
var ErrNotPrepared = errors.New("the game data has not been prepared; prepare it from the application")

// Inspect is read-only (except for RestoreIndex). It checks the installed
// game against the prepared game profile before any server starts or routing
// changes, including when the caller uses the command line.
func Inspect(ctx context.Context, runner Runner, cfg configuration.Config) (Source, error) {
	if !cfg.HasGame() {
		return Source{}, ErrNotPrepared
	}
	s, err := Probe(ctx, runner, cfg)
	if err != nil {
		return s, err
	}
	return s, check(ctx, runner, cfg, s)
}

// Probe gathers the facts about the installed game without comparing them
// with a game profile: root access, version, APKs, native library, emulator
// architecture and the game's files folder.
func Probe(ctx context.Context, runner Runner, cfg configuration.Config) (Source, error) {
	var s Source
	serial, err := Discover(ctx, runner, cfg.Android.Serial, cfg.Android.Package)
	if err != nil {
		return s, err
	}
	s.Serial = serial
	call := func(command string) (string, error) {
		if s.UseSU {
			command = "su -c " + ShellQuote(command)
		}
		out, e := runner.Run(ctx, "adb", "-s", serial, "shell", command)
		return strings.TrimSpace(string(out)), e
	}
	uid, err := call("id -u")
	if err != nil || uid != "0" {
		s.UseSU = true
		uid, err = call("id -u")
	}
	if err != nil || uid != "0" {
		return s, fmt.Errorf("root access is required for local mode; enable root in your emulator")
	}
	details, err := call("dumpsys package " + ShellQuote(cfg.Android.Package))
	if err != nil {
		return s, err
	}
	m := regexp.MustCompile(`\bversionName=([^\s]+)`).FindStringSubmatch(details)
	if len(m) == 2 {
		s.Version = m[1]
	}
	if m := regexp.MustCompile(`\bversionCode=(\d+)`).FindStringSubmatch(details); len(m) == 2 {
		s.VersionCode, _ = strconv.ParseInt(m[1], 10, 64)
	}
	if s.Version == "" || s.VersionCode <= 0 {
		return s, fmt.Errorf("the game is not installed correctly")
	}
	apks, err := call("pm path " + ShellQuote(cfg.Android.Package))
	if err != nil {
		return s, err
	}
	for _, line := range strings.Split(apks, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "package:") {
			s.APKs = append(s.APKs, strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		}
	}
	if len(s.APKs) == 0 {
		return s, fmt.Errorf("game APKs are unavailable")
	}
	native := regexp.MustCompile(`\bnativeLibraryDir=([^\s]+)`).FindStringSubmatch(details)
	if len(native) == 2 {
		s.Library = path.Join(native[1], gamerev.PatchLibrary)
	} else {
		s.Library = path.Join(path.Dir(s.APKs[0]), "lib/arm64", gamerev.PatchLibrary)
	}
	// uname may report the translated game's architecture. Inspect a system ELF.
	elf, err := call("od -An -tu1 -j18 -N2 /system/bin/toybox")
	switch strings.Join(strings.Fields(elf), " ") {
	case "62 0":
		s.ABI = "x86_64"
	case "183 0":
		s.ABI = "aarch64"
	default:
		if err != nil {
			return s, err
		}
		return s, fmt.Errorf("unsupported emulator system architecture: %s", elf)
	}
	external, _ := call("printf %s \"$EXTERNAL_STORAGE\"")
	candidates := []string{path.Join(external, "Android/data", cfg.Android.Package, "files"), path.Join("/storage/emulated/0/Android/data", cfg.Android.Package, "files"), path.Join("/sdcard/Android/data", cfg.Android.Package, "files")}
	for _, candidate := range candidates {
		if !strings.HasPrefix(candidate, "/") {
			continue
		}
		if _, e := call("test -d " + ShellQuote(path.Join(candidate, "Sharin.Resources"))); e == nil {
			s.Root = candidate
			break
		}
	}
	if s.Root == "" {
		return s, fmt.Errorf("game resources are missing; finish downloading them in official mode")
	}
	return s, nil
}

// check compares an inspected game with the prepared game profile.
func check(ctx context.Context, runner Runner, cfg configuration.Config, s Source) error {
	call := func(command string) (string, error) {
		if s.UseSU {
			command = "su -c " + ShellQuote(command)
		}
		out, e := runner.Run(ctx, "adb", "-s", s.Serial, "shell", command)
		return strings.TrimSpace(string(out)), e
	}
	if s.Version != cfg.Game.AppVersion || s.VersionCode != cfg.Game.VersionCode {
		return &UpdateError{Installed: s.Version, Prepared: cfg.Game.AppVersion}
	}
	hash, err := call("sha256sum " + ShellQuote(s.Library))
	if err != nil {
		// Android can load native code directly from a split APK without
		// extracting it. Inspect the packaged bytes without modifying the device;
		// setupAndroid will materialize the library when applying the patch.
		if _, existsErr := call("test -f " + ShellQuote(s.Library)); existsErr == nil {
			return fmt.Errorf("game native library unavailable at %s: %w (%s)", s.Library, err, hash)
		}
		entry := "lib/arm64-v8a/" + cfg.Patch.Library
		found := false
		for _, apk := range s.APKs {
			if _, entryErr := call("unzip -l " + ShellQuote(apk) + " | grep -F -- " + ShellQuote(entry) + " >/dev/null 2>&1"); entryErr != nil {
				continue
			}
			hash, err = call("unzip -p " + ShellQuote(apk) + " " + ShellQuote(entry) + " | sha256sum")
			if err != nil {
				return fmt.Errorf("read game native library from %s: %w (%s)", apk, err, hash)
			}
			found = true
			break
		}
		if !found {
			return fmt.Errorf("game native library %s unavailable at %s and in installed APKs: %w", cfg.Patch.Library, s.Library, err)
		}
	}
	fields := strings.Fields(hash)
	if len(fields) > 0 && fields[0] != cfg.Patch.SourceSHA256 && fields[0] != cfg.Patch.TargetSHA256 {
		// In local mode the PvP engine host stands in front of the patched
		// library, which keeps the name nativemods.Dependency next to it.
		if real, err := call("sha256sum " + ShellQuote(path.Join(path.Dir(s.Library), "libptcgp_yaha.so"))); err == nil {
			fields = strings.Fields(real)
		}
	}
	if len(fields) == 0 || (fields[0] != cfg.Patch.SourceSHA256 && fields[0] != cfg.Patch.TargetSHA256) {
		return &UpdateError{Installed: s.Version, Prepared: cfg.Game.AppVersion}
	}
	for namespace, hash := range map[string]string{"aladin": cfg.Client.MasterMemoryAladdinHash, "Default": cfg.Client.AndroidAssetAladdinHash} {
		if len(hash) < 2 {
			return fmt.Errorf("invalid resource revision")
		}
		relative := path.Join("Sharin.Resources", namespace, "index", hash[:2], hash+".aladin")
		if _, err = call("test -r " + ShellQuote(path.Join(s.Root, relative))); err != nil && RestoreIndex != nil && RestoreIndex(ctx, runner, cfg, s, relative) == nil {
			_, err = call("test -r " + ShellQuote(path.Join(s.Root, relative)))
		}
		if err != nil {
			return fmt.Errorf("required game data revision is missing; finish the official game download")
		}
	}
	return nil
}

// UpdateError reports a game that changed since its data was prepared.
type UpdateError struct{ Installed, Prepared string }

func (e *UpdateError) Error() string {
	if e.Installed != e.Prepared {
		return fmt.Sprintf("the game was updated (%s, data prepared for %s); update the game data from the application", e.Installed, e.Prepared)
	}
	return "the game was updated; update the game data from the application"
}
