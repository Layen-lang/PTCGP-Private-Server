package gamerev

import (
	"context"
	"fmt"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/binarypatch"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/protocol"
)

// ProfileFile is the name of a generation's game profile.
const ProfileFile = "game.json"

// Profile is everything the server derives from one revision: the client
// identity it expects in requests and announces in responses, the TLS patch
// of this build and the hosts the game reaches. A data generation carries
// the profile of the revision it was imported from.
type Profile struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Revision      Revision             `json:"revision"`
	Client        protocol.Profile     `json:"client"`
	Patch         binarypatch.Manifest `json:"patch"`
	RedirectHosts []string             `json:"redirectHosts"`
}

// Validate rejects an incomplete profile.
func (p Profile) Validate() error {
	if p.SchemaVersion != 1 {
		return fmt.Errorf("unsupported game profile")
	}
	r := p.Revision
	if r.AppVersion == "" || r.VersionCode <= 0 || !revisionHash.MatchString(r.Asset) || !revisionHash.MatchString(r.Master) {
		return fmt.Errorf("incomplete game revision")
	}
	if p.Client.AppVersion != r.AppVersion || p.Client.AndroidAssetAladdinHash != r.Asset || p.Client.MasterMemoryAladdinHash != r.Master {
		return fmt.Errorf("game profile and revision differ")
	}
	if p.Patch.Version != r.AppVersion {
		return fmt.Errorf("patch and game version differ")
	}
	if len(p.RedirectHosts) == 0 {
		return fmt.Errorf("game hosts are missing")
	}
	return p.Patch.Validate()
}

// Derive builds the profile of a revision. The APK part is reused from the
// previous profile when the build did not change; otherwise it is read from
// the installed game, which takes a few seconds.
func Derive(ctx context.Context, sh Shell, device Device, rev Revision, previous *Profile) (Profile, error) {
	p := Profile{SchemaVersion: 1, Revision: rev}
	if previous != nil && previous.Revision.SameAPK(rev) {
		p.Client, p.Patch, p.RedirectHosts = previous.Client, previous.Patch, previous.RedirectHosts
	} else {
		apk, err := ReadAPK(ctx, sh, device.APKs)
		if err != nil {
			return p, fmt.Errorf("read the installed game: %w", err)
		}
		if p.Patch, err = DerivePatch(apk.Library, rev.AppVersion); err != nil {
			return p, fmt.Errorf("this game build cannot be patched for local mode: %w", err)
		}
		p.Client = protocol.Profile{
			SDKVersion: apk.ProtocolVersion, ClientSDKVersion: apk.ClientSDK, BaaSSDKVersion: apk.BaaSSDK,
			BuildHash: apk.BuildVersion, AssetBaseURL: apk.AssetBaseURL, PlayerAPIHost: apk.PlayerAPIHost, BaaSHost: apk.BaaSHost,
		}
		p.RedirectHosts = []string{apk.PlayerAPIHost, apk.BaaSHost}
	}
	p.Client.AppVersion = rev.AppVersion
	p.Client.AndroidAssetAladdinHash = rev.Asset
	p.Client.MasterMemoryAladdinHash = rev.Master
	p.Client.ResponseProtocolVersion = ""
	return p, p.Validate()
}
