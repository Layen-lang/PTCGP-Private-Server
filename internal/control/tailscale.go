package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
)

// A raw TCP bridge preserves the game's TLS/SNI and HTTP/2 connection. It binds
// only to the PC's tailnet address and admits only the configured phone's IP.
type tailnetBridge struct {
	listener net.Listener
	backend  string
	phone    netip.Addr
	mu       sync.Mutex
	closed   bool
	sockets  map[net.Conn]struct{}
	wg       sync.WaitGroup
}

var tailnetBridges = struct {
	sync.Mutex
	entries map[string]*tailnetBridge
}{entries: make(map[string]*tailnetBridge)}

func newTailnetBridge(listener net.Listener, backend string, phone netip.Addr) *tailnetBridge {
	bridge := &tailnetBridge{listener: listener, backend: backend, phone: phone, sockets: make(map[net.Conn]struct{})}
	bridge.wg.Add(1)
	go bridge.accept()
	return bridge
}

func (b *tailnetBridge) accept() {
	defer b.wg.Done()
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		endpoint, err := netip.ParseAddrPort(conn.RemoteAddr().String())
		if err != nil || endpoint.Addr().Unmap() != b.phone {
			conn.Close()
			continue
		}
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			conn.Close()
			return
		}
		if len(b.sockets) >= 128 {
			b.mu.Unlock()
			conn.Close()
			continue
		}
		b.sockets[conn] = struct{}{}
		b.wg.Add(1)
		b.mu.Unlock()
		go b.forward(conn)
	}
}

func (b *tailnetBridge) forward(client net.Conn) {
	defer b.wg.Done()
	defer b.remove(client)
	backend, err := net.DialTimeout("tcp", b.backend, 3*time.Second)
	if err != nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		backend.Close()
		return
	}
	b.sockets[backend] = struct{}{}
	b.mu.Unlock()
	defer b.remove(backend)
	copyOne := func(dst, src net.Conn) {
		io.Copy(dst, src)
		if tcp, ok := dst.(*net.TCPConn); ok {
			tcp.CloseWrite()
		}
	}
	done := make(chan struct{})
	go func() { copyOne(backend, client); close(done) }()
	copyOne(client, backend)
	<-done
}

func (b *tailnetBridge) remove(conn net.Conn) {
	conn.Close()
	b.mu.Lock()
	delete(b.sockets, conn)
	b.mu.Unlock()
}

func (b *tailnetBridge) close() {
	b.mu.Lock()
	b.closed = true
	b.listener.Close()
	for conn := range b.sockets {
		conn.Close()
	}
	b.mu.Unlock()
	b.wg.Wait()
}

func (r *NativeRunner) stopTailnetBridge() {
	key := r.pidFile("server")
	tailnetBridges.Lock()
	bridge := tailnetBridges.entries[key]
	delete(tailnetBridges.entries, key)
	tailnetBridges.Unlock()
	if bridge != nil {
		bridge.close()
	}
}

func stopTailnetBridges() {
	tailnetBridges.Lock()
	entries := tailnetBridges.entries
	tailnetBridges.entries = make(map[string]*tailnetBridge)
	tailnetBridges.Unlock()
	for _, bridge := range entries {
		bridge.close()
	}
}

func (r *NativeRunner) startTailnetBridge(plan configuration.Tailscale) error {
	if err := plan.Validate(); err != nil {
		return err
	}
	if !r.hosts("server") {
		return fmt.Errorf("Tailscale play requires the running desktop control panel")
	}
	if !localRuntimeAddress(r.cfg.Runtime.Address) {
		return fmt.Errorf("Tailscale target must be the device's loopback game endpoint")
	}
	address := net.JoinHostPort(plan.ServerIP, "443")
	key := r.pidFile("server")
	tailnetBridges.Lock()
	defer tailnetBridges.Unlock()
	if current := tailnetBridges.entries[key]; current != nil {
		if current.listener.Addr().String() == address && current.backend == r.cfg.Runtime.Address &&
			current.phone.String() == plan.PhoneIP {
			return nil
		}
		delete(tailnetBridges.entries, key)
		current.close()
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("open Tailscale game endpoint %s (check Tailscale is connected): %w", address, err)
	}
	tailnetBridges.entries[key] = newTailnetBridge(listener, r.cfg.Runtime.Address, netip.MustParseAddr(plan.PhoneIP))
	return nil
}

