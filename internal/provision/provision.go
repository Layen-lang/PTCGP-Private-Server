// Package provision publishes complete local data generations. Import details
// stay behind Prepare; consumers only resolve a validated generation.
package provision

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamerev"
)

const converter = "rust-texture-v1"

type State struct {
	Phase     string `json:"phase"`
	Message   string `json:"message"`
	Ready     bool   `json:"ready"`
	Busy      bool   `json:"busy"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	Serial    string `json:"serial,omitempty"`
	Error     string `json:"error,omitempty"`
	// Usable is set while the previous data stays in use during an update.
	Usable bool `json:"usable,omitempty"`
}

type Manager struct {
	mu            sync.RWMutex
	state         State
	cfg           configuration.Config
	root, program string
}

func New(cfg configuration.Config, root, program string) *Manager {
	// "restoring" is the start-up check of an existing installation; a real
	// preparation starts with "checking".
	return &Manager{cfg: cfg, root: root, program: program, state: State{Phase: "restoring", Message: "Chargement des données", Busy: true}}
}
func (m *Manager) Status() State { m.mu.RLock(); defer m.mu.RUnlock(); return m.state }

// Config is the configuration of the prepared data.
func (m *Manager) Config() configuration.Config { m.mu.RLock(); defer m.mu.RUnlock(); return m.cfg }

// Restore makes a complete local generation available without contacting ADB.
// Android compatibility is checked separately before local mode is enabled.
func (m *Manager) Restore() (prepared configuration.Config, err error) {
	m.mu.RLock()
	cfg, program := m.cfg, m.program
	m.mu.RUnlock()
	// A new manager is busy "restoring". Without usable data (a first launch)
	// that must end here, or the import that follows is refused as a second
	// preparation.
	defer func() {
		if err != nil {
			m.mu.Lock()
			m.state.Busy = false
			m.mu.Unlock()
		}
	}()
	prepared, err = Resolve(cfg, program)
	if err != nil {
		return cfg, err
	}
	if cleanupErr := cleanupGeneration(filepath.Dir(filepath.Dir(prepared.Data.Images))); cleanupErr != nil {
		slog.Warn("completed import cleanup failed", "error", cleanupErr)
	}
	if cleanupErr := pruneOldGenerations(generationRoot(cfg), filepath.Base(filepath.Dir(filepath.Dir(prepared.Data.Images)))); cleanupErr != nil {
		slog.Warn("old generation cleanup failed", "error", cleanupErr)
	}
	var receipt receipt
	if err = readJSON(filepath.Join(filepath.Dir(filepath.Dir(prepared.Data.Images)), "receipt.json"), &receipt); err != nil {
		return cfg, err
	}
	m.mu.Lock()
	m.state = State{Phase: "ready", Message: "Installation prête", Ready: true, Completed: len(receipt.Images), Total: len(receipt.Images), Serial: prepared.Android.Serial}
	m.mu.Unlock()
	return prepared, nil
}
func (m *Manager) set(phase, message string) {
	m.mu.Lock()
	m.state.Phase = phase
	m.state.Message = message
	m.mu.Unlock()
}

type fileRecord struct {
	Hash     string `json:"hash"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}
type receipt struct {
	MasterKey string                `json:"masterKey,omitempty"`
	Key       string                `json:"key"`
	Files     map[string]fileRecord `json:"files"`
	Images    map[string]string     `json:"images"`
}
type imageItem struct {
	Output   string     `json:"output"`
	Category string     `json:"category"`
	Source   string     `json:"source"`
	Blobs    []string   `json:"blobs"`
	Crop     *imageCrop `json:"crop,omitempty"`
}

// imageCrop cuts one sprite out of an atlas texture. It is omitted from
// items without one, so their identities stay those of earlier releases.
type imageCrop struct {
	X            int `json:"x"`
	Y            int `json:"y"`
	Width        int `json:"width"`
	Height       int `json:"height"`
	CanvasWidth  int `json:"canvasWidth"`
	CanvasHeight int `json:"canvasHeight"`
	Left         int `json:"left"`
	Top          int `json:"top"`
}
type imagePlan struct {
	Outputs []imageItem                `json:"outputs"`
	Blobs   map[string]json.RawMessage `json:"blobs"`
}

