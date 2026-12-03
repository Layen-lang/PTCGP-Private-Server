package control

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

func testTCPListener(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener.(*net.TCPListener)
}

func TestTailnetBridgePreservesBytesAndHalfClose(t *testing.T) {
	backend := testTCPListener(t)
	result := make(chan error, 1)
	go func() {
		conn, err := backend.Accept()
		if err != nil {
			result <- err
			return
		}
		defer conn.Close()
		request, err := io.ReadAll(conn)
		if err == nil && string(request) != "\x00TLS and HTTP2 bytes\xff" {
			err = fmt.Errorf("changed bytes: %q", request)
		}
		if err == nil {
			_, err = conn.Write(append([]byte("response:"), request...))
		}
		result <- err
	}()
	listener := testTCPListener(t)
	bridge := newTailnetBridge(listener, backend.Addr().String(), netip.MustParseAddr("127.0.0.1"))
	defer bridge.close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte("\x00TLS and HTTP2 bytes\xff"))
	conn.(*net.TCPConn).CloseWrite()
	response, err := io.ReadAll(conn)
	if err != nil || string(response) != "response:\x00TLS and HTTP2 bytes\xff" {
		t.Fatalf("response=%q err=%v", response, err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestTailnetBridgeRejectsOtherSourceIPs(t *testing.T) {
	backend := testTCPListener(t)
	listener := testTCPListener(t)
	bridge := newTailnetBridge(listener, backend.Addr().String(), netip.MustParseAddr("100.80.0.20"))
	defer bridge.close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	response := make([]byte, 1)
	if n, err := conn.Read(response); n != 0 || err == nil {
		t.Fatal("unauthorized peer was accepted")
	}
	backend.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := backend.Accept(); err == nil {
		conn.Close()
		t.Fatal("unauthorized peer reached game backend")
	}
}

func TestTailnetBridgeShutdownClosesActiveConnections(t *testing.T) {
	backend := testTCPListener(t)
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := backend.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	listener := testTCPListener(t)
	bridge := newTailnetBridge(listener, backend.Addr().String(), netip.MustParseAddr("127.0.0.1"))
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var downstream net.Conn
	select {
	case downstream = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("bridge did not connect")
	}
	defer downstream.Close()
	stopped := make(chan struct{})
	go func() { bridge.close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("bridge leaked active sockets")
	}
	downstream.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := downstream.Read(make([]byte, 1)); err == nil {
		t.Fatal("backend socket remained open")
	}
}

type tailnetIdentityRunner struct {
	identity string
	calls    int
}

func (f *tailnetIdentityRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.calls++
	if !strings.Contains(strings.Join(args, " "), "getprop ro.serialno") {
		return nil, fmt.Errorf("unexpected command")
	}
	return []byte(f.identity), nil
}

func TestTailnetRoutingIsLimitedToThePhysicalPhoneAndExactHosts(t *testing.T) {
	plan := configuration.Tailscale{DeviceSerial: "PHONE1234", ServerIP: "100.80.0.10", PhoneIP: "100.80.0.20"}
	identity := &tailnetIdentityRunner{identity: "another-device"}
	r := &NativeRunner{commands: identity, cfg: configuration.Config{
		Android: configuration.Android{Tailscale: &plan, RedirectHosts: []string{"game.test"}},
		Runtime: configuration.Runtime{RuntimeDirectory: t.TempDir()},
	}}
	if desired, err := r.desiredTailnet(context.Background(), "wifi"); err != nil || desired != nil {
		t.Fatal("targeted another device")
	}
	identity.identity = plan.DeviceSerial
	hosts := localHostsText("127.0.0.1 localhost\n", r.cfg.Android.RedirectHosts)
	if r.gameConnectionApplied(context.Background(), "wifi", hosts) {
		t.Fatal("accepted missing route receipt")
	}
	if err := provision.WriteJSON(r.tailnetReceipt(), tailnetRoute{Tailscale: plan, RelaySHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if !r.gameConnectionApplied(context.Background(), "wifi", hosts) {
		t.Fatal("exact route not recognized")
	}
	if r.gameConnectionApplied(context.Background(), "wifi", strings.ReplaceAll(hosts, "127.0.0.1", plan.ServerIP)) {
		t.Fatal("accepted old loopback route")
	}
	plan.PhoneIP = "100.80.0.21"
	if r.gameConnectionApplied(context.Background(), "wifi", hosts) {
		t.Fatal("accepted stale phone configuration")
	}
	r.cfg.Android.Tailscale = nil
	if r.gameConnectionApplied(context.Background(), "wifi", hosts) {
		t.Fatal("accepted stale remote route after disabling")
	}
	if err := os.Remove(r.tailnetReceipt()); err != nil {
		t.Fatal(err)
	}
	if !r.gameConnectionApplied(context.Background(), "wifi", localHostsText("", r.cfg.Android.RedirectHosts)) {
		t.Fatal("default ADB route broken")
	}
}

func TestPhoneRelayCommandGuardRejectsReusedPIDs(t *testing.T) {
	expected := []string{"/data/local/tmp/relay", "--target", "100.80.0.10:443", "--phone-ip", "100.80.0.20"}
	encoded := []byte(strings.Join(expected, "\x00") + "\x00")
	if !relayCommandMatches(encoded, expected) {
		t.Fatal("rejected exact relay command")
	}
	for _, other := range [][]string{
		{"/data/local/tmp/other", "--target", "100.80.0.10:443", "--phone-ip", "100.80.0.20"},
		{"/data/local/tmp/relay", "--target", "100.80.0.11:443", "--phone-ip", "100.80.0.20"},
		{"/data/local/tmp/relay"},
	} {
		if relayCommandMatches([]byte(strings.Join(other, "\x00")+"\x00"), expected) {
			t.Fatal("accepted another process")
		}
	}
}

type phoneRelayFake struct {
	identity, command string
	alive             bool
	kills             int
}

func (f *phoneRelayFake) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	switch {
	case strings.Contains(call, "getprop ro.serialno"):
		return []byte(f.identity), nil
	case strings.Contains(call, "exec-out") && strings.Contains(call, "/proc/42/cmdline"):
		return []byte(f.command), nil
	case strings.Contains(call, "test -d /proc/42"):
		if !f.alive {
			return nil, fmt.Errorf("process exited")
		}
		return nil, nil
	case strings.Contains(call, "cat") && strings.Contains(call, phoneRelayPID):
		return []byte("42"), nil
	case strings.Contains(call, "kill 42"):
		f.kills++
		f.alive = false
		return nil, nil
	case strings.Contains(call, "rm -f"):
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected command")
}
func TestPhoneRelayShutdownChecksDeviceAndProcessOwnership(t *testing.T) {
	for _, mode := range []string{"owned", "reused-pid", "wrong-phone"} {
		t.Run(mode, func(t *testing.T) {
			plan := tailnetRoute{Tailscale: configuration.Tailscale{DeviceSerial: "PHONE1234", ServerIP: "100.80.0.10", PhoneIP: "100.80.0.20"}, RelaySHA256: strings.Repeat("a", 64)}
			command := strings.Join(plan.arguments(), "\x00") + "\x00"
			f := &phoneRelayFake{identity: plan.DeviceSerial, command: command, alive: true}
			if mode == "reused-pid" {
				f.command = "/system/bin/unrelated\x00"
			}
			if mode == "wrong-phone" {
				f.identity = "OTHERPHONE"
			}
			r := &NativeRunner{commands: f, cfg: configuration.Config{Runtime: configuration.Runtime{RuntimeDirectory: t.TempDir()}}}
			if err := provision.WriteJSON(r.tailnetReceipt(), plan); err != nil {
				t.Fatal(err)
			}
			err := r.stopPhoneRelay(context.Background(), "wifi")
			if mode == "owned" {
				if err != nil || f.kills != 1 {
					t.Fatalf("error=%v kills=%d", err, f.kills)
				}
			} else if err == nil || f.kills != 0 {
				t.Fatalf("unsafe shutdown: error=%v kills=%d", err, f.kills)
			}
		})
	}
}

func TestNativeRemoteReservationRequiresMatchingRelayAndBridge(t *testing.T) {
	plan := configuration.Tailscale{DeviceSerial: "PHONE1234", ServerIP: "100.80.0.10", PhoneIP: "100.80.0.20"}
	r := &NativeRunner{cfg: configuration.Config{Android: configuration.Android{Tailscale: &plan}, Runtime: configuration.Runtime{RuntimeDirectory: t.TempDir()}}}
	if r.retainProfileWhileHosting() {
		t.Fatal("retained without a relay receipt")
	}
	route := tailnetRoute{Tailscale: plan, RelaySHA256: strings.Repeat("a", 64)}
	if err := provision.WriteJSON(r.tailnetReceipt(), route); err != nil {
		t.Fatal(err)
	}
	if r.retainProfileWhileHosting() {
		t.Fatal("retained without a running bridge")
	}
	key := r.pidFile("server")
	tailnetBridges.Lock()
	tailnetBridges.entries[key] = &tailnetBridge{}
	tailnetBridges.Unlock()
	t.Cleanup(func() { tailnetBridges.Lock(); delete(tailnetBridges.entries, key); tailnetBridges.Unlock() })
	if !r.retainProfileWhileHosting() {
		t.Fatal("valid hosted phone did not retain its account")
	}
	plan.PhoneIP = "100.80.0.21"
	if r.retainProfileWhileHosting() {
		t.Fatal("retained a different phone's configuration")
	}
	plan.PhoneIP = route.PhoneIP
	route.RelaySHA256 = ""
	if err := provision.WriteJSON(r.tailnetReceipt(), route); err != nil {
		t.Fatal(err)
	}
	if r.retainProfileWhileHosting() {
		t.Fatal("retained an obsolete direct-IP receipt")
	}
	r.cfg.Android.Tailscale = nil
	if r.retainProfileWhileHosting() {
		t.Fatal("retained after Tailscale was disabled")
	}
}
