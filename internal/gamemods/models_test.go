package gamemods

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ortFile writes a small file with the ONNX Runtime identifier.
func ortFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("\x14\x00\x00\x00ORTM"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func customAI(model, sum string) Settings {
	raw, _ := json.Marshal(CustomBattleAISettings{Model: model, SHA256: sum})
	return Settings{Modifications: map[string]Entry{CustomBattleAI: {Enabled: true, Settings: raw}}}
}

func TestImportedModelsAreKeptByContent(t *testing.T) {
	src := t.TempDir()
	s := Open(t.TempDir())
	a, err := s.ImportModel(ortFile(t, src, "ppo2 run.ort", "first"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "ppo2 run.ort" || len(a.SHA256) != 64 {
		t.Fatalf("imported %+v", a)
	}
	// The same content again: the same model.
	again, err := s.ImportModel(ortFile(t, t.TempDir(), "copy.ort", "first"))
	if err != nil || again.Name != a.Name {
		t.Fatalf("reimport %+v, %v", again, err)
	}
	// Another content under the same name: a numbered name.
	b, err := s.ImportModel(ortFile(t, t.TempDir(), "ppo2 run.ort", "second"))
	if err != nil || b.Name != "ppo2 run-2.ort" {
		t.Fatalf("second %+v, %v", b, err)
	}
	if got := s.Models(); len(got) != 2 {
		t.Fatalf("models %+v", got)
	}
	if err := s.DeleteModel(b.Name); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteModel("../settings.json"); err == nil {
		t.Fatal("a path outside the models folder was accepted")
	}
	if got := s.Models(); len(got) != 1 || got[0].Name != a.Name {
		t.Fatalf("after delete %+v", got)
	}
}

func TestOnlyORTModelsAreImported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, []byte("\x08\x07\x12\x07pytorch"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.TempDir()).ImportModel(path); err == nil || !strings.Contains(err.Error(), "ONNX Runtime") {
		t.Fatalf("error %v", err)
	}
}

func TestCustomBattleAISettings(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for name, ok := range map[string]bool{
		"ppo2.ort":         true,
		"ppo2 run-2.ort":   true,
		"":                 false,
		"../battle.ort":    false,
		"model.onnx":       false,
		`dir\model.ort`:    false,
		".hidden.ort":      false,
		"x" + sum + ".ort": true,
	} {
		if err := customAI(name, sum).Validate(); (err == nil) != ok {
			t.Errorf("%q: error %v, want valid %v", name, err, ok)
		}
	}
	if err := customAI("ppo2.ort", "nope").Validate(); err == nil {
		t.Error("an invalid fingerprint was accepted")
	}
	// Local mode only.
	s := customAI("ppo2.ort", sum)
	e := s.Modifications[CustomBattleAI]
	e.Official = true
	s.Modifications[CustomBattleAI] = e
	if err := s.Validate(); err == nil {
		t.Error("the custom battle AI was allowed in official mode")
	}
}

func TestBuildGetsTheChosenModelPath(t *testing.T) {
	s := Open(t.TempDir())
	m, err := s.ImportModel(ortFile(t, t.TempDir(), "ours.ort", "weights"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := customAI(m.Name, m.SHA256).normalized()
	if err != nil {
		t.Fatal(err)
	}
	mods, err := s.buildModifications(settings)
	if err != nil {
		t.Fatal(err)
	}
	got := mods[0]["settings"].(map[string]any)
	if got["path"] != filepath.Join(s.modelsDir(), m.Name) || got["sha256"] != m.SHA256 {
		t.Fatalf("settings sent to the build %+v", got)
	}
	// The cache key does not depend on where the models folder is.
	if strings.Contains(string(settings.Modifications[CustomBattleAI].Settings), "path") {
		t.Fatal("the stored settings hold a path")
	}
	// A model replaced on disk is refused rather than built.
	if err := os.WriteFile(filepath.Join(s.modelsDir(), m.Name), []byte("\x14\x00\x00\x00ORTMother"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.buildModifications(settings); err == nil {
		t.Fatal("a changed model file was built")
	}
}
