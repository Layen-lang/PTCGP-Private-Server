package control

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

func TestMasterMemoryAssetRejectsMalformedIndex(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("not-an-index"), {0xff, 0xff, 0xff, 0xff, 'A', 'L', 'I', '2'}} {
		if _, err := masterMemoryAsset(b); err == nil {
			t.Fatal("accepted malformed asset index")
		}
	}
	b := make([]byte, 160)
	copy(b[4:], "ALI2")
	// Vtable at byte 8, object at 24, row vector at 40, name vector at 100.
	binary.LittleEndian.PutUint32(b[0:], 24)
	binary.LittleEndian.PutUint32(b[24:], 16)
	binary.LittleEndian.PutUint16(b[12:], 4)
	binary.LittleEndian.PutUint16(b[16:], 8)
	binary.LittleEndian.PutUint32(b[28:], 12) // row vector at 40
	binary.LittleEndian.PutUint32(b[32:], 68) // names vector at 100
	binary.LittleEndian.PutUint32(b[40:], 1)
	binary.LittleEndian.PutUint64(b[44:], 123)
	binary.LittleEndian.PutUint64(b[60:], 456)
	binary.LittleEndian.PutUint64(b[68:], 2048)
	binary.LittleEndian.PutUint64(b[76:], 1)
	binary.LittleEndian.PutUint32(b[100:], 1)
	binary.LittleEndian.PutUint32(b[104:], 8)
	binary.LittleEndian.PutUint32(b[112:], uint32(len("MasterMemory.bytes")))
	copy(b[116:], "MasterMemory.bytes")
	asset, err := masterMemoryAsset(b)
	if err != nil || asset.Hash != "00000000000001c8" || asset.Content != 123 || asset.Size != 2048 || !asset.Encrypted {
		t.Fatalf("incorrect master asset: %+v, %v", asset, err)
	}

	binary.LittleEndian.PutUint32(b[112:], 18)
	copy(b[116:], "MasterMemory.bytes")
	got, err := masterMemoryAsset(b)
	if err != nil || got.Content != 123 || got.Hash != "00000000000001c8" || got.Size != 2048 || !got.Encrypted {
		t.Fatalf("%+v: %v", got, err)
	}
	// A corrupted vector count must fail before attempting an out-of-bounds read.
	binary.LittleEndian.PutUint32(b[40:], 0xffffffff)
	if _, err := masterMemoryAsset(b); err == nil {
		t.Fatal("accepted corrupted row count")
	}
}

type deluxeRestoreRunner struct {
	current, backup, original string
	writes                    int
}

func (f *deluxeRestoreRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	if strings.Contains(call, "sha256sum") {
		hash := f.current
		if strings.Contains(call, ".original") {
			hash = f.backup
		}
		return []byte(hash + " file"), nil
	}
	if strings.Contains(call, "mv -f") {
		f.writes++
		f.current = f.original
	}
	return nil, nil
}
func TestDeluxeRestoreOnlyOverwritesItsOwnVerifiedPatch(t *testing.T) {
	for _, tc := range []struct {
		name, current, backup string
		wantErr               bool
		writes                int
	}{
		{"patched", "b", "a", false, 1}, {"already-original", "a", "a", false, 0},
		{"externally-changed", "c", "a", true, 0}, {"corrupt-backup", "b", "c", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := strings.Repeat("a", 64)
			local := strings.Repeat("b", 64)
			f := &deluxeRestoreRunner{current: strings.Repeat(tc.current, 64), backup: strings.Repeat(tc.backup, 64), original: orig}
			r := &NativeRunner{commands: f, cfg: configuration.Config{
				Android: configuration.Android{Package: "jp.pokemon.pokemontcgp"},
				Runtime: configuration.Runtime{RuntimeDirectory: t.TempDir()},
			}}
			plan := deluxePatch{
				RemotePath: "/sdcard/Android/data/jp.pokemon.pokemontcgp/files/Sharin.Resources/aladin/blob/1f/1fa22eff01c330ec.aladin",
				BackupPath: remoteBackupDir + "/master-" + orig + ".original", OriginalSHA256: orig, LocalSHA256: local,
			}
			if err := provision.WriteJSON(r.deluxeManifest(), plan); err != nil {
				t.Fatal(err)
			}
			err := r.restoreDeluxePacks(context.Background(), "phone")
			if (err != nil) != tc.wantErr || f.writes != tc.writes {
				t.Fatalf("err=%v writes=%d", err, f.writes)
			}
			_, stat := os.Stat(r.deluxeManifest())
			if tc.wantErr && stat != nil {
				t.Fatal("failed restoration discarded its receipt")
			}
			if !tc.wantErr && !os.IsNotExist(stat) {
				t.Fatal(fmt.Sprintf("successful restoration retained its receipt: %v", stat))
			}
		})
	}
}

func TestDeluxePreferencePreservesOtherLocalOverrides(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, configuration.LocalName)
	original := []byte("{\"android\":{\"serial\":\"usb\"},\"runtime\":{\"launcherAddress\":\"127.0.0.1:18080\",\"strictMetadata\":true}}")
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	r := &NativeRunner{root: root}
	for _, enabled := range []bool{true, false} {
		if err := r.SetDeluxePacksEnabled(enabled); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(file)
		var value map[string]any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		runtime := value["runtime"].(map[string]any)
		if value["android"].(map[string]any)["serial"] != "usb" || runtime["launcherAddress"] != "127.0.0.1:18080" || runtime["strictMetadata"] != true || runtime["reopenDeluxePacks"] != enabled || r.DeluxePacksEnabled() != enabled {
			t.Fatalf("unrelated local overrides changed: %s", data)
		}
	}
}

type deluxeSettingRunner struct {
	enabled bool
	actions int
}

func (r *deluxeSettingRunner) Status(context.Context) (Status, error) {
	return Status{Mode: "online"}, nil
}
func (r *deluxeSettingRunner) Action(context.Context, Action) (Status, error) {
	r.actions++
	return Status{}, nil
}
func (r *deluxeSettingRunner) DeluxePacksEnabled() bool           { return r.enabled }
func (r *deluxeSettingRunner) SetDeluxePacksEnabled(v bool) error { r.enabled = v; return nil }
func TestDeluxeToggleRequiresCSRFAndDoesNotRestartTheGame(t *testing.T) {
	runner := &deluxeSettingRunner{}
	backend, _ := url.Parse("http://127.0.0.1:8081")
	h, err := New(backend, runner)
	if err != nil {
		t.Fatal(err)
	}
	for _, authorized := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/control/deluxe-packs", strings.NewReader("{\"enabled\":true}"))
		if authorized {
			req.AddCookie(&http.Cookie{Name: "ptcgp_control_csrf", Value: h.csrf})
			req.Header.Set("X-Control-CSRF-Token", h.csrf)
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		want := http.StatusForbidden
		if authorized {
			want = http.StatusOK
		}
		if response.Code != want {
			t.Fatalf("status=%d want=%d body=%s", response.Code, want, response.Body.String())
		}
	}
	if !runner.enabled || runner.actions != 0 {
		t.Fatal("preference change restarted the game")
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/control/status", nil))
	var status Status
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || !status.ReopenDeluxePacks {
		t.Fatalf("preference not exposed in status: %s", response.Body.String())
	}
}
