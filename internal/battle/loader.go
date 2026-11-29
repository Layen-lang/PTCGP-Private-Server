package battle

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"sync"
)

// LoaderDependency is the name the real (patched) Yaha library takes on the
// device once the engine host library replaces it; the engine host library
// loads it as a dependency, so the game still finds every Yaha export.
const LoaderDependency = "libptcgp_yaha.so"

//go:embed loader
var loaderFiles embed.FS

var (
	loaderOnce  sync.Once
	loaderBytes []byte
	loaderHash  string
)

// Loader returns the embedded Android engine host library and its SHA-256,
// or nil when this build was made without it.
func Loader() ([]byte, string) {
	loaderOnce.Do(func() {
		data, err := loaderFiles.ReadFile("loader/libptcgp_pvp.so")
		if err != nil || len(data) == 0 {
			return
		}
		sum := sha256.Sum256(data)
		loaderBytes, loaderHash = data, hex.EncodeToString(sum[:])
	})
	return loaderBytes, loaderHash
}
