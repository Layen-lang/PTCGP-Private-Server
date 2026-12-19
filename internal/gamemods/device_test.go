package gamemods

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/android"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
)

// fakeDevice is an emulator file system reached through adb push and the
// few shell commands the store sends.
type fakeDevice struct {
	files          map[string][]byte
	longestCommand string
	commands       int
	pushes         int
	// phone refuses adb pushes into this folder (a real phone: adb cannot
	// chown files in Android/data).
	phone string
	// flaky fails the next shell command that places staged files once
	// (Wi-Fi: exit 255, no output).
	flaky bool
}

// exists reports whether a device path is a file or a folder.
func (d *fakeDevice) exists(p string) bool {
	for f := range d.files {
		if f == p || strings.HasPrefix(f, p+"/") {
			return true
		}
	}
	return false
}

func unquote(args string) []string {
	var out []string
	for _, part := range strings.Split(args, "' '") {
		out = append(out, strings.Trim(strings.TrimSpace(part), "'"))
	}
	return out
}

func (d *fakeDevice) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name != "adb" || len(args) < 3 {
		return nil, fmt.Errorf("unexpected %s %v", name, args)
	}
	switch args[2] {
	case "push":
		d.pushes++
		local, target := args[3], args[4]
		if d.phone != "" && strings.HasPrefix(target, d.phone+"/") {
			return []byte("adb: error: remote fchown failed: Operation not permitted"), fmt.Errorf("exit status 1")
		}
		info, err := os.Stat(local)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			data, _ := os.ReadFile(local)
			d.files[target] = data
			return nil, nil
		}
		// A folder pushed into an existing folder lands inside it, otherwise
		// it becomes the target.
		base := strings.TrimSuffix(target, "/")
		if strings.HasSuffix(target, "/") || d.exists(base) {
			base = path.Join(base, filepath.Base(local))
		}
		return nil, filepath.WalkDir(local, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(local, p)
			data, _ := os.ReadFile(p)
			d.files[path.Join(base, filepath.ToSlash(rel))] = data
			return nil
		})
	case "shell":
		command := args[3]
		d.commands++
		if len(command) > len(d.longestCommand) {
			d.longestCommand = command
		}
		switch {
		case strings.HasPrefix(command, "cd ") && strings.Contains(command, "find . -type f"):
			if d.flaky {
				d.flaky = false
				return nil, fmt.Errorf("exit status 255")
			}
			stage, rest, _ := strings.Cut(strings.TrimPrefix(command, "cd "), " && find")
			_, rest, _ = strings.Cut(rest, "t=")
			root, _, _ := strings.Cut(rest, `/"`)
			stage, root = unquote(stage)[0], unquote(root)[0]
			for f, data := range d.files {
				if rel, ok := strings.CutPrefix(f, stage+"/"); ok {
					d.files[path.Join(root, rel)] = data
					delete(d.files, f)
				}
			}
			return nil, nil
		case strings.HasPrefix(command, "rm -rf "):
			stage := unquote(strings.TrimPrefix(command, "rm -rf "))[0]
			for f := range d.files {
				if strings.HasPrefix(f, stage+"/") {
					delete(d.files, f)
				}
			}
			return nil, nil
		case strings.HasPrefix(command, "mkdir -p ") && strings.Contains(command, " && cp "):
			// push's root copy of one file through a temporary file.
			parts := strings.Split(command, " && ")
			cp := unquote(strings.TrimPrefix(parts[1], "cp "))
			move, _, _ := strings.Cut(strings.TrimPrefix(parts[3], "mv -f "), "; r=")
			d.files[unquote(move)[1]] = d.files[cp[0]]
			delete(d.files, cp[0])
			return nil, nil
		case strings.HasPrefix(command, "cd "):
			head, rest, _ := strings.Cut(strings.TrimPrefix(command, "cd "), " && for f in ")
			list, _, _ := strings.Cut(rest, "; do")
			root := unquote(head)[0]
			var out strings.Builder
			for _, f := range unquote(list) {
				if _, ok := d.files[path.Join(root, f)]; !ok {
					out.WriteString(f + "\n")
				}
			}
			return []byte(out.String()), nil
		case strings.HasPrefix(command, "sha256sum "):
			data, ok := d.files[unquote(strings.TrimPrefix(command, "sha256sum "))[0]]
			if !ok {
				return nil, fmt.Errorf("no such file")
			}
			sum := sha256.Sum256(data)
			return []byte(hex.EncodeToString(sum[:]) + "  file\n"), nil
		case strings.HasPrefix(command, "rm -f "):
			for _, f := range unquote(strings.TrimPrefix(command, "rm -f ")) {
				delete(d.files, f)
			}
			return nil, nil
		}
	}
	return nil, fmt.Errorf("unexpected adb %v", args)
}