type imageBlob struct {
	Address string `json:"address"`
	Content string `json:"content"`
	Blob    string `json:"blob"`
	Bytes   int64  `json:"bytes"`
	Key     uint64 `json:"key"`
}

// Image identities must not depend on the field order chosen by the profile
// writer. Keep the two earlier encodings for receipts already on disk.
func imageIdentities(item imageItem, blobs map[string]json.RawMessage) ([]string, error) {
	canonical := []any{converter, item}
	oldOrder := []any{converter, item}
	newOrder := []any{converter, item}
	for _, hash := range item.Blobs {
		row, ok := blobs[hash]
		if !ok {
			return nil, fmt.Errorf("missing image dependency %s", hash)
		}
		var blob imageBlob
		if err := json.Unmarshal(row, &blob); err != nil {
			return nil, err
		}
		// A map is encoded with sorted keys, regardless of JSON input order.
		canonical = append(canonical, map[string]any{
			"address": blob.Address, "blob": blob.Blob, "bytes": blob.Bytes,
			"content": blob.Content, "key": blob.Key,
		})
		oldOrder = append(oldOrder, blob)
		newOrder = append(newOrder, struct {
			Address string `json:"address"`
			Blob    string `json:"blob"`
			Bytes   int64  `json:"bytes"`
			Content string `json:"content"`
			Key     uint64 `json:"key"`
		}{blob.Address, blob.Blob, blob.Bytes, blob.Content, blob.Key})
	}
	result := make([]string, 0, 3)
	for _, value := range [][]any{canonical, oldOrder, newOrder} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		result = append(result, digest(encoded))
	}
	return result, nil
}

func matchesImageIdentity(want string, identities []string) bool {
	for _, identity := range identities {
		if want == identity {
			return true
		}
	}
	return false
}

func digest(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func readJSON(path string, target any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, target)
}
func WriteJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".publish-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
func safePath(root, relative string) (string, error) {
	if !filepath.IsLocal(relative) || strings.ContainsAny(relative, ":\\") || filepath.ToSlash(filepath.Clean(relative)) != relative {
		return "", fmt.Errorf("unsafe manifest path %q", relative)
	}
	return filepath.Join(root, filepath.FromSlash(relative)), nil
}
func fileHash(path string) (fileRecord, error) {
	f, e := os.Open(path)
	if e != nil {
		return fileRecord{}, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return fileRecord{}, e
	}
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return fileRecord{}, e
	}
	return fileRecord{hex.EncodeToString(h.Sum(nil)), info.Size(), info.ModTime().UnixNano()}, nil
}

// firstInvalidFile checks a generation's files concurrently. Thousands of
// metadata lookups dominate startup on Windows, where they parallelize well.
// It returns an invalid relative path, or "" when every file is valid.
func firstInvalidFile(base string, files map[string]fileRecord) string {
	type job struct {
		rel  string
		want fileRecord
	}
	jobs := make(chan job)
	var invalid string
	var once sync.Once
	stop := make(chan struct{})
	var wg sync.WaitGroup
	workers := min(max(runtime.NumCPU(), 4), 16)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				p, e := safePath(base, j.rel)
				if e != nil || !validFile(p, j.want) {
					once.Do(func() { invalid = j.rel; close(stop) })
				}
			}
		}()
	}
feed:
	for rel, want := range files {
		select {
		case jobs <- job{rel, want}:
		case <-stop:
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return invalid
}

func validFile(path string, want fileRecord) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != want.Size {
		return false
	}
	if info.ModTime().UnixNano() == want.Modified {
		return true
	}
	got, err := fileHash(path)
	return err == nil && got.Hash == want.Hash
}