func (r *NativeRunner) tailnetReceipt() string {
	return filepath.Join(r.cfg.Runtime.RuntimeDirectory, "tailscale-route.json")
}

func (r *NativeRunner) desiredTailnet(ctx context.Context, serial string) (*configuration.Tailscale, error) {
	configured := r.cfg.Android.Tailscale
	if configured == nil {
		return nil, nil
	}
	if err := configured.Validate(); err != nil {
		return nil, err
	}
	identity, err := r.adb(ctx, serial, "shell", "getprop", "ro.serialno")
	if err != nil {
		return nil, err
	}
	if identity != configured.DeviceSerial {
		return nil, nil
	}
	return configured, nil
}

func (r *NativeRunner) gameConnectionApplied(ctx context.Context, serial, hosts string) bool {
	desired, err := r.desiredTailnet(ctx, serial)
	if err != nil {
		return false
	}
	data, receiptErr := os.ReadFile(r.tailnetReceipt())
	address := "127.0.0.1"
	if desired == nil {
		if !errors.Is(receiptErr, os.ErrNotExist) {
			return false
		}
	} else {
		var previous tailnetRoute
		if receiptErr != nil || json.Unmarshal(data, &previous) != nil || previous.Tailscale != *desired || previous.validate() != nil {
			return false
		}
		address = "127.0.0.1"
	}
	for _, domain := range r.cfg.Android.RedirectHosts {
		if !strings.Contains(hosts, address+" "+domain+"\n") {
			return false
		}
	}
	return true
}

func (r *NativeRunner) removeGameReverse(ctx context.Context, serial string) error {
	if err := r.removeFallbackTunnel(ctx, serial); err != nil {
		return err
	}
	reverses, err := r.adb(ctx, serial, "reverse", "--list")
	if err != nil {
		return err
	}
	if strings.Contains(reverses, "tcp:443 ") {
		_, err = r.adb(ctx, serial, "reverse", "--remove", "tcp:443")
	}
	return err
}

// Saving the receipt before mounting hosts keeps Official/Stop recoverable.
func (r *NativeRunner) configureGameConnection(ctx context.Context, serial, details string) (string, error) {
	plan, err := r.desiredTailnet(ctx, serial)
	if err != nil {
		return "", err
	}
	if plan != nil {
		if err := r.startTailnetBridge(*plan); err != nil {
			return "", err
		}
		if err := r.removeGameReverse(ctx, serial); err != nil {
			r.stopTailnetBridge()
			return "", err
		}
		if err := r.startPhoneRelay(ctx, serial, *plan); err != nil {
			r.stopTailnetBridge()
			return "", err
		}
		r.step("local", "Phone loopback relay connected through Tailscale; no live ADB tunnel is needed")
		return "127.0.0.1", nil
	}
	r.stopTailnetBridge()
	if err := r.stopPhoneRelay(ctx, serial); err != nil {
		return "", err
	}
	if err := os.Remove(r.tailnetReceipt()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	_, port, err := net.SplitHostPort(r.cfg.Runtime.Address)
	if err != nil {
		return "", err
	}
	if err := r.configureTunnel(ctx, serial, port, details); err != nil {
		return "", err
	}
	return "127.0.0.1", nil
}

// A running Tailscale host keeps its selected account available across phone
// app exits. This decision uses local hosting state and never requires ADB.
func (r *NativeRunner) retainProfileWhileHosting() bool {
	configured := r.cfg.Android.Tailscale
	if configured == nil {
		return false
	}
	plan, err := r.savedPhoneRelay()
	if err != nil || plan.validate() != nil || plan.Tailscale != *configured {
		return false
	}
	tailnetBridges.Lock()
	_, running := tailnetBridges.entries[r.pidFile("server")]
	tailnetBridges.Unlock()
	return running
}
