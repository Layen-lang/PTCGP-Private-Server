package gamerev

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestImagesMatchReference compares the rules with a reviewed plan:
// PTCGP_IMAGE_REFERENCE names a folder holding index.aladin (an ALI2 asset
// index), images.json and image-index.json made for that index.
func TestImagesMatchReference(t *testing.T) {
	dir := os.Getenv("PTCGP_IMAGE_REFERENCE")
	if dir == "" {
		t.Skip("PTCGP_IMAGE_REFERENCE is not set")
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.aladin"))
	if err != nil {
		t.Fatal(err)
	}
	index, err := ParseIndex(data)
	if err != nil {
		t.Fatal(err)
	}
	plan, ids, err := BuildImages(index)
	if err != nil {
		t.Fatal(err)
	}
	var want ImagePlan
	var wantIDs map[string]string
	for name, target := range map[string]any{"images.json": &want, "image-index.json": &wantIDs} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, target); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]ImageItem{}
	for _, item := range plan.Outputs {
		got[item.Output] = item
	}
	encode := func(item ImageItem, blobs map[string]Asset) string {
		var rows []Asset
		for _, b := range item.Blobs {
			rows = append(rows, blobs[b])
		}
		value, _ := json.Marshal([]any{item, rows})
		return string(value)
	}
	missing, different := 0, 0
	for _, item := range want.Outputs {
		mine, ok := got[item.Output]
		if !ok {
			missing++
			t.Logf("missing %s", item.Output)
			continue
		}
		if encode(mine, plan.Blobs) != encode(item, want.Blobs) {
			different++
			t.Logf("different %s:\n got %s\nwant %s", item.Output, encode(mine, plan.Blobs), encode(item, want.Blobs))
		}
		delete(got, item.Output)
	}
	for output := range got {
		t.Logf("extra %s", output)
	}
	keyDiff := 0
	for id, output := range wantIDs {
		if ids[id] != output {
			keyDiff++
			if keyDiff < 10 {
				t.Logf("identifier %s: got %q want %q", id, ids[id], output)
			}
		}
	}
	t.Logf("reference %d images, %d missing, %d different, %d extra, %d identifiers differ", len(want.Outputs), missing, different, len(got), keyDiff)
	if missing > 1 || different > 0 || keyDiff > 1 {
		t.Fail()
	}
}
