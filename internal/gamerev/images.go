package gamerev

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ImageRules versions the rules below: a change re-plans every generation.
const ImageRules = "image-rules-v4"

// ImageCrop cuts one sprite out of an atlas texture.
type ImageCrop struct {
	X            int `json:"x"`
	Y            int `json:"y"`
	Width        int `json:"width"`
	Height       int `json:"height"`
	CanvasWidth  int `json:"canvasWidth"`
	CanvasHeight int `json:"canvasHeight"`
	Left         int `json:"left"`
	Top          int `json:"top"`
}

// ImageItem is one image the importer produces. Source names the texture in
// each bundle (several joined by " + " for a composed card).
type ImageItem struct {
	Output   string     `json:"output"`
	Category string     `json:"category"`
	Source   string     `json:"source"`
	Blobs    []string   `json:"blobs"`
	Crop     *ImageCrop `json:"crop,omitempty"`
}

// ImagePlan lists the images of a revision and the bundles they need.
type ImagePlan struct {
	Outputs []ImageItem      `json:"outputs"`
	Blobs   map[string]Asset `json:"blobs"`
}

// The application's pictograms are sprites of the game's UI atlases. Their
// rectangles change whenever the game repacks them, so they are kept only while
// the atlas bundle is the one they were measured on. The interface fonts are
// listed with them, for the same reason: their names are read in the bundle.
//
//go:embed ui_icons.json
var uiIconsJSON []byte

type uiIcon struct {
	Output   string     `json:"output"`
	Category string     `json:"category"`
	Source   string     `json:"source"`
	Crop     *ImageCrop `json:"crop"`
	Address  string     `json:"address"`
	Content  string     `json:"content"`
}

var cardRarities = map[string]bool{"C": true, "U": true, "R": true, "RR": true, "AR": true, "SR": true, "SAR": true, "IM": true, "UR": true, "S": true, "SSR": true}

var (
	itemIcon = regexp.MustCompile(`^Common/UI/Textures/System/(ItemIcons/.+)\.png$`)
	// Expansion logos, in the languages of the application.
	logo       = regexp.MustCompile(`^Common/UI/Textures/System/(Exp/LOGO_expansion_[^/]+_(?:en_US|fr_FR))\.png$`)
	packIcon   = regexp.MustCompile(`^Common/UI/Textures/System/Pack/(PACK_ICON_(.+))\.png$`)
	cardFace   = regexp.MustCompile(`^Common/CardNew/Face/[^/]+/[^/]+/[^/]+/(c((?:PK|TR)_\d+_\d+_\d+)_.*_([A-Za-z]+))/M/Textures/(c[^/]+)_M_BT\.png$`)
	coin       = regexp.MustCompile(`^Common/Asset3d/Supply/BattleCoin/Item/([^/]+)/Thumbnails/([^/]+)_BattleCoin\.png$`)
	deckShield = regexp.MustCompile(`^Common/Asset3d/Supply/DeckShield/Item/([^/]+)/Thumbnails/([^/]+)_DeckShield\.png$`)
	playMat    = regexp.MustCompile(`^Common/Asset3d/Supply/PlayMat/Item/([^/]+)/Textures/([^/]+)_PlayMat_T\.png$`)
	packHeader = regexp.MustCompile(`^Common/Asset3d/Supply/Pack/Common/Model/Textures/PACKheader/PackHeader_(.+)_ILL\.png$`)
	packPrefab = regexp.MustCompile(`^Common/Asset3d/Supply/Pack/Item/(([^/_]+_[^/_]+)_00_000)/Prefabs/([^/]+)\.prefab$`)
)

