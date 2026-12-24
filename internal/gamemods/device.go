package gamemods

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/gamerev"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/provision"
)

func init() {
	// The game deletes the release indexes once it uses those of a build;
	// they are needed again to prepare data or to start a server.
	android.RestoreIndex = func(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, relative string) error {
		local := filepath.Join(Dir(cfg), "originals", filepath.FromSlash(relative))
		if _, err := os.Stat(local); err != nil {
			return err
		}
		return push(ctx, runner, source, local, relative)
	}
	// A device running a build still runs the release it was built from.
	provision.ModIndexes = func(cfg configuration.Config) gamerev.ModIndexes {
		mods := gamerev.ModIndexes{Assets: map[string]string{}, Masters: map[string]string{}}
		entries, _ := os.ReadDir(filepath.Join(Dir(cfg), "builds"))
		for _, entry := range entries {
			var m Manifest
			if !entry.IsDir() || readJSON(filepath.Join(Dir(cfg), "builds", entry.Name(), "manifest.json"), &m) != nil {
				continue
			}
			if m.Index.Asset != "" && m.Base.Asset != "" && m.Index.Asset != m.Base.Asset {
				mods.Assets[m.Index.Asset] = m.Base.Asset
			}
			if m.Index.Master != "" && m.Base.Master != "" && m.Index.Master != m.Base.Master {
				mods.Masters[m.Index.Master] = m.Base.Master
			}
		}
		return mods
	}
}

func shell(ctx context.Context, runner android.Runner, source android.Source, command string) (string, error) {
	if source.UseSU {
		command = "su -c " + android.ShellQuote(command)
	}
	out, err := runner.Run(ctx, "adb", "-s", source.Serial, "shell", command)
	return string(out), err
}

// attempts is how many times a copy is tried: over Wi-Fi an adb command
// can fail once (exit 255, no output) and pass when sent again.
const attempts = 3

