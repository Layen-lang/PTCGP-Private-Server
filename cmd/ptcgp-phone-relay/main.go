// The phone relay preserves loopback access for Android's startup services,
// forwarding only to the configured PC's private Tailscale game endpoint.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

func validTarget(address string) error {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Port() != 443 || !netip.MustParsePrefix("100.64.0.0/10").Contains(endpoint.Addr()) {
		return fmt.Errorf("target must be a Tailscale IPv4 address on port 443")
	}
	return nil
}

func main() {
	target := flag.String("target", "", "PC Tailscale IPv4 address:443")
	phoneIP := flag.String("phone-ip", "", "phone Tailscale IPv4 address")
	flag.Parse()
	if err := validTarget(*target); err != nil {
		log.Fatal(err)
	}
	if err := validTarget(net.JoinHostPort(*phoneIP, "443")); err != nil {
		log.Fatal("invalid phone Tailscale IP")
	}
	if err := requireRoot(); err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:443")
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var mu sync.Mutex
	sockets := map[net.Conn]bool{}
	closed := false
	var workers sync.WaitGroup
	go func() {
		<-ctx.Done()
		mu.Lock()
		closed = true
		listener.Close()
		for conn := range sockets {
			conn.Close()
		}
		mu.Unlock()
	}()
	log.Printf("relay ready on 127.0.0.1:443 for %s", *target)
	for {
		client, err := listener.Accept()
		if err != nil {
			break
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			client.Close()
			break
		}
		if len(sockets) >= 128 {
			mu.Unlock()
			client.Close()
			continue
		}
		sockets[client] = true
		workers.Add(1)
		mu.Unlock()
		go func() {
			defer workers.Done()
			defer func() { client.Close(); mu.Lock(); delete(sockets, client); mu.Unlock() }()
			dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, _ string, raw syscall.RawConn) error { return socketMark(raw, *phoneIP) }}
			upstream, err := dialer.DialContext(ctx, "tcp4", *target)
			if err != nil {
				log.Printf("connect: %v", err)
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				upstream.Close()
				return
			}
			sockets[upstream] = true
			mu.Unlock()
			defer func() { upstream.Close(); mu.Lock(); delete(sockets, upstream); mu.Unlock() }()
			copyOne := func(dst, src net.Conn) {
				io.Copy(dst, src)
				if tcp, ok := dst.(*net.TCPConn); ok {
					tcp.CloseWrite()
				}
			}
			done := make(chan struct{})
			go func() { copyOne(upstream, client); close(done) }()
			copyOne(client, upstream)
			<-done
		}()
	}
	cancel()
	workers.Wait()
}
