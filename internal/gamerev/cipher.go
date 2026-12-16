// Package gamerev derives everything the server needs about one game
// revision (the installed APK and the content it downloaded) from the device
// itself: the game's own records, its asset index and its binaries.
package gamerev

import "encoding/binary"

// aladinCipher is the game's ChaCha variant (Aladin.Crypto.ChaCha20BurstStream):
// its own constants, a key- and nonce-dependent number of double rounds and a
// block counter starting at one. The importer uses the same cipher for game
// resources (native/importer/src/crypto.rs).
func aladinCipher(key []byte, nonce [12]byte, data []byte) []byte {
	var initial [16]uint32
	constants := []byte("A3AxwtfWD<PbxMx$")
	for i := 0; i < 4; i++ {
		initial[i] = binary.LittleEndian.Uint32(constants[i*4:])
	}
	for i := 0; i < 8; i++ {
		initial[4+i] = binary.LittleEndian.Uint32(key[i*4:])
	}
	initial[13] = binary.LittleEndian.Uint32(nonce[0:])
	initial[14] = binary.LittleEndian.Uint32(nonce[4:])
	initial[15] = binary.LittleEndian.Uint32(nonce[8:])
	k := func(i int) uint32 { return binary.LittleEndian.Uint32(key[i:]) }
	n := func(i int) uint32 { return binary.LittleEndian.Uint32(nonce[i:]) }
	u := ((k(20) + k(0)) ^ k(28)) + ((n(4) + n(0)) ^ n(8))
	turns := [16]int{6, 5, 6, 5, 5, 6, 5, 6, 6, 6, 5, 5, 5, 6, 6, 5}[((u>>7)&2)|((u>>2)&1)|((u>>13)&4)|((u>>2)&8)]
	out := make([]byte, len(data))
	var stream [64]byte
	for offset := 0; offset < len(data); offset += 64 {
		counter := uint32(offset/64) + 1
		s := initial
		s[12] = counter
		for range turns {
			quarter(&s, 0, 4, 8, 12)
			quarter(&s, 1, 5, 9, 13)
			quarter(&s, 2, 6, 10, 14)
			quarter(&s, 3, 7, 11, 15)
			quarter(&s, 0, 5, 10, 15)
			quarter(&s, 1, 6, 11, 12)
			quarter(&s, 2, 7, 8, 13)
			quarter(&s, 3, 4, 9, 14)
		}
		for i := range s {
			add := initial[i]
			if i == 12 {
				add = counter
			}
			binary.LittleEndian.PutUint32(stream[i*4:], s[i]+add)
		}
		end := min(offset+64, len(data))
		for i := offset; i < end; i++ {
			out[i] = data[i] ^ stream[i-offset]
		}
	}
	return out
}

func quarter(s *[16]uint32, a, b, c, d int) {
	rotl := func(v uint32, n uint) uint32 { return v<<n | v>>(32-n) }
	s[a] += s[b]
	s[d] = rotl(s[d]^s[a], 16)
	s[c] += s[d]
	s[b] = rotl(s[b]^s[c], 12)
	s[a] += s[b]
	s[d] = rotl(s[d]^s[a], 8)
	s[c] += s[d]
	s[b] = rotl(s[b]^s[c], 7)
}
