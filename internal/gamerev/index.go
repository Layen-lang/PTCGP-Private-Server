package gamerev

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Asset is one row of an Aladin asset index: the bundle address, its content
// hash (also the decryption nonce), the blob file name, its size and whether
// it is encrypted.
type Asset struct {
	Address string `json:"address"`
	Content string `json:"content"`
	Blob    string `json:"blob"`
	Bytes   int64  `json:"bytes"`
	Key     uint64 `json:"key"`
}

// ParseIndex reads an ALI2 index (a FlatBuffers table of records and names).
// Addresses are keyed in lower case, as the game looks them up.
func ParseIndex(data []byte) (map[string]Asset, error) {
	if len(data) < 8 || !bytes.Equal(data[4:8], []byte("ALI2")) {
		return nil, fmt.Errorf("not an ALI2 asset index")
	}
	bad := fmt.Errorf("damaged asset index")
	u32 := func(at int) (int, bool) {
		if at < 0 || at+4 > len(data) {
			return 0, false
		}
		return int(binary.LittleEndian.Uint32(data[at:])), true
	}
	root, ok := u32(0)
	if !ok {
		return nil, bad
	}
	if root+4 > len(data) {
		return nil, bad
	}
	table := root - int(int32(binary.LittleEndian.Uint32(data[root:])))
	vector := func(field int) (int, bool) {
		at := table + 4 + field*2
		if at < 0 || at+2 > len(data) {
			return 0, false
		}
		pointer := root + int(binary.LittleEndian.Uint16(data[at:]))
		relative, ok := u32(pointer)
		return pointer + relative, ok
	}
	rows, ok1 := vector(0)
	names, ok2 := vector(2)
	count, ok3 := u32(rows)
	nameCount, ok4 := u32(names)
	if !ok1 || !ok2 || !ok3 || !ok4 || count != nameCount || rows+4+count*48 > len(data) {
		return nil, bad
	}
	records := make(map[string]Asset, count)
	for i := 0; i < count; i++ {
		pointer := names + 4 + i*4
		relative, ok := u32(pointer)
		if !ok {
			return nil, bad
		}
		pointer += relative
		length, ok := u32(pointer)
		if !ok || pointer+4+length > len(data) {
			return nil, bad
		}
		address := data[pointer+4 : pointer+4+length]
		if !utf8.Valid(address) {
			return nil, bad
		}
		row := data[rows+4+i*48:]
		content := binary.LittleEndian.Uint64(row[0:])
		blob := binary.LittleEndian.Uint64(row[16:])
		size := int64(binary.LittleEndian.Uint64(row[24:]))
		key := binary.LittleEndian.Uint64(row[32:])
		lower := strings.ToLower(string(address))
		if size <= 0 {
			return nil, bad
		}
		if _, dup := records[lower]; dup {
			return nil, fmt.Errorf("duplicate asset index address %s", address)
		}
		records[lower] = Asset{Address: string(address), Content: fmt.Sprintf("%016x", content), Blob: fmt.Sprintf("%016x", blob), Bytes: size, Key: key}
	}
	return records, nil
}