// reusedRecord avoids reading an unchanged hard link again. A copied file has
// a new modification time and is hashed before it can enter the receipt.
func reusedRecord(path string, previous fileRecord) (fileRecord, error) {
	info, err := os.Stat(path)
	if err == nil && info.Size() == previous.Size && info.ModTime().UnixNano() == previous.Modified {
		return previous, nil
	}
	return fileHash(path)
}
func generationRoot(cfg configuration.Config) string {
	return filepath.Join(cfg.DataRoot(), "data", "generations")
}
func loadReceipt(root, key string) (receipt, error) {
	var r receipt
	if len(key) != 64 || strings.Trim(key, "0123456789abcdef") != "" {
		return r, fmt.Errorf("invalid data generation")
	}
	e := readJSON(filepath.Join(root, key, "receipt.json"), &r)
	if e == nil && r.Key != key {
		e = fmt.Errorf("generation identity differs")
	}
	return r, e
}

// generationKey identifies the data of one game revision. Images follow the
// image rules, so a change of rules prepares the data again.
func generationKey(rev gamerev.Revision) string {
	identity, _ := json.Marshal(struct {
		Revision  gamerev.Revision
		Rules     string
		Converter string
	}{rev, gamerev.ImageRules, converter})
	return digest(identity)
}

// Resolve requires the generation of the applied game profile.
func Resolve(cfg configuration.Config, program string) (configuration.Config, error) {
	if !cfg.HasGame() {
		return cfg, android.ErrNotPrepared
	}
	key := generationKey(cfg.Game)
	root := generationRoot(cfg)
	r, err := loadReceipt(root, key)
	if err != nil {
		return cfg, fmt.Errorf("data preparation required: %w", err)
	}
	if len(r.Files) == 0 {
		return cfg, fmt.Errorf("empty data generation")
	}
	if rel := firstInvalidFile(filepath.Join(root, key), r.Files); rel != "" {
		return cfg, fmt.Errorf("data file needs repair: %s", rel)
	}
	cfg.Data.MasterData = filepath.Join(root, key, "master", "output")
	cfg.Data.Images = filepath.Join(root, key, "images", "images")
	return cfg, nil
}

// ModIndexes, when set, lists the indexes of game modification builds and
// the release indexes they replace.
var ModIndexes func(cfg configuration.Config) gamerev.ModIndexes

func modIndexes(cfg configuration.Config) gamerev.ModIndexes {
	if ModIndexes == nil {
		return gamerev.ModIndexes{}
	}
	return ModIndexes(cfg)
}

func device(source android.Source) (gamerev.Device, gamerev.Shell) {
	return gamerev.Device{Root: source.Root, Version: source.Version, VersionCode: source.VersionCode, APKs: source.APKs}, android.Shell{Source: source}
}

// Update describes the game revision found on a device.
type Update struct {
	// Available is true when the device runs another revision than the
	// prepared data (or when no data was prepared).
	Available bool `json:"available"`
	// Kind is "content" (new game data for the same game build), "game"
	// (a new game build) or "first" (nothing prepared yet).
	Kind     string           `json:"kind,omitempty"`
	Prepared gamerev.Revision `json:"prepared"`
	Detected gamerev.Revision `json:"detected"`
	Serial   string           `json:"serial,omitempty"`
}

// Check reads the revision the device runs and compares it with the prepared
// data. It changes nothing.
func Check(ctx context.Context, cfg configuration.Config) (Update, error) {
	u := Update{Prepared: cfg.Game}
	source, err := android.Probe(ctx, android.SystemRunner(), cfg)
	if err != nil {
		return u, err
	}
	u.Serial = source.Serial
	dev, sh := device(source)
	u.Detected, err = gamerev.ReadRevision(ctx, sh, dev, cfg.Android.Package, cfg.Game, modIndexes(cfg))
	if err != nil {
		return u, err
	}
	switch {
	case !cfg.HasGame():
		u.Available, u.Kind = true, "first"
	case !u.Detected.SameAPK(cfg.Game):
		u.Available, u.Kind = true, "game"
	case u.Detected != cfg.Game:
		u.Available, u.Kind = true, "content"
	}
	return u, nil
}

