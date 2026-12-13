package control

import "testing"

func TestPackageUIDReadsLegacyAndCurrentDumpsys(t *testing.T) {
	for name, details := range map[string]string{
		// Android 9 to 11.
		"userId": "  Package [jp.pokemon.pokemontcgp] (1a2b3c):\n    userId=10077\n    pkg=Package{...}",
		// Android 12 and newer (LDPlayer 14 runs Android 14).
		"appId": "  Package [jp.pokemon.pokemontcgp] (1a2b3c):\n    appId=10077\n    pkg=Package{...}",
	} {
		uid, err := packageUID(details)
		if err != nil || uid != 10077 {
			t.Fatalf("%s: got %d, %v", name, uid, err)
		}
	}
}

func TestPackageUIDRejectsMissingOrSystemUID(t *testing.T) {
	for _, details := range []string{"no package here", "    appId=1000\n"} {
		if _, err := packageUID(details); err == nil {
			t.Fatalf("accepted %q", details)
		}
	}
}
