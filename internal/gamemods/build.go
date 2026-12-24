package gamemods

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

// Report is the result of one modification in a build.
type Report struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// Indexes are the asset and master indexes of a build.
type Indexes struct {
	Asset  string `json:"asset"`
	Master string `json:"master"`
}

// Manifest describes a build (written by the desktop application).
type Manifest struct {
	Engine        int                        `json:"engine"`
	Base          Indexes                    `json:"base"`
	Index         Indexes                    `json:"index"`
	Files         []string                   `json:"files"`
	Originals     []string                   `json:"originals"`
	Modifications []Report                   `json:"modifications"`
	Constraints   map[string]json.RawMessage `json:"constraints"`
}

// Limits returns the pack limits of the build.
func (m Manifest) Limits() Limits {
	l := OfficialLimits()
	if raw, ok := m.Constraints["boosters"]; ok {
		var c Limits
		if json.Unmarshal(raw, &c) == nil {
			if len(c.PackCounts) > 0 {
				l.PackCounts = c.PackCounts
			}
			if c.MaxCards > l.MaxCards {
				l.MaxCards = c.MaxCards
			}
		}
	}
	return l
}

var (
	engineMu sync.Mutex
	engines  = map[string]string{}
)

// engine returns the build engine version of the desktop application, part
// of the build cache key.
func engine(ctx context.Context, exe string) (string, error) {
	engineMu.Lock()
	defer engineMu.Unlock()
	info, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	key := exe + "|" + info.ModTime().String()
	if v, ok := engines[key]; ok {
		return v, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "import", "gamemods", "version")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("the desktop application cannot build game modifications: %w", err)
	}
	var v struct {
		Engine int `json:"engine"`
	}
	if err := json.Unmarshal(out, &v); err != nil || v.Engine == 0 {
		return "", fmt.Errorf("the desktop application cannot build game modifications")
	}
	engines[key] = fmt.Sprint(v.Engine)
	return engines[key], nil
}

func buildID(engine string, cfg configuration.Config, settings Settings) (string, error) {
	request, err := json.Marshal(map[string]any{
		"engine": engine, "asset": cfg.Client.AndroidAssetAladdinHash, "master": cfg.Client.MasterMemoryAladdinHash, "modifications": settings.enabled(),
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(request)
	return hex.EncodeToString(sum[:8]), nil
}

func (s *Store) buildDir(id string) string { return filepath.Join(s.dir, "builds", id) }

// Manifest returns a cached build.
func (s *Store) Manifest(id string) (Manifest, error) {
	var m Manifest
	err := readJSON(filepath.Join(s.buildDir(id), "manifest.json"), &m)
	return m, err
}

// cachedBuild returns the id of the build of settings for cfg if it exists.
func (s *Store) cachedBuild(ctx context.Context, cfg configuration.Config, settings Settings) (string, bool) {
	exe, err := provision.ImporterExecutable(cfg.ProgramDir())
	if err != nil {
		return "", false
	}
	v, err := engine(ctx, exe)
	if err != nil {
		return "", false
	}
	id, err := buildID(v, cfg, settings)
	if err != nil {
		return "", false
	}
	_, err = s.Manifest(id)
	return id, err == nil
}

// build returns the build of settings for the game version of cfg, made by
// the desktop application from the originals (read from source the first
// time).
func (s *Store) build(ctx context.Context, cfg configuration.Config, source android.Source, settings Settings, step func(string)) (string, Manifest, error) {
	exe, err := provision.ImporterExecutable(cfg.ProgramDir())
	if err != nil {
		return "", Manifest{}, err
	}
	v, err := engine(ctx, exe)
	if err != nil {
		return "", Manifest{}, err
	}
	id, err := buildID(v, cfg, settings)
	if err != nil {
		return "", Manifest{}, err
	}
	if m, err := s.Manifest(id); err == nil {
		return id, m, nil
	}
	final := s.buildDir(id)
	stage := final + ".pending"
	_ = os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return "", Manifest{}, err
	}
	defer os.RemoveAll(stage)
	mods, err := s.buildModifications(settings)
	if err != nil {
		return "", Manifest{}, err
	}
	request := filepath.Join(s.dir, "builds", id+".request.json")
	defer os.Remove(request)
	if err := writeJSON(request, map[string]any{
		"originals":     filepath.Join(s.dir, "originals"),
		"assetIndex":    cfg.Client.AndroidAssetAladdinHash,
		"masterIndex":   cfg.Client.MasterMemoryAladdinHash,
		"modifications": mods,
	}); err != nil {
		return "", Manifest{}, err
	}
	apks, _ := json.Marshal(source.APKs)
	useSU := "0"
	if source.UseSU {
		useSU = "1"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "import", "gamemods", "build", request, stage, "embedded:"+source.ABI)
	hideWindow(cmd)
	cmd.Env = append(os.Environ(), "PTCGP_ADB_SERIAL="+source.Serial, "PTCGP_SOURCE_ROOT="+source.Root, "PTCGP_USE_SU="+useSU, "PTCGP_APKS="+string(apks))
	cmd.WaitDelay = 3 * time.Second
	var diagnostics strings.Builder
	cmd.Stderr = &diagnostics
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", Manifest{}, err
	}
	if err := cmd.Start(); err != nil {
		return "", Manifest{}, err
	}
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		var event struct {
			Phase string `json:"phase"`
			ID    string `json:"id"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || step == nil {
			continue
		}
		switch event.Phase {
		case "originals":
			step("Reading the original game files")
		case "modification":
			step("Building modification " + event.ID)
		case "write":
			step("Writing the modified game files")
		}
	}
	if err := cmd.Wait(); err != nil {
		message := strings.TrimSpace(diagnostics.String())
		if message == "" {
			message = err.Error()
		}
		return "", Manifest{}, fmt.Errorf("game modification build failed: %s", message)
	}
	var m Manifest
	if err := readJSON(filepath.Join(stage, "manifest.json"), &m); err != nil {
		return "", Manifest{}, fmt.Errorf("game modification build: %w", err)
	}
	_ = os.RemoveAll(final)
	if err := os.Rename(stage, final); err != nil {
		return "", Manifest{}, err
	}
	return id, m, nil
}
