package control

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

type masterAsset struct {
	Hash      string
	Content   uint64
	Size      uint64
	Encrypted bool
}
type deluxePatch struct {
	RemotePath     string `json:"remotePath"`
	BackupPath     string `json:"backupPath"`
	OriginalSHA256 string `json:"originalSHA256"`
	LocalSHA256    string `json:"localSHA256"`
}

// masterMemoryAsset reads the bounded ALI2 index used by the installed game.
func masterMemoryAsset(data []byte) (masterAsset, error) {
	bad := fmt.Errorf("invalid installed master-data index")
	u16 := func(p int) (uint16, error) {
		if p < 0 || p > len(data)-2 {
			return 0, bad
		}
		return binary.LittleEndian.Uint16(data[p : p+2]), nil
	}
	u32 := func(p int) (uint32, error) {
		if p < 0 || p > len(data)-4 {
			return 0, bad
		}
		return binary.LittleEndian.Uint32(data[p : p+4]), nil
	}
	u64 := func(p int) (uint64, error) {
		if p < 0 || p > len(data)-8 {
			return 0, bad
		}
		return binary.LittleEndian.Uint64(data[p : p+8]), nil
	}
	if len(data) < 8 || string(data[4:8]) != "ALI2" {
		return masterAsset{}, bad
	}
	start, e := u32(0)
	if e != nil {
		return masterAsset{}, e
	}
	delta, e := u32(int(start))
	if e != nil {
		return masterAsset{}, e
	}
	base := int(start)
	vt := base - int(int32(delta))
	vector := func(field int) (int, error) {
		off, e := u16(vt + 4 + field*2)
		if e != nil {
			return 0, e
		}
		p := base + int(off)
		offset, e := u32(p)
		return p + int(offset), e
	}
	rows, e := vector(0)
	if e != nil {
		return masterAsset{}, e
	}
	names, e := vector(2)
	if e != nil {
		return masterAsset{}, e
	}
	count, e := u32(rows)
	if e != nil {
		return masterAsset{}, e
	}
	n, e := u32(names)
	if e != nil || n != count || n > 100000 {
		return masterAsset{}, bad
	}
	for i := 0; i < int(count); i++ {
		p := names + 4 + i*4
		off, e := u32(p)
		if e != nil {
			return masterAsset{}, e
		}
		p += int(off)
		size, e := u32(p)
		if e != nil || p < 0 || p > len(data)-4 || int(size) > len(data)-p-4 {
			return masterAsset{}, bad
		}
		if string(data[p+4:p+4+int(size)]) != "MasterMemory.bytes" {
			continue
		}
		p = rows + 4 + i*48
		content, e := u64(p)
		if e != nil {
			return masterAsset{}, e
		}
		hash, e := u64(p + 16)
		if e != nil {
			return masterAsset{}, e
		}
		bytes, e := u64(p + 24)
		if e != nil || bytes == 0 || bytes > 128*1024*1024 {
			return masterAsset{}, bad
		}
		key, e := u64(p + 32)
		if e != nil {
			return masterAsset{}, e
		}
		return masterAsset{Hash: fmt.Sprintf("%016x", hash), Content: content, Size: bytes, Encrypted: key != 0}, nil
	}
	return masterAsset{}, fmt.Errorf("installed index has no MasterMemory.bytes")
}

func (r *NativeRunner) deluxeManifest() string {
	return filepath.Join(r.cfg.Runtime.RuntimeDirectory, "deluxe-packs.json")
}

func (r *NativeRunner) readRootFile(ctx context.Context, serial, filename string) ([]byte, error) {
	command := "if [ \"$(id -u)\" = 0 ]; then cat " + shellQuote(filename) + "; else su -c " + shellQuote("stty -onlcr 2>/dev/null; cat "+shellQuote(filename)) + "; fi"
	return r.commands.Run(ctx, "adb", "-s", serial, "exec-out", command)
}

func (r *NativeRunner) writeMasterCopy(ctx context.Context, serial, source, target string) error {
	temporary := target + ".ptcgp-tmp"
	_, err := r.shell(ctx, serial, "cp -f "+shellQuote(source)+" "+shellQuote(temporary)+" && chmod 644 "+shellQuote(temporary)+" && mv -f "+shellQuote(temporary)+" "+shellQuote(target))
	return err
}

