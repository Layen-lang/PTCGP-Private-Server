package main

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"syscall"
	"time"
)

func requireRoot() error {
	if syscall.Geteuid() != 0 {
		return fmt.Errorf("the phone relay requires the existing temporary root")
	}
	return nil
}

func socketMark(raw syscall.RawConn, phoneIP string) error {
	// Raw Go sockets do not use Android's libc/netd fwmark client. Explicitly
	// select the current VPN network so replies and route changes remain valid.
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	iface := ""
	for _, candidate := range interfaces {
		addresses, err := candidate.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.String() == phoneIP {
				iface = candidate.Name
			}
		}
	}
	if iface == "" {
		return fmt.Errorf("Tailscale is disconnected on the phone")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/system/bin/ip", "-4", "rule", "show").Output()
	if err != nil {
		return err
	}
	mark, err := parseNetworkMark(string(output), iface)
	if err != nil {
		return err
	}
	var result error
	if err := raw.Control(func(fd uintptr) { result = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, mark) }); err != nil {
		return err
	}
	return result
}
