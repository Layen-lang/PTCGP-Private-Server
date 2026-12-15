package nativemods

import "testing"

func TestModuleFileNames(t *testing.T) {
	if got := ModuleFile(Auto); got != "libptcgp_mod_auto.so" {
		t.Fatalf("ModuleFile(Auto) = %q", got)
	}
	for file, want := range map[string]bool{
		"libptcgp_mod_pvp.so":       true,
		"libptcgp_mod_auto.so":      true,
		"libptcgp_loader.so":        false,
		Dependency:                  false,
		"libptcgp_auto.so":          false,
		"libptcgp_mod_pvp.so.ptcgp": false,
	} {
		if IsModuleFile(file) != want {
			t.Errorf("IsModuleFile(%q) = %t, want %t", file, !want, want)
		}
	}
}

// Every module the server installs must be embedded with the loader; a
// build without the libraries offers none.
func TestAvailableNeedsTheLoader(t *testing.T) {
	loader, _ := Loader()
	for _, name := range []string{PvP, Auto} {
		module, _ := Module(name)
		if Available(name) != (loader != nil && module != nil) {
			t.Errorf("Available(%s) disagrees with the embedded files", name)
		}
	}
	if Available("missing") {
		t.Error("an unknown module must not be available")
	}
}
