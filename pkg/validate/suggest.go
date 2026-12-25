package validate

import (
	"slices"
	"unicode/utf8"
)

// osaDistance is the optimal string alignment distance between a and b over
// runes: Levenshtein plus transposition of two adjacent runes as one edit.
func osaDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev2 := make([]int, len(rb)+1)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(rb)]
}

// suggest returns the candidates closest to word, sorted, or nil when none is
// close enough to be a likely typo. Callers drop keys already present first.
func suggest(word string, candidates []string) []string {
	limit := 2
	if utf8.RuneCountInString(word) <= 4 {
		limit = 1
	}
	best := limit + 1
	var out []string
	for _, c := range candidates {
		d := osaDistance(word, c)
		if d < 1 || d > limit {
			continue
		}
		switch {
		case d < best:
			best, out = d, []string{c}
		case d == best:
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// didYouMean renders the hint for suggest's result.
func didYouMean(sugg []string) string {
	switch len(sugg) {
	case 0:
		return ""
	case 1:
		return "did you mean " + quoteAll(sugg)[0] + "?"
	}
	return "did you mean " + orList(quoteAll(sugg)) + "?"
}
