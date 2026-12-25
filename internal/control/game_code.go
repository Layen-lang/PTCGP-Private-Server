package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamemods"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

// Game code (package nativemods, built from native/android): when a device
// needs any game module, the loader stands in place of the game's Yaha
// library, the real library (official, or patched in local mode) is kept
// next to it as nativemods.Dependency, and each module sits beside them.
// Without any module, the real library keeps its own name.
//
// The modules a device needs: local PvP in local mode, and the game code of
// every enabled code modification (gamemods.Definition.Native), in local and
// official mode alike.
//
// New files are written beside their target and renamed over it, so a game
// still running keeps the libraries it has loaded; the change applies when
// the game starts again.

// legacyModules are files earlier builds put next to the game library.
var legacyModules = []string{"libptcgp_auto.so"}

func dependencyPath(library string) string {
	return path.Join(path.Dir(library), nativemods.Dependency)
}

// effectiveLibrary returns the path and hash of the real Yaha library and
// whether a library (the loader, or an earlier build's) stands in its place.
func (r *NativeRunner) effectiveLibrary(ctx context.Context, serial, library string, source, target string) (string, string, bool, error) {
	hash, err := r.remoteHash(ctx, serial, library)
	if err != nil {
		return library, "", false, err
	}
	if hash == source || hash == target {
		return library, hash, false, nil
	}
	dependency := dependencyPath(library)
	if _, err := r.shell(ctx, serial, "test -f "+shellQuote(dependency)); err != nil {
		return library, hash, false, nil
	}
	real, err := r.remoteHash(ctx, serial, dependency)
	if err != nil {
		return library, hash, false, err
	}
	return dependency, real, true, nil
}

