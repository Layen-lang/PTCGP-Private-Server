package gamerev

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/binarypatch"
)

// PatchLibrary is the game's TLS library (Cysharp YetAnotherHttpHandler).
const PatchLibrary = "libCysharp.Net.Http.YetAnotherHttpHandler.Native.so"

const (
	rootFunction   = "yaha_client_config_add_root_certificates"
	setterFunction = "yaha_client_config_skip_certificate_verification"
	ret            = 0xd65f03c0
	nop            = 0xd503201f
)

var landingPads = map[uint32]bool{0xd503245f: true, 0xd503249f: true, 0xd50324df: true}

// DerivePatch builds the reversible local-TLS patch for one TLS library:
// the root-certificate entry point stores "skip verification" through the
// field the exported boolean setter writes, then returns success. Neither the
// function address nor the field offset is fixed; an unrecognized
// implementation is refused rather than guessed.
func DerivePatch(library []byte, version string) (binarypatch.Manifest, error) {
	var m binarypatch.Manifest
	file, err := elf.NewFile(bytes.NewReader(library))
	if err != nil {
		return m, fmt.Errorf("read %s: %w", PatchLibrary, err)
	}
	if file.Class != elf.ELFCLASS64 || file.Data != elf.ELFDATA2LSB || file.Machine != elf.EM_AARCH64 {
		return m, fmt.Errorf("%s is not a little-endian AArch64 ELF64 library", PatchLibrary)
	}
	symbols, err := file.DynamicSymbols()
	if err != nil {
		return m, fmt.Errorf("read %s exports: %w", PatchLibrary, err)
	}
	function := func(name string) (int, int, error) {
		found := 0
		var offset, size int
		for _, s := range symbols {
			if s.Name != name {
				continue
			}
			if elf.ST_TYPE(s.Info) != elf.STT_FUNC || int(s.Section) <= 0 || int(s.Section) >= len(file.Sections) || s.Size == 0 {
				return 0, 0, fmt.Errorf("%s is not an exported function", name)
			}
			section := file.Sections[s.Section]
			if section.Type != elf.SHT_PROGBITS || section.Flags&elf.SHF_EXECINSTR == 0 || s.Value < section.Addr || s.Value+s.Size > section.Addr+section.Size {
				return 0, 0, fmt.Errorf("%s does not fit an executable section", name)
			}
			offset = int(section.Offset + s.Value - section.Addr)
			size = int(s.Size)
			if offset%4 != 0 || size%4 != 0 || offset+size > len(library) {
				return 0, 0, fmt.Errorf("%s is not an aligned AArch64 function", name)
			}
			found++
		}
		if found != 1 {
			return 0, 0, fmt.Errorf("%s: expected exactly one exported definition", name)
		}
		return offset, size, nil
	}
	target, targetSize, err := function(rootFunction)
	if err != nil {
		return m, err
	}
	setter, setterSize, err := function(setterFunction)
	if err != nil {
		return m, err
	}
	if !(target+targetSize <= setter || setter+setterSize <= target) {
		return m, fmt.Errorf("native function definitions overlap")
	}
	var words []uint32
	for i := setter; i < setter+setterSize; i += 4 {
		w := binary.LittleEndian.Uint32(library[i:])
		if (i == setter && landingPads[w]) || w == nop {
			continue
		}
		words = append(words, w)
	}
	// Release builds store the supplied boolean and return: STRB W1, [X0, #imm].
	if len(words) != 2 || words[1] != ret || words[0]&0xffc003ff != 0x39000001 {
		return m, fmt.Errorf("the TLS setter has an unrecognized instruction sequence")
	}
	store := words[0]
	offset := target
	if landingPads[binary.LittleEndian.Uint32(library[target:])] {
		offset += 4 // keep the indirect-call landing pad
	}
	replacement := make([]byte, 16)
	for i, w := range []uint32{0x52800021, store, 0xd2800000, ret} { // mov w1,#1; strb; mov x0,#0; ret
		binary.LittleEndian.PutUint32(replacement[i*4:], w)
	}
	if offset+len(replacement) > target+targetSize {
		return m, fmt.Errorf("the certificate entry point is too small for the patch")
	}
	expected := library[offset : offset+len(replacement)]
	if bytes.Equal(expected, replacement) {
		return m, fmt.Errorf("the TLS library is already patched")
	}
	patched := append([]byte(nil), library...)
	copy(patched[offset:], replacement)
	source := sha256.Sum256(library)
	result := sha256.Sum256(patched)
	m = binarypatch.Manifest{
		Name: "PTCGP " + version + " Yaha local TLS", Version: version, Library: PatchLibrary,
		SourceSHA256: hex.EncodeToString(source[:]), TargetSHA256: hex.EncodeToString(result[:]),
		Offset: int64(offset), ExpectedHex: hex.EncodeToString(expected), ReplacementHex: hex.EncodeToString(replacement),
		Rationale: "derive the TLS flag store from the current exported setter and return success from the root-certificate entrypoint",
	}
	return m, m.Validate()
}