// push copies a file to the game's files folder (relative path). The game
// folder is usually writable by ADB; otherwise (a real phone: adb cannot
// chown files in Android/data) the file goes through a temporary file
// copied as root. Either way the file is replaced, not rewritten, so a
// running game keeps reading the one it opened.
func push(ctx context.Context, runner android.Runner, source android.Source, local, relative string) error {
	var err error
	for i := 0; i < attempts; i++ {
		if err = pushOnce(ctx, runner, source, local, relative); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func pushOnce(ctx context.Context, runner android.Runner, source android.Source, local, relative string) error {
	target := path.Join(source.Root, relative)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if _, err := runner.Run(ctx, "adb", "-s", source.Serial, "push", local, target); err == nil {
		return nil
	}
	temporary := "/data/local/tmp/ptcgp-gamemods-" + strconv.Itoa(os.Getpid()) + ".tmp"
	if out, err := runner.Run(ctx, "adb", "-s", source.Serial, "push", local, temporary); err != nil {
		return fmt.Errorf("copy %s to the device: %w (%s)", relative, err, strings.TrimSpace(string(out)))
	}
	partial := target + ".partial"
	command := "mkdir -p " + android.ShellQuote(path.Dir(target)) + " && cp " + android.ShellQuote(temporary) + " " + android.ShellQuote(partial) + " && chmod 666 " + android.ShellQuote(partial) + " && mv -f " + android.ShellQuote(partial) + " " + android.ShellQuote(target) + "; r=$?; rm -f " + android.ShellQuote(temporary) + "; exit $r"
	if out, err := shell(ctx, runner, source, command); err != nil {
		return fmt.Errorf("copy %s to the device: %w (%s)", relative, err, strings.TrimSpace(out))
	}
	return nil
}

// transfer is a local file and where it goes in the game's files folder.
type transfer struct{ local, relative string }

// pushAll copies many files to the game's files folder in one adb push and
// one shell command, whatever their number: file by file, a build takes
// thousands of adb commands, too slow over Wi-Fi and too fragile (one
// failed command stops the install). The files are gathered in a folder on
// the PC, pushed to a temporary folder of the device, then each one is
// replaced (not rewritten) in the game folder.
func pushAll(ctx context.Context, runner android.Runner, source android.Source, files []transfer) error {
	switch len(files) {
	case 0:
		return nil
	case 1:
		return push(ctx, runner, source, files[0].local, files[0].relative)
	}
	staging, err := os.MkdirTemp("", "ptcgp-gamemods-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, f := range files {
		if err := stage(f.local, filepath.Join(staging, filepath.FromSlash(f.relative))); err != nil {
			return fmt.Errorf("prepare %s for the device: %w", f.relative, err)
		}
	}
	for i := 0; i < attempts; i++ {
		if err = pushAllOnce(ctx, runner, source, staging, len(files)); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func pushAllOnce(ctx context.Context, runner android.Runner, source android.Source, staging string, count int) error {
	remote := "/data/local/tmp/ptcgp-gamemods-" + strconv.Itoa(os.Getpid()) + ".stage"
	// adb push copies a folder as the remote path only when that path does
	// not exist yet (otherwise inside it).
	if out, err := shell(ctx, runner, source, "rm -rf "+android.ShellQuote(remote)); err != nil {
		return fmt.Errorf("prepare the copy to the device: %w (%s)", err, strings.TrimSpace(out))
	}
	pushCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	out, err := runner.Run(pushCtx, "adb", "-s", source.Serial, "push", staging, remote)
	cancel()
	if err != nil {
		return fmt.Errorf("copy %d game files to the device: %w (%s)", count, err, strings.TrimSpace(string(out)))
	}
	script := "cd " + android.ShellQuote(remote) + ` && find . -type f | while read f; do t=` + android.ShellQuote(source.Root) + `/"${f#./}"; mkdir -p "${t%/*}" && cp "$f" "$t.partial" && chmod 666 "$t.partial" && mv -f "$t.partial" "$t" || { echo "failed: $t"; exit 1; }; done; r=$?; cd /; rm -rf ` + android.ShellQuote(remote) + "; exit $r"
	moveCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	text, err := shell(moveCtx, runner, source, script)
	cancel()
	if err != nil {
		return fmt.Errorf("place %d game files on the device: %w (%s)", count, err, strings.TrimSpace(text))
	}
	return nil
}

// stage puts a file in the staging folder: a hard link when possible (no
// copy of a 70 MB build), a copy otherwise.
func stage(local, staged string) error {
	if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
		return err
	}
	if os.Link(local, staged) == nil {
		return nil
	}
	data, err := os.ReadFile(local)
	if err != nil {
		return err
	}
	return os.WriteFile(staged, data, 0o600)
}

// maxCommand bounds one adb shell command line: a build can list hundreds of
// files, more than one command line takes. LDPlayer's su rejects (exit 255)
// a command over 4096 bytes, and quoting for su makes it longer still.
const maxCommand = 3000

// batches splits `prefix arg…` into commands of at most maxCommand bytes.
func batches(prefix string, args []string) []string {
	var out []string
	command := ""
	for _, a := range args {
		q := " " + android.ShellQuote(a)
		if command != "" && len(command)+len(q) > maxCommand {
			out = append(out, command)
			command = ""
		}
		if command == "" {
			command = prefix
		}
		command += q
	}
	if command != "" {
		out = append(out, command)
	}
	return out
}

// missing returns the files (relative to the game folder) that are not
// readable on the device.
func missing(ctx context.Context, runner android.Runner, source android.Source, files []string) ([]string, error) {
	var out []string
	for _, command := range batches("cd "+android.ShellQuote(source.Root)+" && for f in", files) {
		text, err := shell(ctx, runner, source, command+`; do [ -r "$f" ] || echo "$f"; done`)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(text, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				out = append(out, line)
			}
		}
	}
	return out, nil
}

// matches reports whether a device file has the content of a local file.
func matches(ctx context.Context, runner android.Runner, source android.Source, local, relative string) bool {
	data, err := os.ReadFile(local)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(data)
	out, err := shell(ctx, runner, source, "sha256sum "+android.ShellQuote(path.Join(source.Root, relative)))
	fields := strings.Fields(out)
	return err == nil && len(fields) > 0 && strings.EqualFold(fields[0], hex.EncodeToString(sum[:]))
}

func indexPath(namespace, hash string) string {
	return path.Join("Sharin.Resources", namespace, "index", hash[:2], hash+".aladin")
}

// placed is where a build file goes on the device: its indexes replace the
// release ones, the other files keep their new names.
func placed(m Manifest, file string) string {
	switch file {
	case indexPath("Default", m.Index.Asset):
		return indexPath("Default", m.Base.Asset)
	case indexPath("aladin", m.Index.Master):
		return indexPath("aladin", m.Base.Master)
	}
	return file
}

func isIndex(m Manifest, file string) bool { return placed(m, file) != file }

// installed reports whether a build is on the device: its files are there
// and the release indexes are those of the build.
func (s *Store) installed(ctx context.Context, runner android.Runner, source android.Source, id string, m Manifest) bool {
	var files []string
	for _, f := range m.Files {
		if !isIndex(m, f) {
			files = append(files, f)
			continue
		}
		if !matches(ctx, runner, source, filepath.Join(s.buildDir(id), "files", filepath.FromSlash(f)), placed(m, f)) {
			return false
		}
	}
	left, err := missing(ctx, runner, source, files)
	return err == nil && len(left) == 0
}

// install copies a build to a device and records it. The blob folders go in
// one copy each (file by file for what that copy missed), the indexes last,
// once every file they list is there.
func (s *Store) install(ctx context.Context, runner android.Runner, source android.Source, id string, m Manifest, step func(string)) error {
	if step != nil {
		step(fmt.Sprintf("Copying %d modified game files to %s", len(m.Files), source.Serial))
	}
	local := func(f string) string { return filepath.Join(s.buildDir(id), "files", filepath.FromSlash(f)) }
	var blobs, indexes []string
	folders := map[string]bool{}
	for _, f := range m.Files {
		if isIndex(m, f) {
			indexes = append(indexes, f)
			continue
		}
		blobs = append(blobs, f)
		// Sharin.Resources/<namespace>/blob/<xx>/<name>
		folders[path.Dir(path.Dir(f))] = true
	}
	for folder := range folders {
		copyCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		_, _ = runner.Run(copyCtx, "adb", "-s", source.Serial, "push", local(folder), path.Join(source.Root, path.Dir(folder))+"/")
		cancel()
	}
	left, err := missing(ctx, runner, source, blobs)
	if err != nil {
		return fmt.Errorf("check the modified game files on %s: %w", source.Serial, err)
	}
	var copies []transfer
	for _, f := range left {
		copies = append(copies, transfer{local(f), placed(m, f)})
	}
	if err := pushAll(ctx, runner, source, copies); err != nil {
		return err
	}
	// Recorded before the indexes change, so that leaving Local restores the
	// original game even when this copy fails halfway.
	if err := s.setInstalled(source.Serial, &Installation{Build: id, Asset: m.Index.Asset, Master: m.Index.Master, Limits: m.Limits()}); err != nil {
		return err
	}
	for _, f := range indexes {
		if err := push(ctx, runner, source, local(f), placed(m, f)); err != nil {
			return err
		}
	}
	if !s.installed(ctx, runner, source, id, m) {
		return fmt.Errorf("the modified game files are missing on %s after the copy", source.Serial)
	}
	return nil
}

// restore puts the original files back on a device and forgets its build.
func (s *Store) restore(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, step func(string)) error {
	i, ok := s.Installed(source.Serial)
	if !ok {
		return nil
	}
	if step != nil {
		step("Restoring the original game files on " + source.Serial)
	}
	indexes := []string{indexPath("Default", cfg.Client.AndroidAssetAladdinHash), indexPath("aladin", cfg.Client.MasterMemoryAladdinHash)}
	original := func(f string) string { return filepath.Join(s.dir, "originals", filepath.FromSlash(f)) }
	m, err := s.Manifest(i.Build)
	if err == nil {
		// The original files the release indexes list, in case the game
		// removed them (it removes the files no index of its own lists).
		var kept []string
		for _, f := range m.Originals {
			if _, statErr := os.Stat(original(f)); statErr == nil {
				kept = append(kept, f)
			}
		}
		gone, checkErr := missing(ctx, runner, source, kept)
		if checkErr != nil {
			return fmt.Errorf("check the original game files on %s: %w", source.Serial, checkErr)
		}
		var copies []transfer
		for _, f := range gone {
			copies = append(copies, transfer{original(f), f})
		}
		if err := pushAll(ctx, runner, source, copies); err != nil {
			return err
		}
	}
	for _, f := range indexes {
		if _, statErr := os.Stat(original(f)); statErr != nil {
			return fmt.Errorf("the original game files are missing on this PC; download the game data again in official mode")
		}
		if err := push(ctx, runner, source, original(f), f); err != nil {
			return err
		}
		if !matches(ctx, runner, source, original(f), f) {
			return fmt.Errorf("the original game files could not be restored on %s; download the game data again in official mode", source.Serial)
		}
	}
	if err == nil && len(m.Files) > 0 {
		// Nothing lists the modified files any more.
		var files []string
		for _, f := range m.Files {
			if !isIndex(m, f) {
				files = append(files, path.Join(source.Root, f))
			}
		}
		for _, command := range batches("rm -f", files) {
			_, _ = shell(ctx, runner, source, command)
		}
	}
	return s.setInstalled(source.Serial, nil)
}

// Result is the outcome of an Apply.
type Result struct {
	Build         string   `json:"build"`
	Modifications []Report `json:"modifications"`
}

// Apply builds the saved settings of the device of source for the game
// version of cfg and installs the build on it; a device in official mode
// (local false) gets only the modifications kept in official mode. Without
// enabled modification it restores the original game.
func (s *Store) Apply(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, local bool, step func(string)) (Result, error) {
	s.work.Lock()
	defer s.work.Unlock()
	if source.Serial == "" {
		return Result{}, errNoDevice
	}
	serial := source.Serial
	settings := s.Settings(serial)
	if err := settings.Validate(); err != nil {
		return Result{}, err
	}
	if len(settings.enabled()) == 0 {
		if err := s.restore(ctx, runner, cfg, source, step); err != nil {
			return Result{}, err
		}
		// Native modifications stay applied: the server installs them.
		return Result{Modifications: nativeReports(settings)}, s.setApplied(serial, settings.nativeOnly(), nil)
	}
	id, m, err := s.build(ctx, cfg, source, settings, step)
	if err != nil {
		return Result{}, err
	}
	result := Result{Build: id, Modifications: append(m.Modifications, nativeReports(settings)...)}
	if m.Index.Asset == m.Base.Asset && m.Index.Master == m.Base.Master {
		// Nothing could be applied (every modification is incompatible).
		if err := s.restore(ctx, runner, cfg, source, step); err != nil {
			return result, err
		}
		return result, s.setApplied(serial, settings.nativeOnly(), nil)
	}
	limits := m.Limits()
	if !local {
		// Built in full all the same: checked now, ready for Local.
		official := settings.official()
		if err := s.bring(ctx, runner, cfg, source, &official, step); err != nil {
			return result, err
		}
		return result, s.setApplied(serial, &settings, &limits)
	}
	if err := s.install(ctx, runner, source, id, m, step); err != nil {
		return result, err
	}
	return result, s.setApplied(serial, &settings, &limits)
}

// Restore puts the original game back on the device of source and turns
// its modifications off.
func (s *Store) Restore(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, step func(string)) error {
	s.work.Lock()
	defer s.work.Unlock()
	if source.Serial == "" {
		return errNoDevice
	}
	if err := s.restore(ctx, runner, cfg, source, step); err != nil {
		return err
	}
	// Everything off; the settings of each modification stay.
	off := s.Settings(source.Serial)
	for id, e := range off.Modifications {
		e.Enabled, e.Official = false, false
		off.Modifications[id] = e
	}
	if err := s.SaveSettings(source.Serial, off); err != nil {
		return err
	}
	return s.setApplied(source.Serial, nil, nil)
}

// EnsureLocal brings a device switching to Local to the applied
// modifications: it installs (building first after a game update) the
// applied build when the device lacks it, and restores the original game on
// a device that still has a build after a restoration.
func (s *Store) EnsureLocal(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, step func(string)) error {
	s.work.Lock()
	defer s.work.Unlock()
	return s.bring(ctx, runner, cfg, source, s.applied(source.Serial), step)
}

// bring installs the build of target on a device that lacks it (building
// first after a game update), or restores the original game when target has
// no enabled modification.
func (s *Store) bring(ctx context.Context, runner android.Runner, cfg configuration.Config, source android.Source, target *Settings, step func(string)) error {
	current, has := s.Installed(source.Serial)
	if target == nil || len(target.enabled()) == 0 {
		if !has {
			return nil
		}
		return s.restore(ctx, runner, cfg, source, step)
	}
	id, cached := s.cachedBuild(ctx, cfg, *target)
	if has && cached && current.Build == id {
		if m, err := s.Manifest(id); err == nil && s.installed(ctx, runner, source, id, m) {
			return nil
		}
	}
	id, m, err := s.build(ctx, cfg, source, *target, step)
	if err != nil {
		return err
	}
	if m.Index.Asset == m.Base.Asset && m.Index.Master == m.Base.Master {
		return s.restore(ctx, runner, cfg, source, step)
	}
	return s.install(ctx, runner, source, id, m, step)
}

// LeaveLocal puts the original game back on a device leaving Local: the
// official servers must not get the modified game. Only the modifications
// kept in official mode stay (as a build of their own); when that build
// fails, the original game comes back. The applied settings are kept, so
// the device gets its full build again when it returns to Local.
func (s *Store) LeaveLocal(ctx context.Context, runner android.Runner, cfg configuration.Config, serial string, step func(string)) error {
	s.work.Lock()
	defer s.work.Unlock()
	if serial == "" {
		return nil
	}
	var official *Settings
	if applied := s.applied(serial); applied != nil {
		if o := applied.official(); len(o.enabled()) > 0 {
			official = &o
		}
	}
	if _, ok := s.Installed(serial); !ok && official == nil {
		return nil
	}
	check := cfg
	check.Android.Serial = serial
	source, err := android.Inspect(ctx, runner, check)
	if err != nil {
		return err
	}
	if official != nil {
		err := s.bring(ctx, runner, cfg, source, official, step)
		if err == nil {
			return nil
		}
		if step != nil {
			step("Modifications kept in official mode not installed: " + err.Error())
		}
	}
	return s.restore(ctx, runner, cfg, source, step)
}

// nativeReports are the results of the enabled Native modifications: they
// are not built, so they always apply (their library checks the game when
// it loads).
func nativeReports(settings Settings) []Report {
	var out []Report
	for _, id := range settings.native() {
		out = append(out, Report{ID: id, Status: "applied"})
	}
	return out
}

// Status is the state of the modifications for the page.
type Status struct {
	// Serial is the device the state is for.
	Serial   string       `json:"serial"`
	Settings Settings     `json:"settings"`
	Catalog  []Definition `json:"catalog"`
	// Applied reports whether modifications are applied to the device.
	Applied bool `json:"applied"`
	// Pending reports saved settings that differ from the applied ones.
	Pending bool `json:"pending"`
	// Modifications are the results of the applied build, if known.
	Modifications []Report `json:"modifications"`
	// Device is the current device's installation, if any.
	Device *Installation `json:"device,omitempty"`
	// Models are the battle AI models imported for the custom battle AI.
	Models []Model `json:"models"`
}

// Status returns the page state for the device serial.
func (s *Store) Status(ctx context.Context, cfg configuration.Config, serial string) Status {
	settings := s.Settings(serial)
	applied := s.applied(serial)
	st := Status{Serial: serial, Settings: settings, Catalog: Catalog, Applied: applied != nil, Modifications: []Report{}, Models: s.Models()}
	if applied != nil {
		a, _ := jsonEqual(settings.enabled(), applied.enabled())
		m, _ := jsonEqual(settings.modes(), applied.modes())
		st.Pending = !a || !m
		if len(applied.enabled()) > 0 {
			if id, ok := s.cachedBuild(ctx, cfg, *applied); ok {
				if m, err := s.Manifest(id); err == nil {
					st.Modifications = m.Modifications
				}
			}
		}
		st.Modifications = append(st.Modifications, nativeReports(*applied)...)
	} else {
		st.Pending = len(settings.enabled()) > 0 || len(settings.native()) > 0
	}
	if i, ok := s.Installed(serial); ok && serial != "" {
		st.Device = &i
	}
	return st
}
