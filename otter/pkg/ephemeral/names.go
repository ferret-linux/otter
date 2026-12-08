package ephemeral

import "strconv"

// Short, lowercase, water and riverbank words for generated names.
//
//nolint:gochecknoglobals // fixed word lists
var (
	adjectives = []string{
		"calm", "clear", "cool", "damp", "deep", "dewy", "foggy", "gentle", "glassy",
		"hazy", "misty", "mossy", "muddy", "pebbly", "quiet", "reedy", "rocky", "sandy",
		"shady", "silty", "silver", "sleepy", "still", "sunny", "swift", "windy",
	}
	waterNouns = []string{
		"bank", "bay", "beck", "brook", "burn", "cove", "creek", "current", "delta",
		"eddy", "fen", "ford", "inlet", "lagoon", "marsh", "pond", "pool", "reed",
		"rill", "ripple", "shoal", "spring", "stream", "tide", "wave", "weir",
	}
)

// nameTries is how many random names are tried before a number is added.
const nameTries = 10

// GenerateName returns an unused <adjective>-<water-noun> name. intn
// returns a random number in [0, n).
func GenerateName(taken func(string) bool, intn func(int) int) string {
	pick := func() string {
		return adjectives[intn(len(adjectives))] + "-" + waterNouns[intn(len(waterNouns))]
	}
	var name string
	for range nameTries {
		if name = pick(); !taken(name) {
			return name
		}
	}
	for n := 2; ; n++ {
		if candidate := name + "-" + strconv.Itoa(n); !taken(candidate) {
			return candidate
		}
	}
}
