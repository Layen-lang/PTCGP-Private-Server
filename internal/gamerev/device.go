package gamerev

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Device is the part of an inspected device these readers need.
type Device struct {
	Root        string // the game's files folder (holds Sharin.Resources)
	Version     string // versionName
	VersionCode int64
	APKs        []string // installed APK paths
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// Revision identifies what a device runs: the installed APK and the content
// revisions it downloaded. Two equal revisions need the same server data.
type Revision struct {
	AppVersion  string `json:"appVersion"`
	VersionCode int64  `json:"versionCode"`
	Asset       string `json:"asset"`
	Master      string `json:"master"`
}

// SameAPK reports whether two revisions run the same game build.
func (r Revision) SameAPK(o Revision) bool {
	return r.AppVersion == o.AppVersion && r.VersionCode == o.VersionCode
}

// Shell runs commands on the device (android.Shell outside tests).
type Shell interface {
	Run(ctx context.Context, command string) (string, error)
	Read(ctx context.Context, command string, w io.Writer) error
}

// ModIndexes maps the indexes of game modification builds to the release
// indexes they were built from: a device running a build still runs that
// release.
type ModIndexes struct {
	Assets  map[string]string
	Masters map[string]string
}

func (m ModIndexes) asset(hash string) string {
	if base, ok := m.Assets[hash]; ok {
		return base
	}
	return hash
}
func (m ModIndexes) master(hash string) string {
	if base, ok := m.Masters[hash]; ok {
		return base
	}
	return hash
}

var revisionHash = regexp.MustCompile(`^[0-9a-f]{16}$`)

func indexFile(root, namespace, hash string) string {
	return path.Join(root, "Sharin.Resources", namespace, "index", hash[:2], hash+".aladin")
}

func read(ctx context.Context, sh Shell, file string) ([]byte, error) {
	var out bytes.Buffer
	if err := sh.Read(ctx, "cat "+quote(file)+" 2>/dev/null", &out); err != nil {
		return nil, err
	}
	size, err := sh.Run(ctx, "stat -c %s "+quote(file)+" 2>/dev/null")
	if err != nil {
		return nil, err
	}
	return out.Bytes(), intact(file, out.Len(), strings.TrimSpace(size))
}

// intact checks that a binary read kept the size the device reports: some
// emulators pass command output through a terminal that alters bytes.
func intact(name string, got int, want string) error {
	if want == "" {
		return nil // nothing to read: the caller reports the missing file
	}
	if size, err := strconv.Atoi(want); err != nil || size != got {
		return fmt.Errorf("reading %s through ADB altered it (%d bytes received, %s on the device); this emulator's root shell is not supported", path.Base(name), got, want)
	}
	return nil
}

// exists does not rely on exit codes, which adb exec-out does not return.
func exists(ctx context.Context, sh Shell, file string) bool {
	out, err := sh.Run(ctx, "test -r "+quote(file)+" && echo ok")
	return err == nil && strings.TrimSpace(out) == "ok"
}

// ReadRevision reads the content revision the game uses, the way the game
// keeps it. The asset revision is the one the game recorded after its last
// download (AssetDownloadUserPrefs). The game does not record its master
// revision: it uses the one the server announces and downloads its index.
// The master revision is therefore the newest complete master index on the
// device; the current one is kept while the assets have not changed.
func ReadRevision(ctx context.Context, sh Shell, source Device, pkg string, current Revision, mods ModIndexes) (Revision, error) {
	rev := Revision{AppVersion: source.Version, VersionCode: source.VersionCode}
	prefs, err := read(ctx, sh, path.Join("/data/data", pkg, "files/UserPreferences/v1", AssetDownloadPrefs))
	if err != nil || len(prefs) == 0 {
		return rev, fmt.Errorf("the game has not downloaded its data yet; open it in official mode and finish the download")
	}
	values, err := DecodeUserPrefs(prefs)
	if err != nil {
		return rev, err
	}
	downloaded := values["DownloadedAssetRevision"]
	rev.Asset = mods.asset(downloaded)
	if !revisionHash.MatchString(rev.Asset) {
		return rev, fmt.Errorf("the game has not downloaded its data yet; open it in official mode and finish the download")
	}
	// The game removes the release index while it runs a modification build;
	// the application keeps a copy of it.
	if rev.Asset == downloaded && !exists(ctx, sh, indexFile(source.Root, "Default", rev.Asset)) {
		return rev, fmt.Errorf("the game data download is incomplete; finish it in official mode")
	}
	listing, err := sh.Run(ctx, "stat -c '%Y %n' "+quote(path.Join(source.Root, "Sharin.Resources/aladin/index"))+"/*/*.aladin 2>/dev/null")
	if err != nil {
		return rev, err
	}
	type candidate struct {
		hash     string
		modified int64
	}
	var masters []candidate
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(listing), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		modified, _ := strconv.ParseInt(fields[0], 10, 64)
		name := strings.TrimSuffix(path.Base(fields[1]), ".aladin")
		hash := mods.master(name)
		if !revisionHash.MatchString(hash) || seen[hash] {
			continue
		}
		// Complete: the index and the blob it lists are both present.
		data, err := read(ctx, sh, fields[1])
		if err != nil {
			continue
		}
		assets, err := ParseIndex(data)
		if err != nil || len(assets) == 0 {
			continue
		}
		complete := true
		for _, a := range assets {
			blob := path.Join(source.Root, "Sharin.Resources/aladin/blob", a.Blob[:2], a.Blob+".aladin")
			if !exists(ctx, sh, blob) {
				complete = false
			}
		}
		if hash != name {
			// A modification build replaces the master blob; the release
			// one is restored when the build is removed.
			complete = true
		}
		if complete {
			seen[hash] = true
			masters = append(masters, candidate{hash, modified})
		}
	}
	if current.Asset == rev.Asset && seen[current.Master] {
		rev.Master = current.Master
		return rev, nil
	}
	if len(masters) == 0 {
		return rev, fmt.Errorf("the game master data is missing; finish the download in official mode")
	}
	sort.Slice(masters, func(i, j int) bool { return masters[i].modified > masters[j].modified })
	rev.Master = masters[0].hash
	return rev, nil
}

