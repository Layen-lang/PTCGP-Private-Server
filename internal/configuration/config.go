// Package configuration builds the server configuration: built-in settings,
// the optional local settings kept with user data, and the game profile of
// the prepared data.
package configuration

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/binarypatch"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamerev"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/protocol"
)

type Runtime struct {
	StrictMetadata       bool   `json:"strictMetadata"`
	Address              string `json:"address"`
	AdminAddress         string `json:"adminAddress"`
	LauncherAddress      string `json:"launcherAddress"`
	Database             string `json:"database"`
	Certificate          string `json:"certificate"`
	PrivateKey           string `json:"privateKey"`
	CertificateAuthority string `json:"certificateAuthority"`
	TrafficLog           string `json:"trafficLog"`
	RuntimeDirectory     string `json:"runtimeDirectory"`
}

type Android struct {
	Serial        string   `json:"serial"`
	Package       string   `json:"package"`
	Activity      string   `json:"activity"`
	RedirectHosts []string `json:"redirectHosts"`
}

type Data struct {
	// Resolve fills these from a validated local generation before serving.
	MasterData string `json:"masterData"`
	Images     string `json:"images"`
}

// Config is resolved once at the command boundary and passed by value.
//
// The program publishes no configuration file: settings have built-in
// values (Defaults), which the optional server.local.json of the data root
// overrides. Everything that depends on the game (the client identity, the
// TLS patch, the hosts it reaches) comes from the game profile of the active
// data generation, derived from the device; Load applies it when one exists.
type Config struct {
	Runtime Runtime              `json:"runtime"`
	Android Android              `json:"android"`
	Data    Data                 `json:"data"`
	Client  protocol.Profile     `json:"client"`
	Patch   binarypatch.Manifest `json:"patch"`
	// Protocol is the game protocol (Takasho) this server implements. A game
	// using another one needs a program update.
	Protocol string `json:"-"`
	// Game is the revision of the applied game profile; empty before the
	// first data preparation.
	Game gamerev.Revision `json:"-"`
	// ExtraHosts are the redirected hosts that the game profile does not
	// list (built-in or set locally).
	ExtraHosts []string `json:"-"`
	// Path is the local settings file (it may not exist); its directory is
	// the data root.
	Path string `json:"-"`
	// Program holds the program files (bin, VERSION), replaced by updates.
	Program string `json:"-"`
	// Root holds user data (data, certs, server.local.json). It survives
	// program updates and is the base of relative paths.
	Root string `json:"-"`
}

// The game this server serves.
const (
	GamePackage  = "jp.pokemon.pokemontcgp"
	GameActivity = "com.unity3d.player.UnityPlayerActivity"
)

// Defaults are the built-in settings.
func Defaults() Config {
	return Config{
		Runtime: Runtime{
			StrictMetadata: true, Address: "127.0.0.1:443", AdminAddress: "127.0.0.1:8081", LauncherAddress: "127.0.0.1:8080",
			Database: "data/ptcgp.db", Certificate: "certs/server.pem", PrivateKey: "certs/server-key.pem", CertificateAuthority: "certs/ca.pem",
			TrafficLog: "data/runtime/traffic.jsonl", RuntimeDirectory: "data/runtime",
		},
		// The game's web API is reached through a host its code does not
		// name; the profile adds the player API and account hosts.
		Android: Android{Package: GamePackage, Activity: GameActivity, RedirectHosts: []string{"pokemon-webapi.appspot.com"}},
		Client:  protocol.Profile{SDKVersion: protocol.SDKVersion, ResponseProtocolVersion: protocol.ResponseProtocolVersion},
	}
}

// LocalName is the optional settings file in the data root. Any value it
// contains replaces the built-in one; game values are not settings and are
// ignored there.
const LocalName = "server.local.json"

// Root returns the data root for a program directory. An installed program
// lives in "current" next to Update.exe and is replaced on every update, so
// user data stays in the parent directory. Elsewhere (a source checkout) the
// program directory is also the data root.
func Root(program string) string {
	if strings.EqualFold(filepath.Base(program), "current") {
		parent := filepath.Dir(program)
		if info, err := os.Stat(filepath.Join(parent, "Update.exe")); err == nil && info.Mode().IsRegular() {
			return parent
		}
	}
	return program
}

// DataRoot is the directory of user data.
func (c Config) DataRoot() string {
	if c.Root != "" {
		return c.Root
	}
	return filepath.Dir(c.Path)
}

// ProgramDir is the directory of the installed program files.
func (c Config) ProgramDir() string {
	if c.Program != "" {
		return c.Program
	}
	return filepath.Dir(c.Path)
}

func isProgram(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "bin", "ptcgp-server.exe"))
	return err == nil && info.Mode().IsRegular()
}

