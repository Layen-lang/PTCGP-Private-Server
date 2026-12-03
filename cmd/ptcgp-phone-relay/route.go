package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

func parseNetworkMark(rules, iface string) (int, error) {
	if !regexp.MustCompile("^tun[0-9]+$").MatchString(iface) {
		return 0, fmt.Errorf("Tailscale interface must be an Android VPN tunnel")
	}
	pattern := regexp.MustCompile("fwmark (0x[0-9a-f]+)/0x1ffff iif lo (?:uidrange 0-0 )?lookup " + regexp.QuoteMeta(iface) + "(?: |$)")
	for _, line := range strings.Split(rules, "\n") {
		match := pattern.FindStringSubmatch(strings.TrimSpace(line))
		if len(match) != 2 {
			continue
		}
		value, err := strconv.ParseUint(match[1][2:], 16, 32)
		if err == nil && value >= 0x10001 && value <= 0x1ffff {
			return int(value), nil
		}
	}
	return 0, fmt.Errorf("Android VPN network mark unavailable")
}
