package configuration

import (
	"fmt"
	"net/netip"
	"regexp"
)

var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func (t Tailscale) Validate() error {
	// Physical identity is checked on-device before remote routing is installed.
	if !regexp.MustCompile("^[A-Za-z0-9_-]{3,80}$").MatchString(t.DeviceSerial) {
		return fmt.Errorf("android.tailscale.deviceSerial must be the physical phone serial")
	}
	for _, value := range []string{t.ServerIP, t.PhoneIP} {
		ip, err := netip.ParseAddr(value)
		if err != nil || !tailnetIPv4.Contains(ip) || ip.String() != value {
			return fmt.Errorf("android.tailscale requires literal IPv4 Tailscale addresses")
		}
	}
	if t.ServerIP == t.PhoneIP {
		return fmt.Errorf("Tailscale phone and server IPs must differ")
	}
	return nil
}