// ProgramDirectory finds the program files: PTCGP_PROGRAM_DIR, else the
// folder of this executable (bin\ptcgp-server.exe lives one level down),
// else the nearest folder holding bin\ptcgp-server.exe from the working
// directory upwards (development runs).
func ProgramDirectory() string {
	if dir := os.Getenv("PTCGP_PROGRAM_DIR"); dir != "" {
		return dir
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if strings.EqualFold(filepath.Base(dir), "bin") {
			dir = filepath.Dir(dir)
		}
		if isProgram(dir) {
			return dir
		}
	}
	cwd, _ := os.Getwd()
	for dir := cwd; ; dir = filepath.Dir(dir) {
		if isProgram(dir) {
			return dir
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return cwd
}

// overlay replaces published values with local ones, object by object.
func overlay(base, local map[string]any) {
	for key, value := range local {
		if next, ok := value.(map[string]any); ok {
			if current, ok := base[key].(map[string]any); ok {
				overlay(current, next)
				continue
			}
		}
		base[key] = value
	}
}

// DefaultPath is the local settings file of this installation.
func DefaultPath() string {
	if path := os.Getenv("PTCGP_SERVER_CONFIG"); path != "" {
		return path
	}
	return filepath.Join(Root(ProgramDirectory()), LocalName)
}

// Arguments extracts --config wherever it appears, for every subcommand.
func Arguments(args []string) (string, []string, error) {
	path := DefaultPath()
	var rest []string
	for i := 0; i < len(args); i++ {
		value := args[i]
		if value == "--config" || value == "-config" {
			i++
			if i == len(args) {
				return "", nil, fmt.Errorf("--config requires a file")
			}
			path = args[i]
		} else if strings.HasPrefix(value, "--config=") || strings.HasPrefix(value, "-config=") {
			path = strings.SplitN(value, "=", 2)[1]
		} else {
			rest = append(rest, value)
		}
	}
	return path, rest, nil
}

func readJSON(path string, target any, strict bool) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 128<<20))
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON in %s", path)
	}
	return nil
}

// Load builds the configuration of a data root from the built-in settings
// and its local settings file (path, which need not exist), then applies the
// prepared game profile. Relative paths are resolved from the data root.
func Load(path string) (Config, error) {
	c := Defaults()
	absolute, err := filepath.Abs(path)
	if err != nil {
		return c, err
	}
	if data, err := os.ReadFile(absolute); err == nil {
		var local, merged map[string]any
		if err = json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &local); err != nil {
			return c, fmt.Errorf("decode %s: %w", absolute, err)
		}
		// Game values come from the prepared data, never from settings.
		for _, key := range []string{"client", "patch", "contracts", "schemaVersion"} {
			delete(local, key)
		}
		defaults, err := json.Marshal(c)
		if err != nil {
			return c, err
		}
		if err = json.Unmarshal(defaults, &merged); err != nil {
			return c, err
		}
		overlay(merged, local)
		if data, err = json.Marshal(merged); err != nil {
			return c, err
		}
		// Unknown keys are ignored: a release may retire a setting.
		c = Config{}
		if err = json.Unmarshal(data, &c); err != nil {
			return c, fmt.Errorf("decode %s: %w", absolute, err)
		}
	} else if !os.IsNotExist(err) {
		return c, err
	}
	c.Path = absolute
	c.Root = filepath.Dir(absolute)
	c.Program = ProgramDirectory()
	root := c.Root
	c.Protocol = c.Client.SDKVersion
	c.ExtraHosts = append([]string(nil), c.Android.RedirectHosts...)
	if profile, err := ActiveGame(root); err == nil {
		c = c.WithGame(profile)
	}
	if c.Android.Serial == "" {
		var selected struct{ Serial string }
		if readJSON(filepath.Join(root, "data", "device.json"), &selected, false) == nil {
			c.Android.Serial = selected.Serial
		}
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate server config: %w", err)
	}
	for _, value := range []*string{&c.Runtime.Database, &c.Runtime.Certificate, &c.Runtime.PrivateKey, &c.Runtime.CertificateAuthority, &c.Runtime.TrafficLog, &c.Runtime.RuntimeDirectory, &c.Data.MasterData, &c.Data.Images} {
		if *value != "" && !filepath.IsAbs(*value) {
			*value = filepath.Join(root, filepath.FromSlash(*value))
		}
	}
	return c, nil
}

// GenerationRoot holds the imported data generations of a data root.
func GenerationRoot(root string) string { return filepath.Join(root, "data", "generations") }

