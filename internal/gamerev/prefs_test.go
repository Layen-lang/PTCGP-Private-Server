package gamerev

import (
	"encoding/hex"
	"testing"
)

// A real AssetDownloadUserPrefs written by the game (1.8.1).
const assetPrefs = "4550464c00aed78cf14a2c864aebb95f974824cefc7f3d037db92d21c30b69391da01af96837a1f5d1d29b0cf58570fad4df1a67a03f79693d7ad996f09fda37a81dee7c85ea1116b086b07e371fb65c8c1c227d23ffc5ab483627f88453d365405c8a285559a36c58"

func TestDecodeUserPrefs(t *testing.T) {
	data, _ := hex.DecodeString(assetPrefs)
	values, err := DecodeUserPrefs(data)
	if err != nil {
		t.Fatal(err)
	}
	if values["DownloadedAssetRevision"] != "a3f18ae638944c4a" || values["DownloadedBuiltinIndex"] != "31a4d4abd7b25b45" {
		t.Fatalf("%v", values)
	}
	if _, err := DecodeUserPrefs([]byte("nope")); err == nil {
		t.Fatal("accepted a foreign file")
	}
}
