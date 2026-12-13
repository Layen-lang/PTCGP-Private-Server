package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
)

type hostsRunner struct {
	labelErr error
	labeled  bool
	mounted  bool
}

func (r *hostsRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	if len(args) > 2 && args[2] == "push" && args[len(args)-1] == "/data/local/tmp/hosts.ptcgp" {
		return nil, errors.New("ADB cannot overwrite root-owned hosts")
	}
	if strings.Contains(call, "chcon u:object_r:system_file:s0") {
		if r.labelErr != nil {
			return nil, r.labelErr
		}
		r.labeled = true
	}
	if strings.Contains(call, "mount --bind") {
		if !r.labeled {
			return nil, errors.New("netd cannot read unlabeled hosts")
		}
		r.mounted = true
	}
	return nil, nil
}

func TestInstallAndroidHostsSupportsRepeatedRootOwnedOverlay(t *testing.T) {
	commands := &hostsRunner{}
	r := &NativeRunner{commands: commands}
	for range 2 {
		commands.labeled = false
		commands.mounted = false
		if err := r.installAndroidHosts(context.Background(), "serial", "hosts"); err != nil {
			t.Fatal(err)
		}
		if !commands.mounted {
			t.Fatal("hosts overlay was not mounted")
		}
	}
}

func TestInstallAndroidHostsRejectsUnreadableSELinuxOverlay(t *testing.T) {
	labelErr := errors.New("SELinux label rejected")
	commands := &hostsRunner{labelErr: labelErr}
	r := &NativeRunner{commands: commands}
	if err := r.installAndroidHosts(context.Background(), "serial", "hosts"); !errors.Is(err, labelErr) {
		t.Fatalf("got %v, want label failure %v", err, labelErr)
	}
	if commands.mounted {
		t.Fatal("unreadable hosts overlay was mounted despite label failure")
	}
}

type caStoreRunner struct {
	apex           bool
	missingNsenter bool
	noMountFile    bool
	calls          []string
}

func (r *caStoreRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	r.calls = append(r.calls, call)
	if strings.Contains(call, "pidof") && strings.Contains(call, "zygote64") {
		return []byte("101\n102\n"), nil
	}
	if strings.Contains(call, "command -v nsenter") && r.missingNsenter {
		return nil, fmt.Errorf("nsenter unavailable")
	}
	if strings.Contains(call, "nsenter --mount=") && r.noMountFile {
		return nil, fmt.Errorf("nsenter: unrecognized option '--mount=/proc/101/ns/mnt'")
	}
	if strings.Contains(call, "test -d") && strings.Contains(call, conscryptAndroidCAStore.target) && !r.apex {
		return nil, fmt.Errorf("APEX store absent")
	}
	return nil, nil
}

func TestLegacyCAStoreWorksWithoutNsenter(t *testing.T) {
	commands := &caStoreRunner{missingNsenter: true}
	r := &NativeRunner{
		commands: commands,
		cfg: configuration.Config{Runtime: configuration.Runtime{
			CertificateAuthority: "ca.pem",
		}},
	}
	ctx := context.Background()
	if err := r.unmountAndroidCAStores(ctx, "serial"); err != nil {
		t.Fatal(err)
	}
	if err := r.installAndroidCAStore(ctx, "serial", "12345678.0", legacyAndroidCAStore); err != nil {
		t.Fatal(err)
	}
	if !r.androidCAInstalled(ctx, "serial", "12345678.0") {
		t.Fatal("legacy CA certificate was not detected")
	}
	calls := strings.Join(commands.calls, "\n")
	if !strings.Contains(calls, "mount --bind") || !strings.Contains(calls, legacyAndroidCAStore.staging) || !strings.Contains(calls, legacyAndroidCAStore.target) {
		t.Fatalf("legacy bind mount missing:\n%s", calls)
	}
	for _, call := range commands.calls {
		if strings.Contains(call, "nsenter --mount=") {
			t.Fatalf("legacy device attempted nsenter: %s", call)
		}
	}
}

func TestConscryptCARequiresNsenter(t *testing.T) {
	commands := &caStoreRunner{apex: true, missingNsenter: true}
	r := &NativeRunner{commands: commands}
	if err := r.installAndroidCAStore(context.Background(), "serial", "12345678.0", conscryptAndroidCAStore); err == nil {
		t.Fatal("Conscrypt installation succeeded without namespace access")
	}
}

