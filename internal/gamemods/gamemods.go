// Package gamemods manages the modifications of the game itself: game files
// rebuilt from the originals of the installed game version by the desktop
// application (`gamemods build`) and installed on each device.
//
// A modified file goes to the device under a new name (the game checks that
// a file's name is the hash of its content), and the release indexes are
// replaced in place by indexes that point to them. The game checks the
// files listed by an index, not the index itself, and the server keeps
// announcing the release revision: the game sees no new data to download.
// That also means the official servers would get the modified game, so the
// original files are put back when a device leaves Local, except for the
// modifications the user chose to keep in official mode: the device then
// gets a build of those only.
//
// Each device has its own choices: per modification, off, Local only, or
// Local and official mode.
//
// The originals stay on the PC (data/game-mods/originals) so that the
// original game can be restored at any time. Builds are cached per game
// version, settings and engine (data/game-mods/builds/<id>).
package gamemods

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

// Limits are what the game of a device can show when opening packs.
type Limits struct {
	// PackCounts are the pack counts one opening can return.
	PackCounts []int `json:"packCounts"`
	// MaxCards is the largest number of cards per pack.
	MaxCards int `json:"maxCards"`
}

// OfficialLimits are those of the unmodified game.
func OfficialLimits() Limits {
	return Limits{PackCounts: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, MaxCards: 11}
}

// Allows reports whether one opening can return count packs.
func (l Limits) Allows(count int) bool {
	for _, c := range l.PackCounts {
		if c == count {
			return true
		}
	}
	return false
}

// Definition describes one modification of the catalog.
type Definition struct {
	ID       string          `json:"id"`
	Defaults json.RawMessage `json:"defaults"`
	// Official reports a modification that may be kept in official mode.
	Official bool `json:"official,omitempty"`
	// Native reports a modification of the game's code rather than its
	// files: it is not built.
	Native bool `json:"native,omitempty"`
	// Module is the game module (native/android/mods/<Module>) the server
	// installs on the devices where the modification is applied (see
	// NativeModules), in local and official mode alike: all of a Native
	// modification, or the part of a built one that game files cannot do.
	Module string `json:"-"`
	// normalize validates settings and returns their canonical form.
	normalize func(json.RawMessage) (json.RawMessage, error)
}

// Catalog lists every modification, in display order. Adding one: its
// build step in the desktop application (native/importer/src/gamemods), or
// its game module for a Native one (native/android/README.md), an entry
// here and its card and translations in the desktop page.
var Catalog = []Definition{
	{ID: "boosters", Defaults: json.RawMessage(`{"cards":20,"packCounts":[15,50]}`), normalize: normalizeBoosters},
	// Interface files built on the PC, and a game module for the screens of
	// the game package (start-up, transition window).
	{ID: "darkMode", Defaults: json.RawMessage(`{}`), Official: true, Module: nativemods.DarkMode, normalize: noSettings},
	// The Auto button of versus battles, played by the game's battle AI.
	{ID: AutoBattle, Defaults: json.RawMessage(`{}`), Official: true, Native: true, Module: nativemods.Auto, normalize: noSettings},
	// The game's battle AI model (solo opponents and the versus Auto
	// button) replaced with a model imported on the panel. Local mode
	// only: official mode always gets the game's own AI back.
	{ID: CustomBattleAI, Defaults: json.RawMessage(`{"model":"","sha256":""}`), normalize: normalizeCustomBattleAI},
	// The whole game played faster. Local mode only.
	{ID: GameSpeed, Defaults: json.RawMessage(`{"speed":2}`), Native: true, Module: nativemods.Speed, normalize: normalizeGameSpeed},
}

// AutoBattle is the id of the versus auto-battle modification.
const AutoBattle = "autoBattle"

// noSettings is the normalize of a modification without settings.
func noSettings(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`{}`), nil }

func definition(id string) (Definition, bool) {
	for _, d := range Catalog {
		if d.ID == id {
			return d, true
		}
	}
	return Definition{}, false
}