// Prepare is serialized and cancellable; a failed attempt never changes active.json.
func (m *Manager) Prepare(ctx context.Context, serial string) (cfg configuration.Config, err error) {
	m.mu.Lock()
	if m.state.Busy {
		m.mu.Unlock()
		return m.cfg, fmt.Errorf("preparation already running")
	}
	// Data already prepared stays usable when an update fails.
	usable := m.state.Ready || m.state.Usable
	m.state = State{Phase: "checking", Message: "Vérification du jeu et de l’émulateur", Busy: true, Usable: usable}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.state.Busy = false
		if err != nil {
			m.state.Ready = m.state.Usable
			m.state.Phase = "blocked"
			m.state.Error = err.Error()
			m.state.Message = "Préparation interrompue"
		} else {
			m.state.Ready = true
			m.state.Completed = m.state.Total
			m.state.Phase = "ready"
			m.state.Message = "Installation prête"
		}
	}()
	cfg = m.cfg
	if serial != "" {
		cfg.Android.Serial = serial
	}
	source, err := android.Probe(ctx, android.SystemRunner(), cfg)
	if err != nil {
		return cfg, err
	}
	cfg.Android.Serial = source.Serial
	m.mu.Lock()
	m.state.Serial = source.Serial
	m.mu.Unlock()
	dev, sh := device(source)
	rev, err := gamerev.ReadRevision(ctx, sh, dev, cfg.Android.Package, cfg.Game, modIndexes(cfg))
	if err != nil {
		return cfg, err
	}
	var previousProfile *gamerev.Profile
	if active, e := configuration.ActiveGame(cfg.DataRoot()); e == nil {
		previousProfile = &active
	}
	if previousProfile == nil || !previousProfile.Revision.SameAPK(rev) {
		m.set("checking", "Lecture du nouveau jeu installé")
	}
	profile, err := gamerev.Derive(ctx, sh, dev, rev, previousProfile)
	if err != nil {
		return cfg, err
	}
	if profile.Client.SDKVersion != cfg.Protocol {
		return cfg, fmt.Errorf("this game version uses protocol %s and this server implements %s; install the server update for this game version", profile.Client.SDKVersion, cfg.Protocol)
	}
	cfg = cfg.WithGame(profile)
	if err = cfg.ValidateGame(); err != nil {
		return cfg, err
	}
	if ready, e := Resolve(cfg, m.program); e == nil {
		if cleanupErr := cleanupGeneration(filepath.Dir(filepath.Dir(ready.Data.Images))); cleanupErr != nil {
			slog.Warn("completed import cleanup failed", "error", cleanupErr)
		}
		if err = m.activate(cfg, generationKey(rev)); err != nil {
			return cfg, err
		}
		return ready, nil
	}
	key := generationKey(rev)
	m.set("checking", "Lecture de l’index des ressources du jeu")
	assets, err := gamerev.ReadAssetIndex(ctx, sh, dev, rev)
	if err != nil && android.RestoreIndex != nil {
		relative := path.Join("Sharin.Resources", "Default", "index", rev.Asset[:2], rev.Asset+".aladin")
		if android.RestoreIndex(ctx, android.SystemRunner(), cfg, source, relative) == nil {
			assets, err = gamerev.ReadAssetIndex(ctx, sh, dev, rev)
		}
	}
	if err != nil {
		return cfg, fmt.Errorf("read the game asset index: %w", err)
	}
	built, ids, err := gamerev.BuildImages(assets)
	if err != nil {
		return cfg, err
	}
	plan, err := toPlan(built)
	if err != nil {
		return cfg, err
	}
	index, err := json.Marshal(ids)
	if err != nil {
		return cfg, err
	}
	root := generationRoot(cfg)
	stage := filepath.Join(root, key+".pending")
	final := filepath.Join(root, key)
	if err = os.MkdirAll(stage, 0700); err != nil {
		return cfg, err
	}
	var previous struct {
		Key string `json:"key"`
	}
	_ = readJSON(filepath.Join(root, "active.json"), &previous)
	old, _ := loadReceipt(root, previous.Key)
	newReceipt := receipt{Key: key, Files: map[string]fileRecord{}, Images: map[string]string{}}
	var checkpoint receipt
	_ = readJSON(filepath.Join(stage, "checkpoint.json"), &checkpoint)
	if checkpoint.Key != key {
		checkpoint = receipt{}
	}
	masterKey := digest([]byte("master-v1:" + cfg.Client.MasterMemoryAladdinHash + ":" + cfg.Client.AndroidAssetAladdinHash))
	masterReady := false
	for _, candidate := range []struct {
		root    string
		receipt receipt
	}{{stage, checkpoint}, {filepath.Join(root, previous.Key), old}} {
		if candidate.receipt.MasterKey != masterKey {
			continue
		}
		valid := true
		count := 0
		for rel, record := range candidate.receipt.Files {
			if !strings.HasPrefix(rel, "master/output/") {
				continue
			}
			p, e := safePath(candidate.root, rel)
			if e != nil || !validFile(p, record) {
				valid = false
				break
			}
			count++
		}
		if !valid || count == 0 {
			continue
		}
		for rel, record := range candidate.receipt.Files {
			if !strings.HasPrefix(rel, "master/output/") {
				continue
			}
			target, e := safePath(stage, rel)
			if e != nil {
				return cfg, e
			}
			if candidate.root != stage {
				if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
					return cfg, e
				}
				if _, e = os.Stat(target); e == nil {
					if e = os.Remove(target); e != nil {
						return cfg, e
					}
				}
				if e = copyFile(filepath.Join(candidate.root, filepath.FromSlash(rel)), target); e != nil {
					return cfg, e
				}
				record, e = reusedRecord(target, record)
				if e != nil {
					return cfg, e
				}
			}
			newReceipt.Files[rel] = record
		}
		masterReady = true
		newReceipt.MasterKey = masterKey
		break
	}
	// Keep outputs as an empty JSON array when every image can be reused. The
	// native importer deserializes this field into a Rust Vec, which rejects null.
	delta := imagePlan{Outputs: []imageItem{}, Blobs: map[string]json.RawMessage{}}
	for _, item := range plan.Outputs {
		target, e := safePath(filepath.Join(stage, "images", "images"), item.Output)
		if e != nil {
			return cfg, e
		}
		identities, e := imageIdentities(item, plan.Blobs)
		if e != nil {
			return cfg, e
		}
		newReceipt.Images[item.Output] = identities[0]
		rel := "images/images/" + item.Output
		// Resume only images whose completion and identity were recorded.
		if matchesImageIdentity(checkpoint.Images[item.Output], identities) && validFile(target, checkpoint.Files[rel]) {
			newReceipt.Files[rel] = checkpoint.Files[rel]
			continue
		}
		// Reuse only validated completed files, never a partial import output.
		if matchesImageIdentity(old.Images[item.Output], identities) && validFile(filepath.Join(root, previous.Key, filepath.FromSlash(rel)), old.Files[rel]) {
			if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
				return cfg, e
			}
			if _, e = os.Stat(target); e == nil {
				if e = os.Remove(target); e != nil {
					return cfg, e
				}
			}
			if e = copyFile(filepath.Join(root, previous.Key, filepath.FromSlash(rel)), target); e != nil {
				return cfg, e
			}
			newReceipt.Files[rel], err = reusedRecord(target, old.Files[rel])
			if err != nil {
				return cfg, err
			}
			continue
		}
		delta.Outputs = append(delta.Outputs, item)
		for _, hash := range item.Blobs {
			delta.Blobs[hash] = plan.Blobs[hash]
		}
	}
	m.mu.Lock()
	m.state.Total = len(plan.Outputs)
	m.state.Completed = len(plan.Outputs) - len(delta.Outputs)
	m.mu.Unlock()
	if err = WriteJSON(filepath.Join(stage, "plan.json"), delta); err != nil {
		return cfg, err
	}
	if err = WriteJSON(filepath.Join(stage, "config.json"), cfg); err != nil {
		return cfg, err
	}
	importer, err := importerExecutable(m.program)
	if err != nil {
		return cfg, err
	}
	// The desktop application carries both readers and streams them to the device.
	reader := "embedded:" + source.ABI
	apks, _ := json.Marshal(source.APKs)
	useSU := "0"
	if source.UseSU {
		useSU = "1"
	}
	env := append(os.Environ(), "PTCGP_ADB_SERIAL="+source.Serial, "PTCGP_SOURCE_ROOT="+source.Root, "PTCGP_USE_SU="+useSU, "PTCGP_APKS="+string(apks))
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	for _, job := range []string{"master", "images"} {
		if job == "master" && masterReady {
			continue
		}
		if job == "images" && len(delta.Outputs) == 0 {
			continue
		}
		m.set(job, map[string]string{"master": "Extraction des données et des neuf langues", "images": "Création des images"}[job])
		cmd := exec.CommandContext(ctx, importer, append([]string{"import"}, job, filepath.Join(stage, "plan.json"), filepath.Join(stage, "config.json"), filepath.Join(stage, job), reader, strconv.Itoa(workers))...)
		hideWindow(cmd)
		cmd.Env = env
		cmd.WaitDelay = 3 * time.Second
		out, e := cmd.StdoutPipe()
		if e != nil {
			return cfg, e
		}
		var diagnostics strings.Builder
		cmd.Stderr = &diagnostics
		if e = cmd.Start(); e != nil {
			return cfg, e
		}
		defer cleanupReader(source, cmd.Process.Pid)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		for scanner.Scan() {
			line := scanner.Bytes()
			var fileEvent struct {
				Phase string
				Path  string
			}
			if json.Unmarshal(line, &fileEvent) == nil && fileEvent.Phase == "file" {
				rel := "images/images/" + fileEvent.Path
				target, e := safePath(stage, rel)
				if e != nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					return cfg, e
				}
				if _, known := newReceipt.Images[fileEvent.Path]; !known {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					return cfg, fmt.Errorf("unexpected imported file")
				}
				record, e := fileHash(target)
				if e != nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					return cfg, e
				}
				newReceipt.Files[rel] = record
				m.mu.Lock()
				m.state.Completed++
				m.mu.Unlock()
				if len(newReceipt.Files)%100 == 0 {
					if e = WriteJSON(filepath.Join(stage, "checkpoint.json"), newReceipt); e != nil {
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
						return cfg, e
					}
				}
			}
		}
		if e = scanner.Err(); e != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return cfg, e
		}
		if saveErr := WriteJSON(filepath.Join(stage, "checkpoint.json"), newReceipt); saveErr != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return cfg, saveErr
		}
		if e = cmd.Wait(); e != nil {
			return cfg, fmt.Errorf("%s import: %w: %s", job, e, diagnostics.String())
		}
		if job == "master" {
			if e = collectFiles(stage, "master/output", newReceipt.Files); e != nil {
				return cfg, e
			}
			newReceipt.MasterKey = masterKey
			if e = WriteJSON(filepath.Join(stage, "checkpoint.json"), newReceipt); e != nil {
				return cfg, e
			}
		}
	}
	m.set("validating", "Vérification des fichiers et du catalogue")
	if err = os.MkdirAll(filepath.Join(stage, "images", "images"), 0700); err != nil {
		return cfg, err
	}
	if err = os.WriteFile(filepath.Join(stage, "images", "images", "index.json"), index, 0600); err != nil {
		return cfg, err
	}
	for _, locale := range []string{"de_DE", "en_US", "es_ES", "fr_FR", "it_IT", "ja_JP", "ko_KR", "pt_BR", "zh_TW"} {
		if _, err = catalog.OpenLocale(filepath.Join(stage, "master", "output"), locale, "en_US"); err != nil {
			return cfg, err
		}
	}
	for _, item := range plan.Outputs {
		if _, err = os.Stat(filepath.Join(stage, "images", "images", filepath.FromSlash(item.Output))); err != nil {
			return cfg, err
		}
	}
	for _, sub := range []string{"master/output", "images/images"} {
		err = filepath.WalkDir(filepath.Join(stage, filepath.FromSlash(sub)), func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return nil
			}
			rel, e := filepath.Rel(stage, p)
			if e != nil {
				return e
			}
			rel = filepath.ToSlash(rel)
			if record, ok := newReceipt.Files[rel]; ok && validFile(p, record) {
				return nil
			}
			r, e := fileHash(p)
			if e != nil {
				return e
			}
			newReceipt.Files[rel] = r
			return nil
		})
		if err != nil {
			return cfg, err
		}
	}
	// The source revision is checked again before publishing.
	if again, e := gamerev.ReadRevision(ctx, sh, dev, cfg.Android.Package, rev, modIndexes(cfg)); e != nil || again != rev {
		return cfg, fmt.Errorf("the game data changed during the preparation; prepare it again")
	}
	if err = WriteJSON(filepath.Join(stage, gamerev.ProfileFile), profile); err != nil {
		return cfg, err
	}
	if err = WriteJSON(filepath.Join(stage, "receipt.json"), newReceipt); err != nil {
		return cfg, err
	}
	damaged := ""
	if _, e := os.Stat(final); e == nil {
		damaged = final + ".damaged-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if err = os.Rename(final, damaged); err != nil {
			return cfg, err
		}
	}
	if err = os.Rename(stage, final); err != nil {
		if damaged != "" {
			if restoreErr := os.Rename(damaged, final); restoreErr != nil {
				return cfg, fmt.Errorf("publish: %v; restore previous generation: %w", err, restoreErr)
			}
		}
		return cfg, err
	}
	if err = m.activate(cfg, key); err != nil {
		return cfg, err
	}
	if cleanupErr := cleanupGeneration(final); cleanupErr != nil {
		slog.Warn("completed import cleanup failed", "error", cleanupErr)
	}
	ready, err := Resolve(cfg, m.program)
	if err != nil {
		return cfg, err
	}
	if cleanupErr := pruneOldGenerations(root, key); cleanupErr != nil {
		slog.Warn("old generation cleanup failed", "error", cleanupErr)
	}
	return ready, nil
}

