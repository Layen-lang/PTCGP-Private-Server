package gamerev

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// userPrefsKey is LtUserPrefsVersions.Version1.EncryptKey, the key of the
// game's encrypted preference files (Sharin.UserPreferences.EncryptedPreferenceFile).
var userPrefsKey = []byte{
	0xeb, 0x43, 0x7b, 0x9c, 0xa4, 0xf2, 0x59, 0x7a, 0x3b, 0x6c, 0xf4, 0x5c, 0x59, 0xb9, 0xa5, 0x3b,
	0xf7, 0xf5, 0x2a, 0xec, 0x08, 0x16, 0xba, 0xdd, 0x66, 0xf5, 0xf3, 0x97, 0xcb, 0xe4, 0xa6, 0xc0,
}

// AssetDownloadPrefs is the game file recording which asset index it
// downloaded last (files/UserPreferences/v1, in the app's private data).
const AssetDownloadPrefs = "AssetDownloadUserPrefs"

// DecodeUserPrefs reads an encrypted game preference file: "EPFL", a 64-bit
// nonce, a 32-bit nonce tail, then the encrypted entries. Each entry is a
// protobuf message {1: key, 2: value}; string values are returned.
func DecodeUserPrefs(data []byte) (map[string]string, error) {
	if len(data) < 16 || !bytes.Equal(data[:4], []byte("EPFL")) {
		return nil, fmt.Errorf("not an encrypted game preference file")
	}
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[:8], binary.LittleEndian.Uint64(data[4:12]))
	copy(nonce[8:], data[12:16])
	plain := aladinCipher(userPrefsKey, nonce, data[16:])
	values := map[string]string{}
	for len(plain) > 0 {
		number, kind, n := protowire.ConsumeTag(plain)
		if n < 0 {
			return nil, fmt.Errorf("unreadable game preferences: %w", protowire.ParseError(n))
		}
		plain = plain[n:]
		n = protowire.ConsumeFieldValue(number, kind, plain)
		if n < 0 {
			return nil, fmt.Errorf("unreadable game preferences: %w", protowire.ParseError(n))
		}
		field := plain[:n]
		plain = plain[n:]
		if kind != protowire.BytesType {
			continue
		}
		entry, m := protowire.ConsumeBytes(field)
		if m < 0 {
			continue
		}
		var key, value string
		for len(entry) > 0 {
			num, typ, k := protowire.ConsumeTag(entry)
			if k < 0 {
				break
			}
			entry = entry[k:]
			if typ != protowire.BytesType {
				k = protowire.ConsumeFieldValue(num, typ, entry)
				if k < 0 {
					break
				}
				entry = entry[k:]
				continue
			}
			v, k := protowire.ConsumeBytes(entry)
			if k < 0 {
				break
			}
			entry = entry[k:]
			switch num {
			case 1:
				key = string(v)
			case 2:
				value = string(v)
			}
		}
		if key != "" {
			values[key] = value
		}
	}
	return values, nil
}