// gameModules lists the modules the device serial needs, local telling
// whether it is in local mode.
func (r *NativeRunner) gameModules(serial string, local bool) ([]string, error) {
	var modules, missing []string
	wanted := gamemods.ForConfig(r.cfg).NativeModules(serial, local)
	if local {
		wanted = append([]string{nativemods.PvP}, wanted...)
	}
	for _, name := range wanted {
		if nativemods.Available(name) {
			modules = append(modules, name)
		} else if name != nativemods.PvP {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return modules, fmt.Errorf("game code unavailable in this build: %s", strings.Join(missing, ", "))
	}
	return modules, nil
}

// SyncGameCode brings the device's game code to what it needs; local tells
// whether the device is in local mode, whose setup is done.
func (r *NativeRunner) SyncGameCode(ctx context.Context, serial string, local bool) error {
	return errors.Join(r.SyncGameSpeed(ctx, serial, local), r.syncModules(ctx, serial, local))
}

// gameSpeedProperty is the system property the game speed module reads
// several times a second (native/android/mods/speed). It lasts until the
// device restarts, which also ends local mode.
const gameSpeedProperty = "debug.ptcgp.speed"

// SyncGameSpeed gives the device the speed of its applied modifications; a
// game that runs with the module takes it at once. Outside local mode the
// property is cleared, for a game still running from before.
func (r *NativeRunner) SyncGameSpeed(ctx context.Context, serial string, local bool) error {
	value := ""
	if speed := gamemods.ForConfig(r.cfg).GameSpeed(serial, local); speed > 1 {
		value = strconv.Itoa(speed)
	}
	if _, err := r.shell(ctx, serial, "setprop "+gameSpeedProperty+" "+shellQuote(value)); err != nil {
		return fmt.Errorf("game speed not set: %w", err)
	}
	return nil
}

func (r *NativeRunner) syncModules(ctx context.Context, serial string, local bool) error {
	modules, unavailable := r.gameModules(serial, local)
	m, err := r.manifest(false)
	if err != nil {
		return err
	}
	real := m.SourceSHA256
	if local {
		real = m.TargetSHA256
	}
	library, err := r.libraryPath(ctx, serial, r.cfg.Patch.Library)
	if err != nil {
		return err
	}
	// Android may load the game's libraries straight from its APK: until
	// something needs the library in its folder, that folder is empty.
	extracted, err := r.libraryExtracted(ctx, serial, library)
	if err != nil {
		return err
	}
	if !extracted {
		if len(modules) == 0 {
			return unavailable
		}
		r.step(modeStep(local), "Extracting the game library")
		if library, err = r.ensureLibraryPath(ctx, serial, r.cfg.Patch.Library); err != nil {
			return err
		}
	}
	folder, dependency := path.Dir(library), dependencyPath(library)
	hash, err := r.remoteHash(ctx, serial, library)
	if err != nil {
		return err
	}
	front := hash != real
	if front {
		// Only the real library may be kept: an earlier loader or module
		// must never be taken for it.
		if kept, err := r.remoteHash(ctx, serial, dependency); err != nil || kept != real {
			return fmt.Errorf("the game library is missing behind the game code; switch modes again or reinstall the game")
		}
	}

	// Modules: this build's wanted ones, and nothing else.
	present, err := r.moduleFiles(ctx, serial, folder)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, name := range modules {
		data, expected := nativemods.Module(name)
		file := path.Join(folder, nativemods.ModuleFile(name))
		keep[path.Base(file)] = true
		if current, err := r.remoteHash(ctx, serial, file); err == nil && current == expected {
			continue
		}
		r.step(modeStep(local), "Installing game code: "+name)
		if err := r.placeLibrary(ctx, serial, data, file, expected); err != nil {
			return fmt.Errorf("game code %s: %w", name, err)
		}
	}
	var remove []string
	for _, file := range present {
		if !keep[file] {
			remove = append(remove, shellQuote(path.Join(folder, file)))
		}
	}
	if len(remove) > 0 {
		if _, err := r.shell(ctx, serial, "rm -f "+strings.Join(remove, " ")); err != nil {
			return err
		}
	}

	// The loader, in front of the real library while any module is there.
	if len(modules) == 0 {
		if front {
			if _, err := r.shell(ctx, serial, "mv -f "+shellQuote(dependency)+" "+shellQuote(library)); err != nil {
				return err
			}
			if err := r.checkHash(ctx, serial, library, real); err != nil {
				return err
			}
		}
		if _, err := r.shell(ctx, serial, "rm -f "+shellQuote(dependency)); err != nil {
			return err
		}
		return unavailable
	}
	loader, expected := nativemods.Loader()
	if hash == expected {
		return unavailable
	}
	if !front {
		if _, err := r.shell(ctx, serial, "cp "+shellQuote(library)+" "+shellQuote(dependency)+" && "+libraryRights(dependency)); err != nil {
			return err
		}
		if err := r.checkHash(ctx, serial, dependency, real); err != nil {
			return fmt.Errorf("game library copy: %w", err)
		}
	}
	r.step(modeStep(local), "Installing the game code loader")
	if err := r.placeLibrary(ctx, serial, loader, library, expected); err != nil {
		return err
	}
	return unavailable
}

func modeStep(local bool) string {
	if local {
		return "local"
	}
	return "online"
}

// moduleFiles lists the module files (this build's naming or an earlier
// one's) in the game's library folder.
func (r *NativeRunner) moduleFiles(ctx context.Context, serial, folder string) ([]string, error) {
	out, err := r.shell(ctx, serial, "ls "+shellQuote(folder))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		legacy := false
		for _, l := range legacyModules {
			legacy = legacy || name == l
		}
		if nativemods.IsModuleFile(name) || legacy {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	return files, nil
}

// gameCodeCurrent reports whether the device has this build's loader and
// modules for local mode.
func (r *NativeRunner) gameCodeCurrent(ctx context.Context, serial, library string) bool {
	modules, _ := r.gameModules(serial, true)
	if len(modules) == 0 {
		return true
	}
	if _, expected := nativemods.Loader(); !r.hashIs(ctx, serial, library, expected) {
		return false
	}
	for _, name := range modules {
		_, expected := nativemods.Module(name)
		if !r.hashIs(ctx, serial, path.Join(path.Dir(library), nativemods.ModuleFile(name)), expected) {
			return false
		}
	}
	return true
}

func (r *NativeRunner) hashIs(ctx context.Context, serial, file, expected string) bool {
	hash, err := r.remoteHash(ctx, serial, file)
	return err == nil && hash == expected
}

// libraryRights gives a file in the game's library folder the owner, mode
// and SELinux label of the game's own libraries.
func libraryRights(file string) string {
	return "(chown system:system " + shellQuote(file) + "; chmod 755 " + shellQuote(file) +
		"; restorecon " + shellQuote(file) + " >/dev/null 2>&1; true)"
}

// placeLibrary writes data beside target and renames it over target.
func (r *NativeRunner) placeLibrary(ctx context.Context, serial string, data []byte, target, expected string) error {
	work := filepath.Join(r.cfg.Runtime.RuntimeDirectory, "android-patch")
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	name := path.Base(target)
	local := filepath.Join(work, name)
	if err := os.WriteFile(local, data, 0600); err != nil {
		return err
	}
	remote := "/data/local/tmp/" + name + ".ptcgp"
	if _, err := r.adb(ctx, serial, "push", local, remote); err != nil {
		return err
	}
	next := target + ".ptcgp"
	command := "cp " + shellQuote(remote) + " " + shellQuote(next) + " && " + libraryRights(next)
	if _, err := r.shell(ctx, serial, command); err != nil {
		return err
	}
	_, _ = r.shell(ctx, serial, "rm -f "+shellQuote(remote))
	if err := r.checkHash(ctx, serial, next, expected); err != nil {
		return err
	}
	if _, err := r.shell(ctx, serial, "mv -f "+shellQuote(next)+" "+shellQuote(target)); err != nil {
		return err
	}
	return r.checkHash(ctx, serial, target, expected)
}

// SyncGameCode syncs the device serial.
func (m *MultiRunner) SyncGameCode(ctx context.Context, serial string, local bool) error {
	device, ok := m.devices[serial].(interface {
		SyncGameCode(context.Context, string, bool) error
	})
	if !ok {
		return nil
	}
	return device.SyncGameCode(ctx, serial, local)
}

// SyncGameSpeed syncs the game speed of the device serial.
func (m *MultiRunner) SyncGameSpeed(ctx context.Context, serial string, local bool) error {
	device, ok := m.devices[serial].(interface {
		SyncGameSpeed(context.Context, string, bool) error
	})
	if !ok {
		return nil
	}
	return device.SyncGameSpeed(ctx, serial, local)
}

// GameCodeStale reports whether the device in local mode lacks this build's
// game code, so launching an account sets local mode up again and the game
// loads the current libraries.
func (r *NativeRunner) GameCodeStale(ctx context.Context) bool {
	if HostServer == nil {
		return false
	}
	serial, err := r.discover(ctx)
	if err != nil {
		return false
	}
	library, err := r.libraryPath(ctx, serial, r.cfg.Patch.Library)
	if err != nil {
		return false
	}
	return !r.gameCodeCurrent(ctx, serial, library)
}

// GameCodeStale checks the selected device.
func (m *MultiRunner) GameCodeStale(ctx context.Context) bool {
	device, ok := m.devices[m.selected].(interface{ GameCodeStale(context.Context) bool })
	return ok && device.GameCodeStale(ctx)
}

// configurePvpTunnel maps the device's engine link port to this device's
// listener in the panel process. Child-process servers have no shared PvP
// hub, so the tunnel is only set when servers are hosted in the panel.
func (r *NativeRunner) configurePvpTunnel(ctx context.Context, serial string) error {
	if HostServer == nil || !nativemods.Available(nativemods.PvP) {
		return nil
	}
	port, err := battle.Default().EnginePort(serial)
	if err != nil {
		return err
	}
	device := "tcp:" + strconv.Itoa(battle.EngineDevicePort)
	_, err = r.adb(ctx, serial, "reverse", device, "tcp:"+strconv.Itoa(port))
	return err
}

func (r *NativeRunner) removePvpTunnel(ctx context.Context, serial, reverses string) error {
	if HostServer != nil {
		battle.Default().CloseEngine(serial)
	}
	device := "tcp:" + strconv.Itoa(battle.EngineDevicePort)
	if !strings.Contains(reverses, device+" ") {
		return nil
	}
	_, err := r.adb(ctx, serial, "reverse", "--remove", device)
	return err
}
