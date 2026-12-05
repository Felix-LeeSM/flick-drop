package clientcrypto

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestGeneratePassphraseMatchesTheWebShape(t *testing.T) {
	withTimeout(t, time.Minute)
	// Crockford base32 without i, l, o, u, in four hyphen-joined groups of four: 16 × 5 bits = 80 bits.
	shape := regexp.MustCompile(`^[0-9a-hjkmnp-tv-z]{4}(-[0-9a-hjkmnp-tv-z]{4}){3}$`)
	seen := map[string]bool{}
	symbols := map[rune]bool{}
	for range 200 {
		passphrase, err := GeneratePassphrase()
		if err != nil {
			t.Fatalf("GeneratePassphrase: %v", err)
		}
		if !shape.MatchString(passphrase) {
			t.Fatalf("passphrase %q does not match %s", passphrase, shape)
		}
		if seen[passphrase] {
			t.Fatalf("passphrase %q repeated", passphrase)
		}
		seen[passphrase] = true
		for _, symbol := range strings.ReplaceAll(passphrase, "-", "") {
			symbols[symbol] = true
		}
	}
	// 3,200 draws leave a given symbol unseen with odds (31/32)^3200 ≈ 1e-44, so all 32 symbols carry the 5 bits.
	if len(symbols) != 32 {
		t.Errorf("200 passphrases used %d distinct symbols, want all 32", len(symbols))
	}
}