func TestAndroidCAStoresIncludeConscryptWhenAvailable(t *testing.T) {
	commands := &caStoreRunner{apex: true}
	r := &NativeRunner{commands: commands}
	stores := r.androidCAStores(context.Background(), "serial")
	if len(stores) != 2 || stores[0] != legacyAndroidCAStore || stores[1] != conscryptAndroidCAStore {
		t.Fatalf("stores=%+v", stores)
	}

	commands.apex = false
	stores = r.androidCAStores(context.Background(), "serial")
	if len(stores) != 1 || stores[0] != legacyAndroidCAStore {
		t.Fatalf("legacy stores=%+v", stores)
	}
}

func TestInstallConscryptCAUsesGuardedBindMount(t *testing.T) {
	commands := &caStoreRunner{apex: true}
	r := &NativeRunner{
		commands: commands,
		cfg: configuration.Config{Runtime: configuration.Runtime{
			CertificateAuthority: "ca.pem",
		}},
	}
	if err := r.installAndroidCAStore(context.Background(), "serial", "12345678.0", conscryptAndroidCAStore); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(commands.calls, "\n")
	for _, want := range []string{
		"rm -rf",
		conscryptAndroidCAStore.staging,
		"push ca.pem /data/local/tmp/ptcgp-push-12345678.0",
		"chcon u:object_r:system_security_cacerts_file:s0",
		"mount --bind",
		"nsenter --mount=/proc/101/ns/mnt -- mount --bind",
		"nsenter --mount=/proc/102/ns/mnt -- test -f",
		conscryptAndroidCAStore.target,
		"test -f",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in calls:\n%s", want, calls)
		}
	}
}

func TestConscryptCAFallsBackToNsenterTarget(t *testing.T) {
	commands := &caStoreRunner{apex: true, noMountFile: true}
	r := &NativeRunner{
		commands: commands,
		cfg: configuration.Config{Runtime: configuration.Runtime{
			CertificateAuthority: "ca.pem",
		}},
	}
	r.beginActionCache()
	defer r.endActionCache()
	if err := r.installAndroidCAStore(context.Background(), "serial", "12345678.0", conscryptAndroidCAStore); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(commands.calls, "\n")
	for _, want := range []string{
		"nsenter -t 101 -m -- mount --bind",
		"nsenter -t 102 -m -- test -f",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in calls:\n%s", want, calls)
		}
	}
	probes := 0
	for _, call := range commands.calls {
		if strings.Contains(call, "nsenter --mount=") {
			probes++
		}
	}
	if probes != 1 {
		t.Fatalf("namespace form probed %d times, want 1:\n%s", probes, calls)
	}
}

func TestUnmountConscryptCAOnlyTargetsOurOverlay(t *testing.T) {
	commands := &caStoreRunner{}
	r := &NativeRunner{commands: commands}
	if err := r.unmountAndroidCAStores(context.Background(), "serial"); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(commands.calls, "\n")
	if !strings.Contains(calls, "ptcgp-conscrypt-cacerts /apex/com.android.conscrypt/cacerts") ||
		!strings.Contains(calls, "/proc/self/mountinfo") ||
		!strings.Contains(calls, "nsenter --mount=/proc/101/ns/mnt -- sh -c") {
		t.Fatalf("Conscrypt unmount is not scoped to the managed overlay:\n%s", calls)
	}
	if strings.Contains(calls, "/proc/mounts") {
		t.Fatalf("base APEX could be mistaken for the managed overlay:\n%s", calls)
	}
}

func TestCAStatusChecksAndroidAppNamespaces(t *testing.T) {
	commands := &caStoreRunner{apex: true}
	r := &NativeRunner{commands: commands}
	if !r.androidCAInstalled(context.Background(), "serial", "12345678.0") {
		t.Fatal("certificate visible in root and zygote namespaces was not detected")
	}
	calls := strings.Join(commands.calls, "\n")
	if !strings.Contains(calls, "nsenter --mount=/proc/101/ns/mnt -- test -f") ||
		!strings.Contains(calls, conscryptAndroidCAStore.target+"/12345678.0") {
		t.Fatalf("status did not inspect app trust stores:\n%s", calls)
	}
}
