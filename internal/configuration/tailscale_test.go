package configuration

import "testing"

func TestTailnetSettingsRejectPublicAndAmbiguousEndpoints(t *testing.T) {
	valid := Tailscale{DeviceSerial: "PHONE1234", ServerIP: "100.80.0.10", PhoneIP: "100.80.0.20"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"0.0.0.0", "127.0.0.1", "192.168.1.10", "8.8.8.8", "100.63.255.255", "100.128.0.1", "example-host", "100.80.0.10:443", ""} {
		for _, server := range []bool{true, false} {
			test := valid
			if server {
				test.ServerIP = ip
			} else {
				test.PhoneIP = ip
			}
			if test.Validate() == nil {
				t.Fatalf("accepted address %q", ip)
			}
		}
	}
	invalid := valid
	invalid.PhoneIP = valid.ServerIP
	if invalid.Validate() == nil {
		t.Fatal("accepted same phone and server address")
	}
	invalid = valid
	invalid.DeviceSerial = "../phone; command"
	if invalid.Validate() == nil {
		t.Fatal("accepted invalid hardware identity")
	}
}
