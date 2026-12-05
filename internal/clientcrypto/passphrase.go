package clientcrypto

import (
	"crypto/rand"
	"strings"
)

// Twin of web/src/lib/crypto/passphrase.ts: Crockford base32 (no i, l, o, u) so a passphrase read aloud has no look-alikes.
const passphraseAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

const (
	passphraseGroups      = 4
	passphraseGroupLength = 4
)

// GeneratePassphrase returns 80 bits, out of reach of an offline guess against the stored access-proof hash.
func GeneratePassphrase() (string, error) {
	random := make([]byte, passphraseGroups*passphraseGroupLength)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	groups := make([]string, 0, passphraseGroups)
	for start := 0; start < len(random); start += passphraseGroupLength {
		var group strings.Builder
		for _, b := range random[start : start+passphraseGroupLength] {
			// 32 divides 256, so the low five bits of a uniform byte pick a symbol without bias.
			group.WriteByte(passphraseAlphabet[b&31])
		}
		groups = append(groups, group.String())
	}
	return strings.Join(groups, "-"), nil
}