func TestManyFilesInstallAndRestore(t *testing.T) {
	testManyFiles(t, &fakeDevice{files: map[string][]byte{}})
}

// A real phone over Wi-Fi: adb cannot write the game folder and one
// command fails once. The files go in one push, not one by one.
func TestManyFilesOnPhoneOverWiFi(t *testing.T) {
	device := &fakeDevice{files: map[string][]byte{}, phone: "/data/data/game/files", flaky: true}
	testManyFiles(t, device)
	if device.pushes > 20 {
		t.Fatalf("%d adb pushes for one install and restoration", device.pushes)
	}
}

func testManyFiles(t *testing.T, device *fakeDevice) {
	dir := t.TempDir()
	s := &Store{dir: dir, devices: map[string]Installation{}}
	root := "/data/data/game/files"
	source := android.Source{Serial: "emulator", Root: root}
	cfg := configuration.Config{}
	cfg.Client.AndroidAssetAladdinHash = "a3f18ae638944c4a"
	cfg.Client.MasterMemoryAladdinHash = "88bf93add75e5e52"
	write := func(p string, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A dark-mode-sized build: 800 blobs and the asset index.
	m := Manifest{
		Base:  Indexes{Asset: cfg.Client.AndroidAssetAladdinHash, Master: cfg.Client.MasterMemoryAladdinHash},
		Index: Indexes{Asset: "e67ab5d41b04a1c8", Master: cfg.Client.MasterMemoryAladdinHash},
	}
	id := "build"
	for i := 0; i < 800; i++ {
		f := fmt.Sprintf("Sharin.Resources/Default/blob/%02x/%016x.aladin", i%256, i+1)
		m.Files = append(m.Files, f)
		m.Originals = append(m.Originals, fmt.Sprintf("Sharin.Resources/Default/blob/%02x/%016x.aladin", i%256, i+0x10000))
		write(filepath.Join(s.buildDir(id), "files", filepath.FromSlash(f)), "modified")
	}
	m.Files = append(m.Files, indexPath("Default", m.Index.Asset))
	write(filepath.Join(s.buildDir(id), "files", filepath.FromSlash(indexPath("Default", m.Index.Asset))), "modified index")
	if err := writeJSON(filepath.Join(s.buildDir(id), "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	for _, f := range append(m.Originals, indexPath("Default", m.Base.Asset), indexPath("aladin", m.Base.Master)) {
		write(filepath.Join(dir, "originals", filepath.FromSlash(f)), "original")
	}

	if err := s.install(context.Background(), device, source, id, m, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(device.files[path.Join(root, indexPath("Default", m.Base.Asset))]); got != "modified index" {
		t.Fatalf("release index holds %q", got)
	}
	// LDPlayer's su rejects a command over 4096 bytes, once quoted for it.
	if su := len("su -c ") + len(android.ShellQuote(device.longestCommand)); su > 4096 {
		t.Fatalf("a %d-byte command was sent through su", su)
	}
	if device.commands > 40 {
		t.Fatalf("%d shell commands for one install", device.commands)
	}

	// The game removed some originals meanwhile; the restoration puts them
	// back, restores the indexes and removes the modified files.
	if err := s.restore(context.Background(), device, cfg, source, nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range m.Originals {
		if _, ok := device.files[path.Join(root, f)]; !ok {
			t.Fatalf("original %s not restored", f)
		}
	}
	for _, f := range m.Files[:800] {
		if _, ok := device.files[path.Join(root, f)]; ok {
			t.Fatalf("modified %s left on the device", f)
		}
	}
	if got := string(device.files[path.Join(root, indexPath("Default", m.Base.Asset))]); got != "original" {
		t.Fatalf("release index holds %q after the restoration", got)
	}
}