// BoosterSettings are the settings of the "boosters" modification.
type BoosterSettings struct {
	Cards      int   `json:"cards"`
	PackCounts []int `json:"packCounts"`
}

// MaxCards bounds the cards per pack only for sanity: the build adds as
// many card views as chosen.
const MaxCards = 9999

func normalizeBoosters(raw json.RawMessage) (json.RawMessage, error) {
	var s BoosterSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("invalid settings")
	}
	if err := validateBoosters(s); err != nil {
		return nil, err
	}
	if s.PackCounts == nil {
		s.PackCounts = []int{}
	}
	sort.Ints(s.PackCounts)
	return json.Marshal(s)
}

func validateBoosters(s BoosterSettings) error {
	if s.Cards < 1 || s.Cards > MaxCards {
		return fmt.Errorf("cards per pack: 1 to %d", MaxCards)
	}
	seen := map[int]bool{}
	for _, c := range s.PackCounts {
		if c <= 10 {
			return fmt.Errorf("pack count %d: counts up to 10 already exist", c)
		}
		if c > 9999 {
			return fmt.Errorf("pack count %d is too large", c)
		}
		if strings.HasPrefix(strconv.Itoa(c), "10") {
			return fmt.Errorf("pack count %d would break the official 10-pack opening", c)
		}
		if seen[c] {
			return fmt.Errorf("pack count %d is listed twice", c)
		}
		seen[c] = true
	}
	for _, c := range s.PackCounts {
		for _, d := range s.PackCounts {
			if c != d && strings.HasPrefix(strconv.Itoa(d), strconv.Itoa(c)) {
				return fmt.Errorf("pack counts %d and %d cannot be used together", c, d)
			}
		}
	}
	return nil
}

// Entry is the state of one modification in the settings.
type Entry struct {
	Enabled  bool            `json:"enabled"`
	Settings json.RawMessage `json:"settings,omitempty"`
	// Official keeps the modification in official mode (only for those of
	// the catalog marked Official).
	Official bool `json:"official,omitempty"`
}

// Settings are the modifications chosen on the page.
type Settings struct {
	Modifications map[string]Entry `json:"modifications"`
}

// Validate checks every enabled modification.
func (s Settings) Validate() error {
	_, err := s.normalized()
	return err
}

// normalized returns the settings in canonical form (the build cache key
// depends on it); disabled modifications keep their settings as they are.
func (s Settings) normalized() (Settings, error) {
	out := Settings{Modifications: map[string]Entry{}}
	for id, e := range s.Modifications {
		d, ok := definition(id)
		if !ok {
			return out, fmt.Errorf("unknown modification %q", id)
		}
		if e.Official && !d.Official {
			return out, fmt.Errorf("%s cannot be kept in official mode", id)
		}
		if e.Enabled {
			raw, err := d.normalize(e.Settings)
			if err != nil {
				return out, fmt.Errorf("%s: %w", id, err)
			}
			e.Settings = raw
		}
		out.Modifications[id] = e
	}
	return out, nil
}

func jsonEqual(a, b any) (bool, error) {
	x, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	y, err := json.Marshal(b)
	return string(x) == string(y), err
}

// modes are the enabled modifications and whether each is kept in official
// mode.
func (s Settings) modes() map[string]bool {
	out := map[string]bool{}
	for id, e := range s.Modifications {
		if e.Enabled {
			out[id] = e.Official
		}
	}
	return out
}

// official returns the enabled modifications kept in official mode.
func (s Settings) official() Settings {
	out := Settings{Modifications: map[string]Entry{}}
	for id, e := range s.Modifications {
		if e.Enabled && e.Official {
			out.Modifications[id] = e
		}
	}
	return out
}

// enabled lists the enabled modifications built into game files, sorted by
// id, as sent to a build.
func (s Settings) enabled() []map[string]any {
	ids := make([]string, 0, len(s.Modifications))
	for id, e := range s.Modifications {
		if d, ok := definition(id); e.Enabled && ok && !d.Native {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, map[string]any{"id": id, "settings": s.Modifications[id].Settings})
	}
	return out
}

