package wonderpick

import (
	mathrand "math/rand"
	"strconv"
	"strings"
	"unicode/utf8"
)

// nicknameLimit is the longest nickname the game accepts.
const nicknameLimit = 14

// The nicknames of the players the server simulates are made up, never copied.
// Their shapes follow what players of the game choose: mostly one capitalized
// word of 4 to 9 letters, one in four in lower case, one in seven ending with
// a number, and a few in capitals, in two words or in Japanese.
var (
	nameStarts  = strings.Fields("a e i o u ka ko ky la le li lo lu ma me mi mo na ne ni no ra re ri ro ru sa se shi so ta te ti to va ve vi yo yu za ze ha he hi jo ju ja da de di do el al ar an en is or ax zy fa fe fi bra bri cla dra fre gla kri tri sté cha che")
	nameMiddles = strings.Fields("la li lo ra ri ro na ni no ma mi mo ka ki ko sa si so ta ti to da di do va vi ve le re ne me se lla nna rri ssa ndra lya rya")
	nameEnds    = strings.Fields("n s x a o i ra ro ri na no ni ka ko ki ra ta to ti us is os as el al an en in on yn ia io ya yo ley lly lin line rine rick ric zu shi mi mo mu do dy sy vy ck th nn tte lle")

	nameWords = strings.Fields(`amber arrow ash atlas aube aura autumn azur berry bird biscuit blaze blue brume bubble bunny cactus candy caramel cat
		cedar cerise cherry chaton chip cinder clover cloud cobalt coco comet cookie coral cosmo crow crystal dawn delta demon donut dragon dream dune dusk
		eagle echo eclipse ember fable falcon fennec feu ficelle flame flash flocon flower fox frost galaxy galet ghost ginger glace golem hazel hero honey ice
		indigo iris ivy jade jelly joker jungle kiwi knight koala lapin leaf lemon lilas lion lotus lucky lune lynx magic mango maple marble meadow melon
		meteor mint mist mistral mochi moka moon moss mousse muffin nacre neige neon night ninja nova nuage nuit ocean olive onyx orage orbit otter owl
		panda peach pepper phoenix pirate pixel plume pluto polar pollen poppy potato prisme pudding puma quartz queen rain raven river robin rocket ronin
		ruby rune sable sage saturn shadow shiny silver sirius sky sloth snow soda soleil spark spirit star storm sugar sunny sushi taiga tango tempest tiger
		toast topaz truffe turbo vanilla velvet violet void volt walnut wave whale willow wind winter wolf yeti yuzu zephyr zeste`)
	nameTitles = strings.Fields("Baby Big Captain Dark Doctor Dr El King La Lady Le Little Lord Magic Master Miss Mister Mr Petit Princess Pro Queen Red Sir Super The Tiny Ultra")

	nameKana       = strings.Fields("あお あき あめ いちご うみ かえで くま くろ ここ こはる さくら しろ すず そら たま つき とら なつ ねこ はな はる ひな ひかり ふく ほし まる みお みかん みるく もも ゆき ゆず ゆめ らい りく りん るな れお わか")
	nameKanaSuffix = strings.Fields("ちゃん くん まる たろう っち ぴょん すけ のすけ")

	// nameRefused holds what the syllables must not spell.
	nameRefused = strings.Fields("anal anus bite cona cul fag fuck hitler kike merde naz nig nique penis pute putin rape salo sex shit suce tits viol")
)

// Nicknames makes up examples of the nicknames simulated players get.
func Nicknames(count int) []string {
	rng := mathrand.New(mathrand.NewSource(mathrand.Int63()))
	names := make([]string, count)
	for i := range names {
		names[i] = nickname(rng)
	}
	return names
}

// nickname makes up the nickname of a player.
func nickname(rng *mathrand.Rand) string {
	for {
		name := nicknameBase(rng)
		if !strings.HasPrefix(name, "xX") && rng.Intn(100) < 16 {
			if name += nicknameNumber(rng); rng.Intn(12) == 0 {
				name = strings.TrimRight(name, "0123456789") + "_" + name[len(strings.TrimRight(name, "0123456789")):]
			}
		}
		switch roll := rng.Intn(100); {
		case roll < 23:
			name = strings.ToLower(name)
		case roll < 26:
			name = strings.ToUpper(name)
		}
		if size := utf8.RuneCountInString(name); size >= 2 && size <= nicknameLimit {
			return name
		}
	}
}

func nicknameBase(rng *mathrand.Rand) string {
	pick := func(from []string) string { return from[rng.Intn(len(from))] }
	switch roll := rng.Intn(100); {
	case roll < 6:
		name := pick(nameKana)
		if rng.Intn(5) < 2 {
			name += pick(nameKanaSuffix)
		}
		return name
	case roll < 26:
		return capitalized(pick(nameWords))
	case roll < 32:
		return pick(nameTitles) + pick([]string{"", "", " "}) + capitalized(pick(nameWords))
	case roll < 40:
		return capitalized(pick(nameWords)) + pick([]string{"", "", "", "", " ", "_"}) + capitalized(pick(nameWords))
	case roll < 41:
		return "xX" + capitalized(pick(nameWords)) + "Xx"
	case roll < 43:
		return pick(nameTitles) + " " + invented(rng)
	default:
		return invented(rng)
	}
}

// invented joins syllables into a name of 4 to 9 letters.
func invented(rng *mathrand.Rand) string {
	for {
		name := nameStarts[rng.Intn(len(nameStarts))]
		for range []int{0, 0, 1, 1, 1, 1, 2}[rng.Intn(7)] {
			name += nameMiddles[rng.Intn(len(nameMiddles))]
		}
		name += nameEnds[rng.Intn(len(nameEnds))]
		if size := utf8.RuneCountInString(name); size >= 4 && size <= 9 && pronounceable(name) {
			return capitalized(name)
		}
	}
}

// pronounceable refuses rows of vowels or consonants, stutters and insults.
func pronounceable(name string) bool {
	for _, refused := range nameRefused {
		if strings.Contains(name, refused) {
			return false
		}
	}
	letters := []rune(name)
	vowels, consonants := 0, 0
	for i, letter := range letters {
		if strings.ContainsRune("aeiouyé", letter) {
			vowels, consonants = vowels+1, 0
		} else {
			vowels, consonants = 0, consonants+1
		}
		if vowels > 2 || consonants > 2 || i >= 3 && letters[i] == letters[i-2] && letters[i-1] == letters[i-3] {
			return false
		}
	}
	return true
}

// nicknameNumber is what players add to a name: often two figures, sometimes
// one, a year or a longer number.
func nicknameNumber(rng *mathrand.Rand) string {
	switch roll := rng.Intn(100); {
	case roll < 16:
		return strconv.Itoa(1 + rng.Intn(9))
	case roll < 45:
		return strconv.Itoa(10 + rng.Intn(90))
	case roll < 80:
		year := 1985 + rng.Intn(28)
		return strconv.Itoa(year)[2:]
	case roll < 90:
		return strconv.Itoa(100 + rng.Intn(900))
	default:
		return strconv.Itoa(1985 + rng.Intn(28))
	}
}

func capitalized(word string) string {
	first, size := utf8.DecodeRuneInString(word)
	return strings.ToUpper(string(first)) + word[size:]
}