// toPlan converts the derived plan to the importer's input.
func toPlan(built gamerev.ImagePlan) (imagePlan, error) {
	plan := imagePlan{Outputs: make([]imageItem, 0, len(built.Outputs)), Blobs: map[string]json.RawMessage{}}
	for _, item := range built.Outputs {
		converted := imageItem{Output: item.Output, Category: item.Category, Source: item.Source, Blobs: item.Blobs}
		if item.Crop != nil {
			c := imageCrop(*item.Crop)
			converted.Crop = &c
		}
		plan.Outputs = append(plan.Outputs, converted)
	}
	for hash, blob := range built.Blobs {
		raw, err := json.Marshal(imageBlob(blob))
		if err != nil {
			return plan, err
		}
		plan.Blobs[hash] = raw
	}
	return plan, nil
}

// activate publishes a generation and its game profile to every process:
// the profile file sits in the generation, and active.json names it.
func (m *Manager) activate(cfg configuration.Config, key string) error {
	if err := WriteJSON(filepath.Join(generationRoot(cfg), "active.json"), map[string]string{"key": key}); err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
	return nil
}

// pruneOldGenerations keeps the published, validated generation. Pending and
// damaged directories are left untouched so an interrupted import can resume.
func pruneOldGenerations(root, keep string) error {
	var active struct {
		Key string `json:"key"`
	}
	if err := readJSON(filepath.Join(root, "active.json"), &active); err != nil || active.Key != keep {
		return fmt.Errorf("active generation changed before cleanup")
	}
	if r, err := loadReceipt(root, keep); err != nil || len(r.Files) == 0 {
		return fmt.Errorf("current generation is not validated")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == keep {
			continue
		}
		old, err := loadReceipt(root, name)
		if err != nil || len(old.Files) == 0 {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return fmt.Errorf("remove old generation %s: %w", name, err)
		}
	}
	return nil
}