// native lists the enabled Native modifications, sorted.
func (s Settings) native() []string {
	ids := []string{}
	for id, e := range s.Modifications {
		if d, ok := definition(id); e.Enabled && ok && d.Native {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// nativeOnly is s without its built modifications, or nil when no Native
// modification is enabled.
func (s Settings) nativeOnly() *Settings {
	if len(s.native()) == 0 {
		return nil
	}
	out := Settings{Modifications: map[string]Entry{}}
	for _, id := range s.native() {
		out.Modifications[id] = s.Modifications[id]
	}
	return &out
}

// Installation is the build installed on a device.
type Installation struct {
	Build  string `json:"build"`
	Asset  string `json:"asset"`
	Master string `json:"master"`
	Limits Limits `json:"limits"`
}

// deviceState is the modification state of one device.
type deviceState struct {
	Settings Settings `json:"settings"`
	// Applied are the settings of the last Apply on the device: switching
	// modes installs their build. Nil after a restoration.
	Applied *Settings `json:"applied,omitempty"`
	// Limits are those of the last applied build.
	Limits *Limits `json:"limits,omitempty"`
}

type state struct {
	// Devices holds each device's state, by serial.
	Devices map[string]deviceState `json:"devices,omitempty"`
	// Settings, Applied and Limits are the single state of earlier
	// versions, shared by every device: a device without a state of its
	// own starts from it.
	Settings Settings  `json:"settings"`
	Applied  *Settings `json:"applied,omitempty"`
	Limits   *Limits   `json:"limits,omitempty"`
}

// Store is the game modification state of one data directory.
type Store struct {
	dir string
	mu  sync.Mutex
	// work serializes builds and device changes.
	work sync.Mutex
	// models serializes imports and removals of battle AI models.
	models  sync.Mutex
	state   state
	devices map[string]Installation
}

var (
	storesMu sync.Mutex
	stores   = map[string]*Store{}
)

// Dir is the game modification directory of a configuration.
func Dir(cfg configuration.Config) string {
	return filepath.Join(filepath.Dir(cfg.Runtime.Database), "game-mods")
}

// Open returns the store of dir, shared by the whole process: the panel and
// every device server read the same installations.
func Open(dir string) *Store {
	storesMu.Lock()
	defer storesMu.Unlock()
	if s, ok := stores[dir]; ok {
		return s
	}
	s := &Store{dir: dir, devices: map[string]Installation{}}
	_ = readJSON(filepath.Join(dir, "settings.json"), &s.state)
	_ = readJSON(filepath.Join(dir, "devices.json"), &s.devices)
	if s.state.Settings.Modifications == nil {
		s.state.Settings.Modifications = map[string]Entry{}
	}
	stores[dir] = s
	return s
}

// ForConfig opens the store of a configuration.
func ForConfig(cfg configuration.Config) *Store { return Open(Dir(cfg)) }

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// device returns the state of serial, without the modifications the
// catalog no longer has. Call with s.mu held.
func (s *Store) device(serial string) deviceState {
	d := s.storedDevice(serial)
	d.Settings = known(d.Settings)
	if d.Applied != nil {
		applied := known(*d.Applied)
		d.Applied = &applied
	}
	return d
}

// known drops the modifications missing from the catalog.
func known(in Settings) Settings {
	out := Settings{Modifications: map[string]Entry{}}
	for id, e := range in.Modifications {
		if _, ok := definition(id); ok {
			out.Modifications[id] = e
		}
	}
	return out
}

func (s *Store) storedDevice(serial string) deviceState {
	if d, ok := s.state.Devices[serial]; ok {
		return d
	}
	// The shared state of earlier versions, where a Native modification
	// always stayed in official mode.
	keep := func(in Settings) Settings {
		out := Settings{Modifications: map[string]Entry{}}
		for id, e := range in.Modifications {
			if d, ok := definition(id); ok && d.Native && e.Enabled {
				e.Official = true
			}
			out.Modifications[id] = e
		}
		return out
	}
	d := deviceState{Settings: keep(s.state.Settings), Limits: s.state.Limits}
	if s.state.Applied != nil {
		applied := keep(*s.state.Applied)
		d.Applied = &applied
	}
	return d
}

// setDevices stores the states of the given devices. Call with s.mu held.
func (s *Store) setDevices(states map[string]deviceState) error {
	next := s.state
	next.Devices = make(map[string]deviceState, len(s.state.Devices)+len(states))
	for k, v := range s.state.Devices {
		next.Devices[k] = v
	}
	for k, v := range states {
		next.Devices[k] = v
	}
	if err := writeJSON(filepath.Join(s.dir, "settings.json"), next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// Settings returns the saved settings of serial, with every catalog entry
// present.
func (s *Store) Settings(serial string) Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := s.device(serial).Settings
	out := Settings{Modifications: map[string]Entry{}}
	for _, d := range Catalog {
		e, ok := saved.Modifications[d.ID]
		if !ok || len(e.Settings) == 0 {
			e.Settings = d.Defaults
		}
		out.Modifications[d.ID] = e
	}
	return out
}

// SaveSettings validates and stores the settings of serial.
func (s *Store) SaveSettings(serial string, settings Settings) error {
	settings, err := settings.normalized()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.device(serial)
	d.Settings = settings
	return s.setDevices(map[string]deviceState{serial: d})
}

// NativeModules lists the game modules of the modifications the applied
// settings of serial enable in its mode (local, or official), in catalog
// order: they belong on the device.
func (s *Store) NativeModules(serial string, local bool) []string {
	applied := s.applied(serial)
	if applied == nil {
		return nil
	}
	var modules []string
	for _, d := range Catalog {
		if e := applied.Modifications[d.ID]; d.Module != "" && e.Enabled && (local || e.Official) {
			modules = append(modules, d.Module)
		}
	}
	return modules
}

func (s *Store) applied(serial string) *Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.device(serial).Applied
}

func (s *Store) setApplied(serial string, settings *Settings, limits *Limits) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.device(serial)
	d.Applied, d.Limits = settings, limits
	return s.setDevices(map[string]deviceState{serial: d})
}

// Installed returns the build installed on a device.
func (s *Store) Installed(serial string) (Installation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.devices[serial]
	return i, ok
}

func (s *Store) setInstalled(serial string, i *Installation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]Installation, len(s.devices)+1)
	for k, v := range s.devices {
		next[k] = v
	}
	if i == nil {
		delete(next, serial)
	} else {
		next[serial] = *i
	}
	if err := writeJSON(filepath.Join(s.dir, "devices.json"), next); err != nil {
		return err
	}
	s.devices = next
	return nil
}

