// Package nativemods holds the game code libraries built from
// native/android: the loader, which stands in place of the game's Yaha
// library, and the game modules it loads. On the device they all sit in
// the game's library folder:
//
//	libCysharp…YetAnotherHttpHandler.Native.so  the loader
//	libptcgp_yaha.so                            the real Yaha library (Dependency)
//	libptcgp_mod_<name>.so                      each module installed
//
// Without any module, the real library keeps its own name and nothing else
// is there.
package nativemods

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"strings"
	"sync"
)

// Module names (native/android/mods/<name>).
const (
	// PvP hosts the game's battle engine for local PvP; local mode only.
	PvP = "pvp"
	// Auto plays the Auto button of versus battles (game modification
	// gamemods.AutoBattle).
	Auto = "auto"
	// DarkMode recolors the start-up screen and the transition window,
	// scenes of the game package (game modification "darkMode", whose
	// interface files are built on the PC).
	DarkMode = "darkmode"
	// Speed multiplies the game's time scale (game modification
	// gamemods.GameSpeed); local mode only.
	Speed = "speed"
)

// Dependency is the name the real Yaha library takes next to the loader,
// which loads it, so the game still finds every Yaha export.
const Dependency = "libptcgp_yaha.so"

const (
	loaderFile   = "libptcgp_loader.so"
	modulePrefix = "libptcgp_mod_"
	moduleSuffix = ".so"
)

//go:embed lib
var files embed.FS

type library struct {
	once sync.Once
	data []byte
	hash string
}

var (
	mu        sync.Mutex
	libraries = map[string]*library{}
)

func load(file string) ([]byte, string) {
	mu.Lock()
	l := libraries[file]
	if l == nil {
		l = &library{}
		libraries[file] = l
	}
	mu.Unlock()
	l.once.Do(func() {
		data, err := files.ReadFile("lib/" + file)
		if err != nil || len(data) == 0 {
			return
		}
		sum := sha256.Sum256(data)
		l.data, l.hash = data, hex.EncodeToString(sum[:])
	})
	return l.data, l.hash
}

// Loader returns the embedded loader and its SHA-256, or nil when this build
// was made without the game code libraries.
func Loader() ([]byte, string) { return load(loaderFile) }

// Module returns the embedded module name and its SHA-256, or nil when this
// build does not have it.
func Module(name string) ([]byte, string) { return load(ModuleFile(name)) }

// Available reports whether this build can install the module name.
func Available(name string) bool {
	loader, _ := Loader()
	module, _ := Module(name)
	return loader != nil && module != nil
}

// ModuleFile is the module's file name on the device.
func ModuleFile(name string) string { return modulePrefix + name + moduleSuffix }

// IsModuleFile reports whether file is a module's file name.
func IsModuleFile(file string) bool {
	return strings.HasPrefix(file, modulePrefix) && strings.HasSuffix(file, moduleSuffix)
}
