package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/binarypatch"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/localtls"
)

const remoteBackupDir = "/data/local/tmp/ptcgp-private-server"
const remoteSystemCADir = "/data/local/tmp/ptcgp-system-cacerts"
const remoteConscryptCADir = "/data/local/tmp/ptcgp-conscrypt-cacerts"

type androidCAStore struct {
	target  string
	staging string
}

var legacyAndroidCAStore = androidCAStore{
	target:  "/system/etc/security/cacerts",
	staging: remoteSystemCADir,
}

var conscryptAndroidCAStore = androidCAStore{
	target:  "/apex/com.android.conscrypt/cacerts",
	staging: remoteConscryptCADir,
}

func fileSHA256(filename string) (string, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// SetupAndroid exposes the former verify/apply/rollback maintenance commands.
func (r *NativeRunner) SetupAndroid(ctx context.Context, action string) error {
	if action != "verify" && action != "apply" && action != "rollback" {
		return fmt.Errorf("unknown Android action %q", action)
	}
	serial, err := r.discover(ctx)
	if err != nil {
		return err
	}
	if err := r.setupAndroid(ctx, serial, action); err != nil {
		return err
	}
	if action == "rollback" {
		return r.clearPendingRollback()
	}
	return nil
}

func (r *NativeRunner) writeLibrary(ctx context.Context, serial, source, target string) error {
	command := "cat " + shellQuote(source) + " > " + shellQuote(target)
	if _, err := r.shell(ctx, serial, command); err == nil {
		return nil
	}
	_, err := r.adb(ctx, serial, "shell", "su system sh -c "+shellQuote(command))
	return err
}

func (r *NativeRunner) checkHash(ctx context.Context, serial, filename, expected string) error {
	hash, err := r.remoteHash(ctx, serial, filename)
	if err != nil {
		return err
	}
	if hash != expected {
		return fmt.Errorf("unexpected SHA-256 for %s: %s", filename, hash)
	}
	return nil
}

// libraryExtracted reports whether the library is in the game's library
// folder. Otherwise Android loads the official one from the game's APK.
func (r *NativeRunner) libraryExtracted(ctx context.Context, serial, library string) (bool, error) {
	out, err := r.shell(ctx, serial, "if test -f "+shellQuote(library)+"; then echo extracted; else echo packaged; fi")
	if err != nil {
		return false, err
	}
	switch out {
	case "extracted":
		return true, nil
	case "packaged":
		return false, nil
	}
	return false, fmt.Errorf("unexpected answer about %s: %s", library, out)
}

// ensureLibraryPath materializes native libraries that Android keeps inside a
// split APK. Some emulators extract them under lib/arm64 while others load
// them directly from split_config.arm64_v8a.apk.
func (r *NativeRunner) ensureLibraryPath(ctx context.Context, serial, library string) (string, error) {
	target, err := r.libraryPath(ctx, serial, library)
	if err != nil {
		return "", err
	}
	if _, err := r.shell(ctx, serial, "test -f "+shellQuote(target)); err == nil {
		return target, nil
	}

	out, err := r.adb(ctx, serial, "shell", "pm", "path", r.cfg.Android.Package)
	if err != nil {
		return "", err
	}
	entry := "lib/arm64-v8a/" + library
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "package:") {
			continue
		}
		apk := strings.TrimPrefix(strings.TrimSpace(line), "package:")
		if _, err := r.shell(ctx, serial, "unzip -l "+shellQuote(apk)+" | grep -F -- "+shellQuote(entry)+" >/dev/null 2>&1"); err != nil {
			continue
		}
		temporary := "/data/local/tmp/" + library + ".ptcgp-extracted"
		command := "unzip -p " + shellQuote(apk) + " " + shellQuote(entry) + " > " + shellQuote(temporary) +
			" && test -s " + shellQuote(temporary) +
			" && mkdir -p " + shellQuote(path.Dir(target)) +
			" && cat " + shellQuote(temporary) + " > " + shellQuote(target) +
			" && chown system:system " + shellQuote(target) +
			" && chmod 755 " + shellQuote(target) +
			" && (restorecon " + shellQuote(target) + " >/dev/null 2>&1 || true)" +
			"; result=$?; rm -f " + shellQuote(temporary) + "; exit $result"
		if _, err := r.shell(ctx, serial, command); err != nil {
			return "", err
		}
		return target, nil
	}
	return "", fmt.Errorf("native library %s is absent from the extracted directory and installed APKs", library)
}

