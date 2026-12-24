package wonderpick

import (
	mathrand "math/rand"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestNicknamesLookLikePlayers(t *testing.T) {
	const total = 20000
	rng := mathrand.New(mathrand.NewSource(1))
	seen := map[string]bool{}
	var numbers, lower, japanese int
	for range total {
		name := nickname(rng)
		if size := utf8.RuneCountInString(name); size < 2 || size > nicknameLimit || strings.TrimSpace(name) != name {
			t.Fatalf("nickname %q does not fit the game", name)
		}
		last, _ := utf8.DecodeLastRuneInString(name)
		if unicode.IsDigit(last) {
			numbers++
		}
		if first, _ := utf8.DecodeRuneInString(name); unicode.Is(unicode.Hiragana, first) {
			japanese++
		} else if name == strings.ToLower(name) {
			lower++
		}
		seen[name] = true
	}
	for label, check := range map[string]struct{ got, low, high int }{
		"distinct":      {len(seen), 60, 100},
		"with a number": {numbers, 10, 20},
		"lower case":    {lower, 17, 28},
		"Japanese":      {japanese, 3, 9},
	} {
		if share := check.got * 100 / total; share < check.low || share > check.high {
			t.Errorf("%s: %d%%, want %d to %d%%", label, share, check.low, check.high)
		}
	}
}

func TestInventedNamesAreRefused(t *testing.T) {
	for name, want := range map[string]bool{"kaori": true, "mirano": true, "kritn": true, "aeio": false, "mimimi": false, "drack": true, "anthr": false, "sexa": false} {
		if pronounceable(name) != want {
			t.Errorf("pronounceable(%q) = %v", name, !want)
		}
	}
}