func (r *NativeRunner) applyDeluxePacks(ctx context.Context, serial string) error {
	if err := r.restoreDeluxePacks(ctx, serial); err != nil {
		return err
	}
	cfg := r.cfg
	cfg.Android.Serial = serial
	source, err := android.Inspect(ctx, r.commands, cfg)
	if err != nil {
		return err
	}
	revision := cfg.Client.MasterMemoryAladdinHash
	if !regexp.MustCompile("^[0-9a-f]{16}$").MatchString(revision) {
		return fmt.Errorf("invalid master-data revision")
	}
	index, err := r.readRootFile(ctx, serial, path.Join(source.Root, "Sharin.Resources/aladin/index", revision[:2], revision+".aladin"))
	if err != nil {
		return err
	}
	asset, err := masterMemoryAsset(index)
	if err != nil {
		return err
	}
	if !asset.Encrypted {
		return fmt.Errorf("unsupported unencrypted master-data asset")
	}
	remote := path.Join(source.Root, "Sharin.Resources/aladin/blob", asset.Hash[:2], asset.Hash+".aladin")
	original, err := r.readRootFile(ctx, serial, remote)
	if err != nil {
		return fmt.Errorf("Deluxe pack override requires the cached master-data asset: %w", err)
	}
	if uint64(len(original)) != asset.Size {
		return fmt.Errorf("installed master-data asset size differs")
	}
	work := filepath.Join(r.cfg.Runtime.RuntimeDirectory, "deluxe-packs")
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	originalFile := filepath.Join(work, "master.original.aladin")
	localFile := filepath.Join(work, "master.local.aladin")
	reportFile := filepath.Join(work, "patch-report.json")
	if err := os.WriteFile(originalFile, original, 0600); err != nil {
		return err
	}
	desktop := os.Getenv("PTCGP_DESKTOP_EXE")
	if desktop == "" {
		desktop = filepath.Join(r.cfg.ProgramDir(), provision.DesktopExecutable)
	}
	if _, err := r.commands.Run(ctx, desktop, "import", "patch-deluxe-packs", fmt.Sprintf("%016x", asset.Content), originalFile, localFile, reportFile); err != nil {
		return err
	}
	patched, err := os.ReadFile(localFile)
	if err != nil {
		return err
	}
	if len(patched) != len(original) {
		return fmt.Errorf("Deluxe override changed the installed asset size")
	}
	originalHash, err := fileSHA256(originalFile)
	if err != nil {
		return err
	}
	localHash, err := fileSHA256(localFile)
	if err != nil {
		return err
	}
	if originalHash == localHash {
		return fmt.Errorf("master data is already modified without a restoration receipt")
	}
	plan := deluxePatch{RemotePath: remote, BackupPath: remoteBackupDir + "/master-" + originalHash + ".original", OriginalSHA256: originalHash, LocalSHA256: localHash}
	if err := r.validateDeluxePatch(plan); err != nil {
		return err
	}
	if err := r.checkHash(ctx, serial, remote, originalHash); err != nil {
		return err
	}
	if _, err := r.shell(ctx, serial, "mkdir -p "+shellQuote(remoteBackupDir)+" && (test -e "+shellQuote(plan.BackupPath)+" || cp "+shellQuote(remote)+" "+shellQuote(plan.BackupPath)+")"); err != nil {
		return err
	}
	if err := r.checkHash(ctx, serial, plan.BackupPath, originalHash); err != nil {
		return err
	}
	// Persist the guarded rollback receipt before the first game-data write.
	if err := provision.WriteJSON(r.deluxeManifest(), plan); err != nil {
		return err
	}
	staged := remoteBackupDir + "/master-" + localHash + ".local"
	if err := r.pushRootFile(ctx, serial, localFile, staged, "644"); err != nil {
		return err
	}
	if err := r.checkHash(ctx, serial, staged, localHash); err != nil {
		return err
	}
	if err := r.writeMasterCopy(ctx, serial, staged, remote); err != nil {
		return err
	}
	return r.checkHash(ctx, serial, remote, localHash)
}

func (r *NativeRunner) validateDeluxePatch(plan deluxePatch) error {
	hex := regexp.MustCompile("^[0-9a-f]{64}$")
	blob := regexp.MustCompile("^[0-9a-f]{16}\\.aladin$")
	suffix := "/Android/data/" + r.cfg.Android.Package + "/files/Sharin.Resources/aladin/blob/"
	allowed := strings.HasPrefix(plan.RemotePath, "/sdcard"+suffix) || strings.HasPrefix(plan.RemotePath, "/storage/emulated/0"+suffix)
	if !allowed || path.Clean(plan.RemotePath) != plan.RemotePath || !blob.MatchString(path.Base(plan.RemotePath)) ||
		!hex.MatchString(plan.OriginalSHA256) || !hex.MatchString(plan.LocalSHA256) ||
		plan.OriginalSHA256 == plan.LocalSHA256 || plan.BackupPath != remoteBackupDir+"/master-"+plan.OriginalSHA256+".original" {
		return fmt.Errorf("invalid Deluxe pack restoration receipt")
	}
	return nil
}