// BuildImages derives the image plan and the identifier index (master-data
// identifier to image file) from a revision's asset index. Identifiers are
// those the server looks images up by: card, item and pack asset IDs.
func BuildImages(index map[string]Asset) (ImagePlan, map[string]string, error) {
	plan := ImagePlan{Outputs: []ImageItem{}, Blobs: map[string]Asset{}}
	ids := map[string]string{}
	addresses := make([]string, 0, len(index))
	byAddress := make(map[string]Asset, len(index))
	for _, asset := range index {
		addresses = append(addresses, asset.Address)
		byAddress[asset.Address] = asset
	}
	sort.Strings(addresses)
	add := func(id, output, category, source string, crop *ImageCrop, assets ...Asset) bool {
		if _, taken := ids[id]; taken && id != "" {
			return false
		}
		item := ImageItem{Output: output, Category: category, Source: source, Crop: crop}
		for _, asset := range assets {
			if known, ok := plan.Blobs[asset.Blob]; ok && known != asset {
				return false
			}
			plan.Blobs[asset.Blob] = asset
			item.Blobs = append(item.Blobs, asset.Blob)
		}
		plan.Outputs = append(plan.Outputs, item)
		if id != "" {
			ids[id] = output
		}
		return true
	}
	texture := func(address string) (string, bool) {
		path, ok := strings.CutSuffix(address, "_bundles")
		return path, ok && strings.HasSuffix(path, ".png")
	}
	stem := func(path string) string {
		name := path[strings.LastIndexByte(path, '/')+1:]
		return strings.TrimSuffix(name, ".png")
	}
	// Pack art: the icon first, then the header, then the pack's own logo.
	for _, address := range addresses {
		path, ok := texture(address)
		if !ok {
			continue
		}
		asset := byAddress[address]
		lower := strings.ToLower(stem(path))
		switch {
		case itemIcon.MatchString(path):
			add(lower, itemIcon.FindStringSubmatch(path)[1]+".png", "system", path, nil, asset)
		case logo.MatchString(path):
			add(lower, logo.FindStringSubmatch(path)[1]+".png", "system", path, nil, asset)
		case packIcon.MatchString(path):
			m := packIcon.FindStringSubmatch(path)
			add(strings.ToLower(m[2]), "Pack/icons/"+m[1]+".png", "pack", path, nil, asset)
		case cardFace.MatchString(path):
			m := cardFace.FindStringSubmatch(path)
			if m[4] != m[1] {
				continue
			}
			ut, ok := byAddress[strings.TrimSuffix(path, "_M_BT.png")+"_M_US_UT.png_bundles"]
			if !ok {
				continue
			}
			rarity := m[3]
			if !cardRarities[rarity] {
				rarity = "UNKNOWN"
			}
			source := path + " + " + strings.TrimSuffix(path, "_M_BT.png") + "_M_en_US_UT.png"
			add(strings.ToLower(m[2]), "cards/"+rarity+"/"+m[1]+".png", "cards", source, nil, asset, ut)
		case coin.MatchString(path):
			if m := coin.FindStringSubmatch(path); m[1] == m[2] {
				add(strings.ToLower(m[1]), "coins/"+m[1]+".png", "coins", path, nil, asset)
			}
		case deckShield.MatchString(path):
			if m := deckShield.FindStringSubmatch(path); m[1] == m[2] {
				add(strings.ToLower(m[1]), "deckshields/"+m[1]+".png", "deckshields", path, nil, asset)
			}
		case playMat.MatchString(path):
			if m := playMat.FindStringSubmatch(path); m[1] == m[2] {
				add(strings.ToLower(m[1]), "playmats/textures/"+m[1]+".png", "playmats", path, nil, asset)
			}
		}
	}
	for _, address := range addresses {
		path, ok := texture(address)
		if !ok {
			continue
		}
		if m := packHeader.FindStringSubmatch(path); m != nil {
			add(strings.ToLower(m[1]), "unclassified/Assets/Lettuce/_Data/"+path, "unclassified", "Assets/Lettuce/_Data/"+path, nil, byAddress[address])
		}
	}
	for _, address := range addresses {
		path, _ := strings.CutSuffix(address, "_bundles")
		m := packPrefab.FindStringSubmatch(path)
		if m == nil || m[1] != m[3] {
			continue
		}
		// The logo texture is named after the pack inside its prefab bundle;
		// the importer tolerates the stray spaces some names carry.
		name := m[1] + "_PackLogo_ILL.png"
		add(strings.ToLower(m[1]), "unclassified/Assets/Texture2D/"+name, "unclassified", "Assets/Texture2D/"+name, nil, byAddress[address])
	}
	var icons []uiIcon
	if err := json.Unmarshal(uiIconsJSON, &icons); err != nil {
		return plan, nil, fmt.Errorf("pictogram table: %w", err)
	}
	for _, icon := range icons {
		atlas, ok := index[strings.ToLower(icon.Address)]
		if !ok || atlas.Content != icon.Content {
			continue
		}
		category := icon.Category
		if category == "" {
			category = "ui-icons"
		}
		add("", icon.Output, category, icon.Source, icon.Crop, atlas)
	}
	if len(plan.Outputs) == 0 {
		return plan, nil, fmt.Errorf("the asset index lists no known image")
	}
	sort.Slice(plan.Outputs, func(i, j int) bool { return plan.Outputs[i].Output < plan.Outputs[j].Output })
	return plan, ids, nil
}
