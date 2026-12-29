package events

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Run IDs are 16 characters of lowercase Crockford base32: 6 characters of
// seconds since idEpoch (enough until 2060), then 10 random characters (50
// bits). They sort by start time as plain strings. The first ShortIDLen
// characters (the second the run started plus one random character) are the
// display form. Two runs started in the same second share it 1 time in 32, so
// names that must differ between runs take NameIDLen characters instead (1
// time in about a million).
const (
	runIDLen   = 16
	timeChars  = 6
	ShortIDLen = 7
	NameIDLen  = 10
	alphabet   = "0123456789abcdefghjkmnpqrstvwxyz"
)

var idEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// NewRunID returns a new run ID for a run starting at t.
func NewRunID(t time.Time) string {
	secs := t.Sub(idEpoch) / time.Second
	if secs < 0 {
		secs = 0
	}
	var b [runIDLen]byte
	v := uint64(secs)
	for i := timeChars - 1; i >= 0; i-- {
		b[i] = alphabet[v&31]
		v >>= 5
	}
	var r [runIDLen - timeChars]byte
	if _, err := rand.Read(r[:]); err != nil {
		panic(fmt.Sprintf("events: reading random bytes: %v", err)) // crypto/rand does not fail on supported platforms
	}
	for i, x := range r {
		b[timeChars+i] = alphabet[x&31]
	}
	return string(b[:])
}

// ShortID returns the display prefix of id.
func ShortID(id string) string { return id[:min(len(id), ShortIDLen)] }

// NameID returns the prefix of id that goes into the names of what a run
// leaves behind: its work branch and local delivery's directory.
func NameID(id string) string { return id[:min(len(id), NameIDLen)] }

// ValidRunID reports whether s has the shape NewRunID produces.
func ValidRunID(s string) bool {
	if len(s) != runIDLen {
		return false
	}
	for i := range len(s) {
		if !strings.ContainsRune(alphabet, rune(s[i])) {
			return false
		}
	}
	return true
}

// RunIDTime returns the second a run ID was created in.
func RunIDTime(id string) (time.Time, bool) {
	if !ValidRunID(id) {
		return time.Time{}, false
	}
	var v int64
	for i := range timeChars {
		v = v<<5 | int64(strings.IndexByte(alphabet, id[i]))
	}
	return idEpoch.Add(time.Duration(v) * time.Second), true
}

// ErrNoRun and ErrAmbiguousRun are returned (wrapped) by MatchRunID.
var (
	ErrNoRun        = errors.New("no run matches")
	ErrAmbiguousRun = errors.New("several runs match")
)

// MatchRunID returns the single id in ids that starts with prefix. It reports
// ErrNoRun when none does and ErrAmbiguousRun, listing the candidates' short
// forms, when several do. An exact match wins even if it is also a prefix of
// another id.
func MatchRunID(ids []string, prefix string) (string, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if prefix == "" {
		return "", fmt.Errorf("%w: empty run ID", ErrNoRun)
	}
	var found []string
	for _, id := range ids {
		if id == prefix {
			return id, nil
		}
		if strings.HasPrefix(id, prefix) {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w %q", ErrNoRun, prefix)
	case 1:
		return found[0], nil
	}
	slices.Sort(found)
	return "", fmt.Errorf("%w %q: %s; type more characters", ErrAmbiguousRun, prefix, strings.Join(found, ", "))
}