func (r *NativeRunner) restoreDeluxePacks(ctx context.Context, serial string) error {
	data, err := os.ReadFile(r.deluxeManifest())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var plan deluxePatch
	if err := json.Unmarshal(data, &plan); err != nil {
		return err
	}
	if err := r.validateDeluxePatch(plan); err != nil {
		return err
	}
	hash, err := r.remoteHash(ctx, serial, plan.RemotePath)
	if err != nil {
		return err
	}
	if hash != plan.OriginalSHA256 {
		if hash != plan.LocalSHA256 {
			return fmt.Errorf("master data changed outside local mode; refusing to overwrite it")
		}
		if err := r.checkHash(ctx, serial, plan.BackupPath, plan.OriginalSHA256); err != nil {
			return err
		}
		if _, err := r.adb(ctx, serial, "shell", "am", "force-stop", r.cfg.Android.Package); err != nil {
			return err
		}
		r.step("rollback", "Restoring original Deluxe pack availability")
		if err := r.writeMasterCopy(ctx, serial, plan.BackupPath, plan.RemotePath); err != nil {
			return err
		}
		if err := r.checkHash(ctx, serial, plan.RemotePath, plan.OriginalSHA256); err != nil {
			return err
		}
	}
	return os.Remove(r.deluxeManifest())
}

// Preference changes are saved immediately; the next Open account or Local
// action applies them so changing a setting cannot interrupt an active battle.
func (r *NativeRunner) DeluxePacksEnabled() bool { return r.cfg.Runtime.ReopenDeluxePacks }
func (r *NativeRunner) DeluxePacksPending() bool {
	_, err := os.Stat(r.deluxeManifest())
	return (r.cfg.Runtime.ReopenDeluxePacks && err != nil) || (!r.cfg.Runtime.ReopenDeluxePacks && err == nil)
}
func (r *NativeRunner) SetDeluxePacksEnabled(enabled bool) error {
	if !filepath.IsAbs(r.root) {
		return fmt.Errorf("installation root unavailable")
	}
	file := filepath.Join(r.root, configuration.LocalName)
	value := map[string]any{}
	if data, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if value == nil {
		value = map[string]any{}
	}
	runtime, ok := value["runtime"].(map[string]any)
	if !ok {
		if value["runtime"] != nil {
			return fmt.Errorf("invalid runtime overrides")
		}
		runtime = map[string]any{}
		value["runtime"] = runtime
	}
	runtime["reopenDeluxePacks"] = enabled
	if err := provision.WriteJSON(file, value); err != nil {
		return err
	}
	r.cfg.Runtime.ReopenDeluxePacks = enabled
	return nil
}
func (m *MultiRunner) DeluxePacksEnabled() bool { return m.base.DeluxePacksEnabled() }
func (m *MultiRunner) DeluxePacksPending() bool {
	if device, ok := m.devices[m.selected].(*NativeRunner); ok {
		return device.DeluxePacksPending()
	}
	return false
}
func (m *MultiRunner) SetDeluxePacksEnabled(enabled bool) error {
	if err := m.base.SetDeluxePacksEnabled(enabled); err != nil {
		return err
	}
	for _, device := range m.devices {
		if native, ok := device.(*NativeRunner); ok {
			native.cfg.Runtime.ReopenDeluxePacks = enabled
		}
	}
	return nil
}
func (h *Handler) deluxePacksSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil || input.Enabled == nil {
		writeJSON(w, 400, map[string]string{"error": "Expected an enabled boolean"})
		return
	}
	if !h.tryStartOperation("content") {
		writeJSON(w, 409, map[string]string{"error": "Another operation is in progress"})
		return
	}
	defer h.finishOperation()
	h.runnerMu.Lock()
	defer h.runnerMu.Unlock()
	runner, ok := h.runner.(interface{ SetDeluxePacksEnabled(bool) error })
	if !ok {
		writeJSON(w, 501, map[string]string{"error": "Local content settings unavailable"})
		return
	}
	if err := runner.SetDeluxePacksEnabled(*input.Enabled); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	h.statusMu.Lock()
	h.last.ReopenDeluxePacks = *input.Enabled
	h.statusMu.Unlock()
	writeJSON(w, 200, map[string]bool{"enabled": *input.Enabled})
}
func (h *Handler) contentEnabled() bool {
	if runner, ok := h.runner.(interface{ DeluxePacksEnabled() bool }); ok {
		return runner.DeluxePacksEnabled()
	}
	return false
}
