package packlab

import (
	mathrand "math/rand"
	"slices"
	"sort"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/catalog"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/store"
)

func wonderPickPackIDs(master *catalog.Catalog) []string {
	var ids []string
	for _, pack := range master.Packs() {
		if len(pack.Products) > 0 && slices.ContainsFunc(pack.Tables, wonderPickTable) {
			ids = append(ids, pack.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func wonderPickTable(table catalog.PackTable) bool {
	return table.Weight > 0 && len(table.Slots) == 5
}

func (e *Engine) DrawWonderPick(ordinal int64) (string, []string, error) {
	if len(e.wonderPickPackIDs) == 0 {
		return "", nil, invalid("no regular packs support Wonder Pick")
	}
	packID := e.wonderPickPackIDs[ordinal%int64(len(e.wonderPickPackIDs))]
	pack, err := e.catalog.Pack(packID)
	if err != nil {
		return "", nil, err
	}
	pack.Tables = slices.DeleteFunc(pack.Tables, func(table catalog.PackTable) bool { return !wonderPickTable(table) })
	seed, err := seedFor(store.PackRule{})
	if err != nil {
		return "", nil, err
	}
	opened, err := drawOfficial(pack, mathrand.New(mathrand.NewSource(seed)))
	return packID, opened.Cards, err
}