// DeviceLimits are the pack limits of a device's game.
func (s *Store) DeviceLimits(serial string) Limits {
	if i, ok := s.Installed(serial); ok && serial != "" && len(i.Limits.PackCounts) > 0 {
		return i.Limits
	}
	return OfficialLimits()
}

// ConfiguredLimits are what the applied modifications of any device allow,
// else the official limits. Pack rules are checked against them; each
// device still opens only what its own game supports.
func (s *Store) ConfiguredLimits() Limits {
	s.mu.Lock()
	defer s.mu.Unlock()
	states := []deviceState{s.device("")}
	for _, d := range s.state.Devices {
		states = append(states, d)
	}
	var out *Limits
	for _, d := range states {
		if d.Applied == nil || d.Limits == nil {
			continue
		}
		if out == nil {
			l := *d.Limits
			l.PackCounts = append([]int(nil), l.PackCounts...)
			out = &l
			continue
		}
		out.MaxCards = max(out.MaxCards, d.Limits.MaxCards)
		for _, c := range d.Limits.PackCounts {
			if !slices.Contains(out.PackCounts, c) {
				out.PackCounts = append(out.PackCounts, c)
			}
		}
	}
	if out == nil {
		return OfficialLimits()
	}
	sort.Ints(out.PackCounts)
	return *out
}

var errNoDevice = errors.New("connect a device with the game first")