// ActiveGame reads the game profile of the active data generation.
func ActiveGame(root string) (gamerev.Profile, error) {
	var active struct {
		Key string `json:"key"`
	}
	var profile gamerev.Profile
	if err := readJSON(filepath.Join(GenerationRoot(root), "active.json"), &active, false); err != nil {
		return profile, err
	}
	if len(active.Key) != 64 || strings.Trim(active.Key, "0123456789abcdef") != "" {
		return profile, fmt.Errorf("invalid active generation")
	}
	if err := readJSON(filepath.Join(GenerationRoot(root), active.Key, gamerev.ProfileFile), &profile, false); err != nil {
		return profile, err
	}
	return profile, profile.Validate()
}

// HasGame reports whether a game profile is applied.
func (c Config) HasGame() bool { return c.Game.Asset != "" }

// WithGame applies a game profile. The response protocol version and the
// extra hosts stay those of the settings.
func (c Config) WithGame(p gamerev.Profile) Config {
	response := c.Client.ResponseProtocolVersion
	c.Client = p.Client
	c.Client.ResponseProtocolVersion = response
	c.Patch = p.Patch
	c.Game = p.Revision
	hosts := append([]string(nil), p.RedirectHosts...)
	for _, h := range c.ExtraHosts {
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	c.Android.RedirectHosts = hosts
	return c
}

// Validate checks the settings, and the game profile when one is applied.
func (c Config) Validate() error {
	for _, address := range []string{c.Runtime.Address, c.Runtime.AdminAddress, c.Runtime.LauncherAddress} {
		if _, _, err := net.SplitHostPort(address); err != nil {
			return fmt.Errorf("invalid listen address %q", address)
		}
	}
	for _, address := range []string{c.Runtime.AdminAddress, c.Runtime.LauncherAddress} {
		host, _, _ := net.SplitHostPort(address)
		if host != "127.0.0.1" {
			return fmt.Errorf("administration must listen on 127.0.0.1")
		}
	}
	if c.Runtime.AdminAddress == c.Runtime.LauncherAddress {
		return fmt.Errorf("admin and launcher addresses must differ")
	}
	for name, value := range map[string]string{"database": c.Runtime.Database, "certificate": c.Runtime.Certificate, "privateKey": c.Runtime.PrivateKey, "certificateAuthority": c.Runtime.CertificateAuthority, "trafficLog": c.Runtime.TrafficLog, "runtimeDirectory": c.Runtime.RuntimeDirectory, "android.package": c.Android.Package, "android.activity": c.Android.Activity} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	for _, host := range c.Android.RedirectHosts {
		if !regexp.MustCompile(`^[a-zA-Z0-9.-]+$`).MatchString(host) {
			return fmt.Errorf("invalid redirect host %q", host)
		}
	}
	for _, pair := range [][2]string{{c.Protocol, `^v\d+\.\d+\.\d+$`}, {c.Client.ResponseProtocolVersion, `^v\d+\.\d+\.\d+$`}} {
		if !regexp.MustCompile(pair[1]).MatchString(pair[0]) {
			return fmt.Errorf("invalid protocol version %q", pair[0])
		}
	}
	if !c.HasGame() {
		return nil
	}
	return c.ValidateGame()
}

// ValidateGame checks the applied game profile.
func (c Config) ValidateGame() error {
	if !c.HasGame() {
		return fmt.Errorf("the game data has not been prepared")
	}
	p := c.Client
	patterns := [][2]string{
		{p.AppVersion, `^\d+\.\d+\.\d+$`}, {p.SDKVersion, `^v\d+\.\d+\.\d+$`},
		{p.ResponseProtocolVersion, `^v\d+\.\d+\.\d+$`}, {p.ClientSDKVersion, `^\d+\.\d+\.\d+$`},
		{p.BuildHash, `^[a-f0-9]{40}$`}, {p.MasterMemoryAladdinHash, `^[a-f0-9]{16}$`},
		{p.AndroidAssetAladdinHash, `^[a-f0-9]{16}$`},
	}
	for _, pair := range patterns {
		if !regexp.MustCompile(pair[1]).MatchString(pair[0]) {
			return fmt.Errorf("invalid release value %q", pair[0])
		}
	}
	if p.BaaSSDKVersion == "" || p.PlayerAPIHost == "" || p.BaaSHost == "" {
		return fmt.Errorf("client SDK and hosts are required")
	}
	u, err := url.Parse(p.AssetBaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("invalid assetBaseURL")
	}
	if err := c.Patch.Validate(); err != nil {
		return fmt.Errorf("invalid patch: %w", err)
	}
	if c.Patch.Version != c.Client.AppVersion {
		return fmt.Errorf("patch version and client version differ")
	}
	if len(c.Android.RedirectHosts) == 0 {
		return fmt.Errorf("redirectHosts are required")
	}
	return nil
}