// cleanupGeneration removes import-only files after a generation is complete.
// A pending generation keeps its checkpoint until publication succeeds.
func cleanupGeneration(directory string) error {
	paths := []string{
		"checkpoint.json", "plan.json", "config.json",
		filepath.Join("images", "stream-processing.json"),
		filepath.Join("images", "stream-report.json"),
		filepath.Join("master", "master-report.json"),
	}
	for i := 0; i < 8; i++ {
		paths = append(paths, filepath.Join("images", fmt.Sprintf("stream-manifest-%d.json", i)))
	}
	for _, relative := range paths {
		if err := os.Remove(filepath.Join(directory, relative)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove completed import file %s: %w", relative, err)
		}
	}
	return nil
}

// DesktopExecutable is the desktop application's file name. It contains the
// data importer and the Android readers.
const DesktopExecutable = "ptcgp-private-server.exe"

// ImporterExecutable returns the desktop application, which runs the data
// importer (and the game modification builds) in its "import" role.
func ImporterExecutable(program string) (string, error) { return importerExecutable(program) }

// importerExecutable returns the desktop application, which runs the data
// importer in its "import" role.
func importerExecutable(program string) (string, error) {
	for _, candidate := range []string{os.Getenv("PTCGP_DESKTOP_EXE"), filepath.Join(program, DesktopExecutable)} {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s is required to prepare game data", DesktopExecutable)
}

func cleanupReader(source android.Source, pid int) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prefix := "/data/local/tmp/ptcgp-stream-benchmark-" + strconv.Itoa(pid)
	paths := []string{prefix + ".bin", "/data/local/tmp/ptcgp-master-" + strconv.Itoa(pid) + ".bin"}
	for i := 0; i < 8; i++ {
		paths = append(paths, fmt.Sprintf("%s-%d.json", prefix, i), fmt.Sprintf("%s-%d.log", prefix, i))
	}
	for i := range paths {
		paths[i] = android.ShellQuote(paths[i])
	}
	command := "rm -f " + strings.Join(paths, " ")
	if source.UseSU {
		command = "su -c " + android.ShellQuote(command)
	}
	// Best effort after disconnect: these uniquely named temporary files contain
	// no key material or user data and a later import uses a different process ID.
	_, _ = android.SystemRunner().Run(ctx, "adb", "-s", source.Serial, "shell", command)
}

func copyFile(from, to string) error {
	if e := os.Link(from, to); e == nil {
		return nil
	}
	in, e := os.Open(from)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = io.Copy(out, in)
	closeErr := out.Close()
	if e != nil {
		return e
	}
	return closeErr
}

func (m *Manager) Fail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.Ready = m.state.Usable
	m.state.Busy = false
	m.state.Phase = "blocked"
	m.state.Error = err.Error()
}

// Configure selects a validated profile while no import is running.
func (m *Manager) Configure(cfg configuration.Config, program string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Busy {
		return fmt.Errorf("import already running")
	}
	m.cfg = cfg
	m.program = program
	return nil
}

func collectFiles(root, sub string, files map[string]fileRecord) error {
	return filepath.WalkDir(filepath.Join(root, filepath.FromSlash(sub)), func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		record, e := fileHash(p)
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		files[filepath.ToSlash(rel)] = record
		return nil
	})
}
