package control

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/battle"
)

// The local PvP engine host (native/pvp) replaces the game's Yaha library in
// local mode. The real, patched Yaha library is kept next to it under
// battle.LoaderDependency and loaded as its dependency. Hash checks use the
// real library, wherever it currently is.

func loaderDependencyPath(library string) string {
	return path.Join(path.Dir(library), battle.LoaderDependency)
}

// effectiveLibrary returns the path and hash of the real Yaha library and
// whether the PvP engine host currently stands in its place.
func (r *NativeRunner) effectiveLibrary(ctx context.Context, serial, library string, source, target string) (string, string, bool, error) {
	hash, err := r.remoteHash(ctx, serial, library)
	if err != nil {
		return library, "", false, err
	}
	if hash == source || hash == target {
		return library, hash, false, nil
	}
	dependency := loaderDependencyPath(library)
	if _, err := r.shell(ctx, serial, "test -f "+shellQuote(dependency)); err != nil {
		return library, hash, false, nil
	}
	real, err := r.remoteHash(ctx, serial, dependency)
	if err != nil {
		return library, hash, false, err
	}
	return dependency, real, true, nil
}

// loaderCurrent reports whether the installed engine host is this build's.
func (r *NativeRunner) loaderCurrent(ctx context.Context, serial, library string) bool {
	_, expected := battle.Loader()
	if expected == "" {
		return true
	}
	hash, err := r.remoteHash(ctx, serial, library)
	return err == nil && hash == expected
}

// installPvpLoader puts the engine host in front of the patched library at
// `library`, which must hold the patched build (or the engine host already).
func (r *NativeRunner) installPvpLoader(ctx context.Context, serial, library, target string) error {
	data, expected := battle.Loader()
	if data == nil {
		r.step("local", "Local PvP is unavailable in this build")
		return nil
	}
	dependency := loaderDependencyPath(library)
	hash, err := r.remoteHash(ctx, serial, library)
	if err != nil {
		return err
	}
	if hash == expected {
		if err := r.checkHash(ctx, serial, dependency, target); err == nil {
			return nil
		}
	}
	r.step("local", "Installing the local PvP engine")
	if hash == target {
		if err := r.writeLibrary(ctx, serial, library, dependency); err != nil {
			return err
		}
	}
	if err := r.checkHash(ctx, serial, dependency, target); err != nil {
		return fmt.Errorf("PvP engine dependency: %w", err)
	}
	work := filepath.Join(r.cfg.Runtime.RuntimeDirectory, "android-patch")
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	local := filepath.Join(work, "libptcgp_pvp.so")
	if err := os.WriteFile(local, data, 0600); err != nil {
		return err
	}
	remote := "/data/local/tmp/libptcgp_pvp.so.ptcgp"
	if _, err := r.adb(ctx, serial, "push", local, remote); err != nil {
		return err
	}
	if err := r.writeLibrary(ctx, serial, remote, library); err != nil {
		return err
	}
	_, _ = r.shell(ctx, serial, "rm -f "+shellQuote(remote))
	fix := "chown system:system " + shellQuote(library) + " " + shellQuote(dependency) +
		"; chmod 755 " + shellQuote(library) + " " + shellQuote(dependency) +
		"; restorecon " + shellQuote(library) + " " + shellQuote(dependency) + " >/dev/null 2>&1; true"
	if _, err := r.shell(ctx, serial, fix); err != nil {
		return err
	}
	return r.checkHash(ctx, serial, library, expected)
}

// removePvpLoader deletes the renamed library once the original is restored.
func (r *NativeRunner) removePvpLoader(ctx context.Context, serial, library string) error {
	_, err := r.shell(ctx, serial, "rm -f "+shellQuote(loaderDependencyPath(library)))
	return err
}

// configurePvpTunnel maps the device's engine link port to this device's
// listener in the panel process. Child-process servers have no shared PvP
// hub, so the tunnel is only set when servers are hosted in the panel.
func (r *NativeRunner) configurePvpTunnel(ctx context.Context, serial string) error {
	if HostServer == nil {
		return nil
	}
	if data, _ := battle.Loader(); data == nil {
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

// PvpLoaderStale reports whether the device carries an engine host older
// than this build's (or none while local mode is applied), so launching an
// account sets local mode up again and the game loads the current library.
func (r *NativeRunner) PvpLoaderStale(ctx context.Context) bool {
	if HostServer == nil {
		return false
	}
	if data, _ := battle.Loader(); data == nil {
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
	return !r.loaderCurrent(ctx, serial, library)
}

// PvpLoaderStale checks the selected device.
func (m *MultiRunner) PvpLoaderStale(ctx context.Context) bool {
	device, ok := m.devices[m.selected].(interface{ PvpLoaderStale(context.Context) bool })
	return ok && device.PvpLoaderStale(ctx)
}