// pushRootFile stages through shell-writable storage before copying into a
// root-owned directory. Some ADB daemons cannot push there directly.
func (r *NativeRunner) pushRootFile(ctx context.Context, serial, local, target, mode string) error {
	temporary := "/data/local/tmp/ptcgp-push-" + path.Base(target)
	if _, err := r.adb(ctx, serial, "push", local, temporary); err != nil {
		return err
	}
	command := "cp " + shellQuote(temporary) + " " + shellQuote(target) +
		" && chmod " + mode + " " + shellQuote(target) +
		"; result=$?; rm -f " + shellQuote(temporary) + "; exit $result"
	_, err := r.shell(ctx, serial, command)
	return err
}

// androidCAStores returns every trust store used by the connected Android
// release. Android 14 and newer prefer the updatable Conscrypt APEX store,
// while older releases and vendor TLS stacks still use the legacy system
// location. Installing into both when the APEX store is present keeps the
// routing compatible with either implementation.
func (r *NativeRunner) androidCAStores(ctx context.Context, serial string) []androidCAStore {
	stores := []androidCAStore{legacyAndroidCAStore}
	probe := "test -d " + shellQuote(conscryptAndroidCAStore.target) +
		" && test -n \"$(ls -A " + shellQuote(conscryptAndroidCAStore.target) + " 2>/dev/null)\""
	if _, err := r.shell(ctx, serial, probe); err == nil {
		stores = append(stores, conscryptAndroidCAStore)
	}
	return stores
}

func (r *NativeRunner) androidZygotePIDs(ctx context.Context, serial string) ([]string, error) {
	out, err := r.remember(serial+"|zygote", func() (string, error) {
		return r.shell(ctx, serial, "for name in zygote64 zygote; do pidof \"$name\" 2>/dev/null || true; done")
	})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var pids []string
	for _, field := range strings.Fields(out) {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 1 || seen[field] {
			continue
		}
		seen[field] = true
		pids = append(pids, field)
	}
	if len(pids) == 0 {
		return nil, fmt.Errorf("Android zygote process not found")
	}
	return pids, nil
}

func (r *NativeRunner) androidHasNsenter(ctx context.Context, serial string) bool {
	_, err := r.remember(serial+"|nsenter", func() (string, error) {
		return r.shell(ctx, serial, "command -v nsenter >/dev/null 2>&1")
	})
	return err == nil
}

// inMountNamespace prefixes a command so it runs in a process's mount
// namespace. Naming the namespace file is preferred: toybox 0.8.9 on
// LDPlayer 14 ignores -t and opens /proc/0/ns/mnt. The form is probed once per
// device, and -t stays the fallback for any nsenter without --mount=FILE.
func (r *NativeRunner) inMountNamespace(ctx context.Context, serial, pid string) string {
	_, err := r.remember(serial+"|nsenter-mount-file", func() (string, error) {
		return r.shell(ctx, serial, mountNamespaceFile(pid)+" true")
	})
	if err == nil {
		return mountNamespaceFile(pid)
	}
	return "nsenter -t " + pid + " -m --"
}

func mountNamespaceFile(pid string) string {
	return "nsenter --mount=/proc/" + pid + "/ns/mnt --"
}

func caStoreUnmountCommand(store androidCAStore) string {
	// The Conscrypt APEX is itself mounted at its target even in official
	// mode. Only remove a bind whose mountinfo root names our staging
	// directory; never unmount the underlying APEX.
	marker := path.Base(store.staging) + " " + store.target + " "
	// A failure is fine if the mount is gone meanwhile (unmounted by another
	// restoration of the same Android).
	return "if grep -F -q " + shellQuote(marker) + " /proc/self/mountinfo; then umount " + shellQuote(store.target) +
		" || ! grep -F -q " + shellQuote(marker) + " /proc/self/mountinfo; fi"
}

func (r *NativeRunner) unmountAndroidCAStores(ctx context.Context, serial string) error {
	var pids []string
	if r.androidHasNsenter(ctx, serial) {
		var err error
		pids, err = r.androidZygotePIDs(ctx, serial)
		if err != nil {
			return err
		}
	}
	for _, store := range []androidCAStore{legacyAndroidCAStore, conscryptAndroidCAStore} {
		command := caStoreUnmountCommand(store)
		for _, pid := range pids {
			inNamespace := r.inMountNamespace(ctx, serial, pid) + " sh -c " + shellQuote(command)
			if _, err := r.shell(ctx, serial, inNamespace); err != nil {
				return err
			}
		}
		if _, err := r.shell(ctx, serial, command); err != nil {
			return err
		}
	}
	return nil
}

