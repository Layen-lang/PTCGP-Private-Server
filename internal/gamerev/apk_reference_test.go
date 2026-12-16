package gamerev

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAPKReference checks the APK readers on extracted game files:
// PTCGP_APK_REFERENCE names a folder with yaha.so, libil2cpp.so and the
// encrypted global-metadata.dat. Results are logged for review.
func TestAPKReference(t *testing.T) {
	dir := os.Getenv("PTCGP_APK_REFERENCE")
	if dir == "" {
		t.Skip("PTCGP_APK_REFERENCE is not set")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	patch, err := DerivePatch(read("yaha.so"), "1.8.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("patch %+v", patch)
	plain, err := DecryptMetadata(read("libil2cpp.so"), read("global-metadata.dat"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := ReadMetadataIdentity(plain)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("identity %+v", id)
}
