package main

import "testing"

func TestRelayRefusesNonTailnetTargets(t *testing.T) {
	if err := validTarget("100.80.0.10:443"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"0.0.0.0:443", "127.0.0.1:443", "8.8.8.8:443", "100.80.0.10:8080", "example.com:443", ""} {
		if validTarget(target) == nil {
			t.Fatalf("accepted %q", target)
		}
	}
}

func TestVPNMarkTracksNetworkAndRejectsOtherRoutes(t *testing.T) {
	rules := "16000: from all fwmark 0x1006f/0x1ffff iif lo lookup wlan0\n16000: from all fwmark 0x10072/0x1ffff iif lo uidrange 0-0 lookup tun0\n"
	if mark, err := parseNetworkMark(rules, "tun0"); err != nil || mark != 0x10072 {
		t.Fatalf("mark=%x error=%v", mark, err)
	}
	for _, iface := range []string{"wlan0", "tun1", "tun0; command"} {
		if _, err := parseNetworkMark(rules, iface); err == nil {
			t.Fatalf("accepted %q", iface)
		}
	}
	if _, err := parseNetworkMark("fwmark 0xc0072/0xcffff lookup tun0", "tun0"); err == nil {
		t.Fatal("accepted a protected network mark")
	}
}