func (r *NativeRunner) installAndroidCAStore(ctx context.Context, serial, caName string, store androidCAStore) error {
	hasNsenter := r.androidHasNsenter(ctx, serial)
	if store == conscryptAndroidCAStore && !hasNsenter {
		return fmt.Errorf("Android Conscrypt CA store requires nsenter")
	}
	prepare := "rm -rf " + shellQuote(store.staging) +
		" && mkdir -p " + shellQuote(store.staging) +
		" && cp -a " + shellQuote(store.target+"/.") + " " + shellQuote(store.staging+"/")
	if _, err := r.shell(ctx, serial, prepare); err != nil {
		return err
	}
	certificate := store.staging + "/" + caName
	if err := r.pushRootFile(ctx, serial, r.cfg.Runtime.CertificateAuthority, certificate, "644"); err != nil {
		return err
	}
	install := "chown root:root " + shellQuote(certificate) +
		" && chmod 644 " + shellQuote(certificate) +
		" && (chcon u:object_r:system_security_cacerts_file:s0 " + shellQuote(certificate) + " >/dev/null 2>&1 || true)" +
		" && mount --bind " + shellQuote(store.staging) + " " + shellQuote(store.target) +
		" && test -f " + shellQuote(store.target+"/"+caName)
	if _, err := r.shell(ctx, serial, install); err != nil {
		return err
	}
	if !hasNsenter {
		return nil
	}
	pids, err := r.androidZygotePIDs(ctx, serial)
	if err != nil {
		return err
	}
	for _, pid := range pids {
		mount := r.inMountNamespace(ctx, serial, pid) + " mount --bind " + shellQuote(store.staging) + " " + shellQuote(store.target)
		if _, err := r.shell(ctx, serial, mount); err != nil {
			return err
		}
		verify := r.inMountNamespace(ctx, serial, pid) + " test -f " + shellQuote(store.target+"/"+caName)
		if _, err := r.shell(ctx, serial, verify); err != nil {
			return fmt.Errorf("certificate is not visible to Android app processes: %w", err)
		}
	}
	return nil
}

func (r *NativeRunner) androidCAInstalled(ctx context.Context, serial, caName string) bool {
	hasNsenter := r.androidHasNsenter(ctx, serial)
	var pids []string
	if hasNsenter {
		var err error
		pids, err = r.androidZygotePIDs(ctx, serial)
		if err != nil {
			return false
		}
	}
	for _, store := range r.androidCAStores(ctx, serial) {
		if store == conscryptAndroidCAStore && !hasNsenter {
			return false
		}
		certificate := store.target + "/" + caName
		if _, err := r.shell(ctx, serial, "test -f "+shellQuote(certificate)); err != nil {
			return false
		}
		for _, pid := range pids {
			verify := r.inMountNamespace(ctx, serial, pid) + " test -f " + shellQuote(certificate)
			if _, err := r.shell(ctx, serial, verify); err != nil {
				return false
			}
		}
	}
	return true
}

