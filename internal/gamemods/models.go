package gamemods

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// CustomBattleAI is the id of the modification that replaces the game's
// battle AI model with a model imported on the panel.
const CustomBattleAI = "customBattleAI"

// MaxModelBytes bounds an imported model (the game's own is about 8 MB).
const MaxModelBytes = 512 << 20

// Model is a battle AI model imported on the panel, kept in
// data/game-mods/models under its name.
type Model struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	SHA256   string    `json:"sha256"`
	Imported time.Time `json:"imported"`
}

// CustomBattleAISettings are the settings of the custom battle AI: the
// chosen model, by name and content (a model imported again under the same
// name is another build).
type CustomBattleAISettings struct {
	Model  string `json:"model"`
	SHA256 string `json:"sha256"`
}

var (
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,95}\.ort$`)
	sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
	unsafeRun = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)
)

func normalizeCustomBattleAI(raw json.RawMessage) (json.RawMessage, error) {
	var s CustomBattleAISettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("invalid settings")
	}
	if s.Model == "" {
		return nil, fmt.Errorf("choose a model")
	}
	if !modelName.MatchString(s.Model) {
		return nil, fmt.Errorf("invalid model name %q", s.Model)
	}
	if !sha256Hex.MatchString(s.SHA256) {
		return nil, fmt.Errorf("invalid model fingerprint")
	}
	return json.Marshal(s)
}

func (s *Store) modelsDir() string { return filepath.Join(s.dir, "models") }

// isORT reports an ONNX Runtime model file (a flatbuffer with the ORTM
// identifier), as the game's battle AI model is.
func isORT(head []byte) bool { return len(head) >= 8 && bytes.Equal(head[4:8], []byte("ORTM")) }

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// Models lists the imported models, by name.
func (s *Store) Models() []Model {
	entries, err := os.ReadDir(s.modelsDir())
	if err != nil {
		return []Model{}
	}
	out := []Model{}
	for _, e := range entries {
		if e.IsDir() || !modelName.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(s.modelsDir(), e.Name())
		sum, size, err := fileSHA256(path)
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Model{Name: e.Name(), Size: size, SHA256: sum, Imported: info.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// importName is the name an imported file gets: its own, made safe, with
// the .ort extension.
func importName(src string) string {
	base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	base = strings.Trim(unsafeRun.ReplaceAllString(base, "_"), "._ -")
	if base == "" {
		base = "model"
	}
	if len(base) > 80 {
		base = base[:80]
	}
	return base + ".ort"
}

// ImportModel copies the model file at src (a path on this PC) to the
// models folder. A model with the same content is returned as it is;
// another one with the same name gets a numbered name.
func (s *Store) ImportModel(src string) (Model, error) {
	info, err := os.Stat(src)
	if err != nil {
		return Model{}, fmt.Errorf("model file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Model{}, errors.New("the model must be a file")
	}
	if info.Size() > MaxModelBytes {
		return Model{}, fmt.Errorf("the model is larger than %d MB", MaxModelBytes>>20)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return Model{}, fmt.Errorf("model file: %w", err)
	}
	if !isORT(data) {
		return Model{}, errors.New("not an ONNX Runtime model (.ort): export the model in the game's format first")
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	s.models.Lock()
	defer s.models.Unlock()
	for _, m := range s.Models() {
		if m.SHA256 == digest {
			return m, nil
		}
	}
	name := importName(src)
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(s.modelsDir(), name)); errors.Is(err, os.ErrNotExist) {
			break
		}
		name = fmt.Sprintf("%s-%d.ort", strings.TrimSuffix(importName(src), ".ort"), i)
	}
	if err := os.MkdirAll(s.modelsDir(), 0o700); err != nil {
		return Model{}, err
	}
	dst := filepath.Join(s.modelsDir(), name)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return Model{}, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return Model{}, err
	}
	return Model{Name: name, Size: int64(len(data)), SHA256: digest, Imported: time.Now().UTC()}, nil
}

// DeleteModel removes an imported model. A device keeps the build already
// installed; the next Apply with that model chosen fails until another is
// chosen.
func (s *Store) DeleteModel(name string) error {
	if !modelName.MatchString(name) {
		return fmt.Errorf("invalid model name %q", name)
	}
	s.models.Lock()
	defer s.models.Unlock()
	err := os.Remove(filepath.Join(s.modelsDir(), name))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no model %q", name)
	}
	return err
}

// buildModifications are the enabled modifications as sent to a build: the
// chosen custom battle AI model gets its path, after checking it is still
// the imported file the settings name.
func (s *Store) buildModifications(settings Settings) ([]map[string]any, error) {
	mods := settings.enabled()
	for _, m := range mods {
		if m["id"] != CustomBattleAI {
			continue
		}
		var c CustomBattleAISettings
		if err := json.Unmarshal(m["settings"].(json.RawMessage), &c); err != nil {
			return nil, fmt.Errorf("custom battle AI: invalid settings")
		}
		path := filepath.Join(s.modelsDir(), c.Model)
		sum, _, err := fileSHA256(path)
		if err != nil || sum != c.SHA256 {
			return nil, fmt.Errorf("custom battle AI: the model %q is no longer imported as chosen; choose a model again", c.Model)
		}
		settings := map[string]any{"model": c.Model, "sha256": c.SHA256, "path": path}
		m["settings"] = settings
	}
	return mods, nil
}