// ReadAssetIndex reads the asset index of a revision.
func ReadAssetIndex(ctx context.Context, sh Shell, source Device, rev Revision) (map[string]Asset, error) {
	data, err := read(ctx, sh, indexFile(source.Root, "Default", rev.Asset))
	if err != nil {
		return nil, err
	}
	return ParseIndex(data)
}

// readEntry streams one file out of the installed APKs.
func readEntry(ctx context.Context, sh Shell, apks []string, entry string) ([]byte, error) {
	for _, apk := range apks {
		var out bytes.Buffer
		if err := sh.Read(ctx, "unzip -p "+quote(apk)+" "+quote(entry)+" 2>/dev/null", &out); err == nil && out.Len() > 0 {
			listing, err := sh.Run(ctx, "unzip -l "+quote(apk)+" "+quote(entry)+" 2>/dev/null")
			if err != nil {
				return nil, err
			}
			size := ""
			for _, line := range strings.Split(listing, "\n") {
				if fields := strings.Fields(line); len(fields) >= 2 && fields[len(fields)-1] == entry {
					size = fields[0]
				}
			}
			if size == "" {
				return nil, fmt.Errorf("the size of %s is not listed in %s", entry, path.Base(apk))
			}
			return out.Bytes(), intact(entry, out.Len(), size)
		}
	}
	return nil, fmt.Errorf("%s is not in the installed game", entry)
}

// APK is what the installed game build tells about the client.
type APK struct {
	ProtocolVersion string
	BuildVersion    string
	ClientSDK       string
	BaaSSDK         string
	BaaSHost        string
	PlayerAPIHost   string
	AssetBaseURL    string
	Library         []byte // the original TLS library
}

var (
	baasHost = regexp.MustCompile(`[a-f0-9]{32}\.baas\.nintendo\.com`)
	baasSDK  = regexp.MustCompile(`^Unity-\d+\.\d+\.\d+-[a-z0-9]+$`)
)

// ReadAPK reads the client identity from the installed game: the code's
// metadata (decrypted with the key in libil2cpp.so), the Nintendo account
// configuration and the original TLS library.
func ReadAPK(ctx context.Context, sh Shell, apks []string) (APK, error) {
	var apk APK
	library, err := readEntry(ctx, sh, apks, "lib/arm64-v8a/libil2cpp.so")
	if err != nil {
		return apk, err
	}
	encrypted, err := readEntry(ctx, sh, apks, "assets/bin/Data/Managed/Metadata/global-metadata.dat")
	if err != nil {
		return apk, err
	}
	plain, err := DecryptMetadata(library, encrypted)
	library, encrypted = nil, nil
	if err != nil {
		return apk, err
	}
	id, err := ReadMetadataIdentity(plain)
	if err != nil {
		return apk, err
	}
	apk.ProtocolVersion, apk.BuildVersion, apk.ClientSDK, apk.AssetBaseURL = id.ProtocolVersion, id.BuildVersion, id.TakashoSDK, id.AssetBaseURL
	apk.PlayerAPIHost = id.APIHost[:strings.LastIndexByte(id.APIHost, ':')]
	npf, err := readEntry(ctx, sh, apks, "assets/npf.json")
	if err != nil {
		return apk, err
	}
	hosts := map[string]bool{}
	for _, h := range baasHost.FindAll(npf, -1) {
		hosts[string(h)] = true
	}
	if len(hosts) != 1 {
		return apk, fmt.Errorf("expected one Nintendo account host in the game, found %d", len(hosts))
	}
	for h := range hosts {
		apk.BaaSHost = h
	}
	// The SDK version string is compiled into the Java code.
	for _, a := range apks {
		out, _ := sh.Run(ctx, "unzip -p "+quote(a)+" 'classes*.dex' 2>/dev/null | grep -ao 'Unity-[0-9]*\\.[0-9]*\\.[0-9]*-[a-z0-9]*' | sort -u")
		for _, line := range strings.Fields(out) {
			if baasSDK.MatchString(line) {
				if apk.BaaSSDK != "" && apk.BaaSSDK != line {
					return apk, fmt.Errorf("several Nintendo account SDK versions in the game")
				}
				apk.BaaSSDK = line
			}
		}
	}
	if apk.BaaSSDK == "" {
		return apk, fmt.Errorf("the Nintendo account SDK version was not found in the game")
	}
	if apk.Library, err = readEntry(ctx, sh, apks, "lib/arm64-v8a/"+PatchLibrary); err != nil {
		return apk, err
	}
	return apk, nil
}