func (r *NativeRunner) setupAndroid(ctx context.Context, serial, action string) error {
	uid, err := r.shell(ctx, serial, "id -u")
	if err != nil {
		return err
	}
	if uid != "0" {
		return fmt.Errorf("Android root access is required")
	}
	m, err := r.manifest(action == "rollback")
	if err != nil {
		return err
	}
	library, err := r.ensureLibraryPath(ctx, serial, m.Library)
	if err != nil {
		return err
	}
	work := filepath.Join(r.root, "data", "android-patch")
	if r.isolated {
		work = filepath.Join(r.cfg.Runtime.RuntimeDirectory, "android-patch")
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	local := filepath.Join(work, m.Library)
	// Hash on the device: the library is only copied to Windows when it must
	// be verified or patched there. With the game code loader installed,
	// the real library is its renamed dependency.
	actual, hash, loaderInstalled, err := r.effectiveLibrary(ctx, serial, library, m.SourceSHA256, m.TargetSHA256)
	if err != nil {
		return err
	}
	if action == "verify" || (action == "apply" && hash == m.SourceSHA256) {
		if _, err := r.adb(ctx, serial, "pull", actual, local); err != nil {
			return err
		}
		pulled, err := fileSHA256(local)
		if err != nil {
			return err
		}
		if pulled != hash {
			return fmt.Errorf("the native library changed while it was copied")
		}
	}
	officialUpgrade := false
	if action == "rollback" && hash != m.SourceSHA256 && hash != m.TargetSHA256 {
		active, err := r.manifest(false)
		if err != nil {
			return err
		}
		officialUpgrade = hash == active.SourceSHA256
	}
	if !officialUpgrade && hash != m.SourceSHA256 && hash != m.TargetSHA256 {
		return fmt.Errorf("unsupported native library: %s", hash)
	}
	if action == "verify" {
		_, err := binarypatch.Verify(local, m)
		return err
	}
	backup := remoteBackupDir + "/yaha-" + m.SourceSHA256 + ".original"
	if action == "rollback" {
		if hash == m.TargetSHA256 {
			if _, err := r.shell(ctx, serial, "test -e "+shellQuote(backup)); err != nil {
				backup = remoteBackupDir + "/yaha-" + m.Version + ".original"
			}
			// Verify before overwriting the installed library, including legacy backups.
			if err := r.checkHash(ctx, serial, backup, m.SourceSHA256); err != nil {
				return err
			}
		}
		if _, err := r.adb(ctx, serial, "shell", "am", "force-stop", r.cfg.Android.Package); err != nil {
			return err
		}
		if hash == m.TargetSHA256 {
			if err := r.writeLibrary(ctx, serial, backup, library); err != nil {
				return err
			}
			if err := r.checkHash(ctx, serial, library, m.SourceSHA256); err != nil {
				return err
			}
		}
		if loaderInstalled {
			if hash != m.TargetSHA256 {
				// The game code loader stands in front of the official
				// library: the official one takes its place back.
				if err := r.writeLibrary(ctx, serial, actual, library); err != nil {
					return err
				}
				if err := r.checkHash(ctx, serial, library, hash); err != nil {
					return err
				}
			}
			if _, err := r.shell(ctx, serial, "rm -f "+shellQuote(dependencyPath(library))); err != nil {
				return err
			}
		}
		r.step("rollback", "Restoring official routing and certificates")
		for _, target := range []string{"/system/etc/hosts"} {
			if _, err := r.shell(ctx, serial, unmountIfMounted(target)); err != nil {
				return err
			}
		}
		if err := r.unmountAndroidCAStores(ctx, serial); err != nil {
			return err
		}
		reverses, err := r.adb(ctx, serial, "reverse", "--list")
		if err != nil {
			return err
		}
		if strings.Contains(reverses, "tcp:443 ") {
			if _, err := r.adb(ctx, serial, "reverse", "--remove", "tcp:443"); err != nil {
				return err
			}
		}
		if err := r.removeFallbackTunnel(ctx, serial); err != nil {
			return err
		}
		if err := r.removePvpTunnel(ctx, serial, reverses); err != nil {
			return err
		}
		if err := os.Remove(r.installedPatch()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	r.step("local", "Checking the game version and TLS patch")
	details, err := r.packageDetails(ctx, serial)
	if err != nil {
		return err
	}
	version := regexp.MustCompile(`\bversionName=([^\s]+)`).FindStringSubmatch(details)
	if len(version) != 2 || version[1] != m.Version {
		return fmt.Errorf("the installed version does not match the prepared patch")
	}
	if hash == m.TargetSHA256 {
		if _, err := r.shell(ctx, serial, "test -e "+shellQuote(backup)); err != nil {
			legacyBackup := remoteBackupDir + "/yaha-" + m.Version + ".original"
			if _, legacyErr := r.shell(ctx, serial, "test -e "+shellQuote(legacyBackup)); legacyErr != nil {
				return fmt.Errorf("the game library is already patched, but its original backup is missing; reinstall or update the game from its official source before enabling local mode again")
			}
			backup = legacyBackup
		}
		if err := r.checkHash(ctx, serial, backup, m.SourceSHA256); err != nil {
			return err
		}
		if err := r.saveInstalledPatch(); err != nil {
			return err
		}
	}
	caName, err := localtls.AndroidSystemName(r.cfg.Runtime.CertificateAuthority)
	if err != nil {
		return err
	}
	if _, err := r.adb(ctx, serial, "shell", "am", "force-stop", r.cfg.Android.Package); err != nil {
		return err
	}
	if hash == m.SourceSHA256 {
		if _, err := binarypatch.Apply(local, local+"."+m.SourceSHA256+".original", m); err != nil {
			return err
		}
		remote := "/data/local/tmp/" + m.Library + ".ptcgp"
		if _, err := r.adb(ctx, serial, "push", local, remote); err != nil {
			return err
		}
		if _, err := r.shell(ctx, serial, "mkdir -p "+shellQuote(remoteBackupDir)+" && (test -e "+shellQuote(backup)+" || cp "+shellQuote(actual)+" "+shellQuote(backup)+")"); err != nil {
			return err
		}
		if err := r.checkHash(ctx, serial, backup, m.SourceSHA256); err != nil {
			return err
		}
		// Persist rollback metadata before the first remote native write.
		if err := r.saveInstalledPatch(); err != nil {
			return err
		}
		if err := r.writeLibrary(ctx, serial, remote, library); err != nil {
			return err
		}
		if err := r.checkHash(ctx, serial, library, m.TargetSHA256); err != nil {
			return err
		}
	}
	r.step("local", "Installing the local certificate")
	if err := r.unmountAndroidCAStores(ctx, serial); err != nil {
		return err
	}
	for _, store := range r.androidCAStores(ctx, serial) {
		if err := r.installAndroidCAStore(ctx, serial, caName, store); err != nil {
			return fmt.Errorf("install Android CA store %s: %w", store.target, err)
		}
	}
	r.step("local", "Configuring the ADB tunnel and local routing")
	_, port, err := net.SplitHostPort(r.cfg.Runtime.Address)
	if err != nil {
		return err
	}
	if err := r.configureTunnel(ctx, serial, port, details); err != nil {
		return err
	}
	if err := r.configurePvpTunnel(ctx, serial); err != nil {
		return err
	}
	hosts, err := r.adb(ctx, serial, "shell", "cat", "/system/etc/hosts")
	if err != nil {
		return err
	}
	localHosts := filepath.Join(work, "hosts")
	if err := os.WriteFile(localHosts, []byte(localHostsText(hosts, r.cfg.Android.RedirectHosts)), 0600); err != nil {
		return err
	}
	return r.installAndroidHosts(ctx, serial, localHosts)
}

// installAndroidHosts labels the overlay for netd before exposing it as the
// system hosts file. A bind mount preserves the staging file's SELinux label.
func (r *NativeRunner) installAndroidHosts(ctx context.Context, serial, local string) error {
	const remote = "/data/local/tmp/hosts.ptcgp"
	if err := r.pushRootFile(ctx, serial, local, remote, "644"); err != nil {
		return err
	}
	command := "chown root:root " + shellQuote(remote) +
		" && if [ \"$(getenforce)\" != Disabled ]; then chcon u:object_r:system_file:s0 " + shellQuote(remote) + "; fi"
	if _, err := r.shell(ctx, serial, command); err != nil {
		return fmt.Errorf("prepare Android hosts permissions: %w", err)
	}
	if _, err := r.shell(ctx, serial, unmountIfMounted("/system/etc/hosts")); err != nil {
		return err
	}
	_, err := r.shell(ctx, serial, "mount --bind "+shellQuote(remote)+" /system/etc/hosts")
	return err
}

// unmountIfMounted removes a bind mount. Its absence is normal after an
// emulator restart, and an umount failure is fine when the mount disappeared
// meanwhile (another restoration of the same Android unmounted it first).
func unmountIfMounted(target string) string {
	mounted := "grep -q ' " + target + " ' /proc/mounts"
	return "if " + mounted + "; then umount " + shellQuote(target) + " || ! " + mounted + "; fi"
}

func (r *NativeRunner) saveInstalledPatch() error {
	data, err := json.MarshalIndent(r.cfg.Patch, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(r.cfg.Runtime.RuntimeDirectory, 0700); err != nil {
		return err
	}
	tmp := r.installedPatch() + ".next"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, r.installedPatch())
}

func localHostsText(hosts string, domains []string) string {
	clean := regexp.MustCompile(`(?ms)^# PTCGP-LOCAL-BEGIN\r?\n.*?^# PTCGP-LOCAL-END\r?\n?`).ReplaceAllString(hosts, "")
	var block strings.Builder
	block.WriteString(strings.TrimRight(clean, "\r\n") + "\n# PTCGP-LOCAL-BEGIN\n")
	for _, domain := range domains {
		block.WriteString("127.0.0.1 " + domain + "\n")
	}
	block.WriteString("# PTCGP-LOCAL-END\n")
	return block.String()
}
