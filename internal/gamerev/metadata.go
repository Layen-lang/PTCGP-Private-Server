package gamerev

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"regexp"
	"sort"
)

// The game ships global-metadata.dat encrypted with AES-128-CTR. libil2cpp.so
// holds the key, an XOR mask loaded by MOVZ/MOVK into X1 just before the call
// to the decryptor, and (since 1.7.0) an encrypted prefix of the plain file.
// This follows the datamine's il2cpp_core decryptor.

// DecryptMetadata returns the plain global-metadata.dat.
func DecryptMetadata(library []byte, encrypted []byte) ([]byte, error) {
	file, err := elf.NewFile(bytes.NewReader(library))
	if err != nil {
		return nil, fmt.Errorf("read libil2cpp.so: %w", err)
	}
	text := file.Section(".text")
	if text == nil || text.Offset+text.Size > uint64(len(library)) {
		return nil, fmt.Errorf("libil2cpp.so has no .text section")
	}
	code := library[text.Offset : text.Offset+text.Size]
	words := make([]uint32, len(code)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(code[i*4:])
	}
	xorAt, mask := -1, uint64(0)
	for i := 0; i+5 <= len(words); i++ {
		w := words[i : i+5]
		imm1, ok1 := movz(w[0])
		imm3, ok3 := movk(w[2], 1)
		imm4, ok4 := movk(w[3], 2)
		imm5, ok5 := movk(w[4], 3)
		if ok1 && ok3 && ok4 && ok5 {
			xorAt, mask = i, imm5<<48|imm4<<32|imm3<<16|imm1
			break
		}
	}
	if xorAt < 0 {
		return nil, fmt.Errorf("metadata key mask not found in libil2cpp.so")
	}
	decryptor := -1
	for i := xorAt; i < len(words); i++ {
		if offset, ok := bl(words[i]); ok {
			if target := i + int(offset/4); target >= 0 && target < len(words) {
				decryptor = target
			}
			break
		}
	}
	if decryptor < 0 {
		return nil, fmt.Errorf("metadata decryptor not found in libil2cpp.so")
	}
	address := func(index int) (uint64, bool) {
		return fileOffsetToVA(file, text.Offset+uint64(index)*4)
	}
	read := func(va uint64, size int) ([]byte, bool) {
		offset, ok := vaToFileOffset(file, va)
		if !ok || offset+uint64(size) > uint64(len(library)) {
			return nil, false
		}
		return library[offset : offset+uint64(size)], true
	}
	var key []byte
	for i := decryptor; i+4 <= len(words) && key == nil; i++ {
		rd, page, ok1 := adrp(words[i])
		ad, an, imm, ok2 := addImmediate(words[i+1])
		xd, xn, _, ok3 := addRegister(words[i+2])
		_, ln, ok4 := loadByte(words[i+3])
		if !ok1 || !ok2 || !ok3 || !ok4 || ad != rd || an != rd || xn != rd || ln != xd {
			continue
		}
		if pc, ok := address(i); ok {
			key, _ = read(uint64(int64(pc&^0xfff)+page)+imm, 16)
		}
	}
	if key == nil {
		return nil, fmt.Errorf("metadata key not found in libil2cpp.so")
	}
	var prefix []byte
	for i := decryptor; i+3 <= len(words) && i < decryptor+128; i++ {
		rd, page, ok1 := adrp(words[i])
		ad, an, imm, ok2 := addImmediate(words[i+1])
		_, ln, ok3 := loadWord(words[i+2])
		if !ok1 || !ok2 || !ok3 || ad != rd || an != rd || ln != rd {
			continue
		}
		pc, ok := address(i)
		if !ok {
			continue
		}
		at := uint64(int64(pc&^0xfff)+page) + imm
		raw, ok := read(at, 4)
		if !ok {
			continue
		}
		length := int(binary.LittleEndian.Uint32(raw))
		if length == 0 || length > 64<<20 || length%16 != 0 {
			continue
		}
		if data, ok := read(at+4+16, length); ok {
			prefix = data
			break
		}
	}
	if len(encrypted) < 4 || int(binary.LittleEndian.Uint32(encrypted)) != len(encrypted)-4 {
		return nil, fmt.Errorf("unexpected encrypted metadata container")
	}
	var maskBytes [8]byte
	binary.LittleEndian.PutUint64(maskBytes[:], mask)
	aesKey := make([]byte, 16)
	for i := range aesKey {
		aesKey[i] = key[i] ^ maskBytes[i%8]
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	binary.BigEndian.PutUint64(iv[8:], 1)
	plain := append(append(make([]byte, 0, len(prefix)+len(encrypted)-4), prefix...), encrypted[4:]...)
	cipher.NewCTR(block, iv).XORKeyStream(plain, plain)
	if !bytes.Equal(plain[:4], []byte{0xaf, 0x1b, 0xb1, 0xfa}) {
		return nil, fmt.Errorf("metadata decryption produced no IL2CPP header")
	}
	return plain, nil
}

func movz(w uint32) (uint64, bool) {
	return uint64(w>>5) & 0xffff, (w>>23)&0xff == 0xa5 && w&0x1f == 1
}
func movk(w uint32, hw uint32) (uint64, bool) {
	return uint64(w>>5) & 0xffff, (w>>23)&0xff == 0xe5 && w&0x1f == 1 && (w>>21)&3 == hw
}
func bl(w uint32) (int64, bool) {
	if w>>26 != 0b100101 {
		return 0, false
	}
	imm := int64(w & 0x3ffffff)
	if imm&0x2000000 != 0 {
		imm -= 1 << 26
	}
	return imm * 4, true
}
func adrp(w uint32) (uint32, int64, bool) {
	if w>>31 != 1 || (w>>24)&0x1f != 0b10000 {
		return 0, 0, false
	}
	imm := int64((w>>5)&0x7ffff)<<2 | int64((w>>29)&3)
	if imm&0x100000 != 0 {
		imm -= 1 << 21
	}
	return w & 0x1f, imm << 12, true
}
func addImmediate(w uint32) (uint32, uint32, uint64, bool) {
	return w & 0x1f, (w >> 5) & 0x1f, uint64(w>>10) & 0xfff, (w>>23)&0xff == 0x22
}
func addRegister(w uint32) (uint32, uint32, uint32, bool) {
	return w & 0x1f, (w >> 5) & 0x1f, (w >> 16) & 0x1f, w&0xff200000 == 0x8b000000
}
func loadByte(w uint32) (uint32, uint32, bool) {
	return w & 0x1f, (w >> 5) & 0x1f, w&0xffc00000 == 0x39400000
}
func loadWord(w uint32) (uint32, uint32, bool) {
	return w & 0x1f, (w >> 5) & 0x1f, w&0xffc00000 == 0xb9400000
}
func fileOffsetToVA(file *elf.File, offset uint64) (uint64, bool) {
	for _, p := range file.Progs {
		if p.Type == elf.PT_LOAD && offset >= p.Off && offset < p.Off+p.Filesz {
			return p.Vaddr + offset - p.Off, true
		}
	}
	return 0, false
}
func vaToFileOffset(file *elf.File, va uint64) (uint64, bool) {
	for _, p := range file.Progs {
		if p.Type == elf.PT_LOAD && va >= p.Vaddr && va < p.Vaddr+p.Filesz {
			return p.Off + va - p.Vaddr, true
		}
	}
	return 0, false
}

// MetadataIdentity holds what the compiled game code says about the client.
type MetadataIdentity struct {
	ProtocolVersion string // Takasho protocol version (x-takasho-protocol-version)
	BuildVersion    string // x-takasho-build-version
	APIHost         string // player API host:port
	AssetBaseURL    string
	TakashoSDK      string // Takasho assembly version (x-takasho-sdk-version)
}

var (
	protocolLiteral = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	buildLiteral    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	apiHostLiteral  = regexp.MustCompile(`^player-api-prod\.[A-Za-z0-9.-]+:\d+$`)
	assetLiteral    = regexp.MustCompile(`^https://[A-Za-z0-9./_-]+/access-check\.txt$`)
)

// ReadMetadataIdentity finds the client identity in a plain metadata file:
// unique string literals, and the version of the Takasho assembly.
func ReadMetadataIdentity(metadata []byte) (MetadataIdentity, error) {
	var id MetadataIdentity
	if len(metadata) < 0x100 || !bytes.Equal(metadata[:4], []byte{0xaf, 0x1b, 0xb1, 0xfa}) {
		return id, fmt.Errorf("not an IL2CPP metadata file")
	}
	if version := binary.LittleEndian.Uint32(metadata[4:]); version < 29 || version > 31 {
		return id, fmt.Errorf("unsupported IL2CPP metadata version %d", version)
	}
	field := func(i int) int { return int(binary.LittleEndian.Uint32(metadata[8+i*4:])) }
	literals, literalsSize, data, dataSize, stringsAt, stringsSize := field(0), field(1), field(2), field(3), field(4), field(5)
	if literals+literalsSize > len(metadata) || data+dataSize > len(metadata) || stringsAt+stringsSize > len(metadata) {
		return id, fmt.Errorf("damaged IL2CPP metadata")
	}
	found := map[*regexp.Regexp]map[string]bool{protocolLiteral: {}, buildLiteral: {}, apiHostLiteral: {}, assetLiteral: {}}
	for at := literals; at+8 <= literals+literalsSize; at += 8 {
		length := int(binary.LittleEndian.Uint32(metadata[at:]))
		index := int(binary.LittleEndian.Uint32(metadata[at+4:]))
		if length > 256 || index+length > dataSize {
			continue
		}
		value := string(metadata[data+index : data+index+length])
		for pattern, values := range found {
			if pattern.MatchString(value) {
				values[value] = true
			}
		}
	}
	unique := func(pattern *regexp.Regexp, label string) (string, error) {
		values := make([]string, 0, len(found[pattern]))
		for v := range found[pattern] {
			values = append(values, v)
		}
		sort.Strings(values)
		if len(values) != 1 {
			return "", fmt.Errorf("expected one %s in the game code, found %v", label, values)
		}
		return values[0], nil
	}
	var err error
	if id.ProtocolVersion, err = unique(protocolLiteral, "protocol version"); err != nil {
		return id, err
	}
	if id.BuildVersion, err = unique(buildLiteral, "build version"); err != nil {
		return id, err
	}
	if id.APIHost, err = unique(apiHostLiteral, "player API host"); err != nil {
		return id, err
	}
	check, err := unique(assetLiteral, "asset CDN")
	if err != nil {
		return id, err
	}
	id.AssetBaseURL = check[:len(check)-len("access-check.txt")]
	// Il2CppGlobalMetadataHeader pair 21 is the assembly table; each 64-byte
	// definition ends with its name and version (Il2CppAssemblyNameDefinition).
	assemblies, assembliesSize := field(42), field(43)
	if assembliesSize%64 != 0 || assemblies+assembliesSize > len(metadata) {
		return id, fmt.Errorf("unexpected IL2CPP assembly table")
	}
	for at := assemblies; at < assemblies+assembliesSize; at += 64 {
		name := stringsAt + int(binary.LittleEndian.Uint32(metadata[at+16:]))
		end := bytes.IndexByte(metadata[name:stringsAt+stringsSize], 0)
		if end < 0 || string(metadata[name:name+end]) != "Takasho" {
			continue
		}
		v := func(i int) uint32 { return binary.LittleEndian.Uint32(metadata[at+40+i*4:]) }
		id.TakashoSDK = fmt.Sprintf("%d.%d.%d", v(0), v(1), v(2))
	}
	if id.TakashoSDK == "" {
		return id, fmt.Errorf("Takasho assembly not found in the game code")
	}
	return id, nil
}
