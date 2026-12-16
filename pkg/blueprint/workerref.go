package blueprint

import "regexp"

// sharedWorkerRef is common.schema.json's $defs.sharedWorkerRef pattern.
// TestSharedWorkerRefMatchesSchema keeps them in sync. (RE2's \s is ASCII-only;
// ECMA's also matches Unicode spaces. The difference only affects selectors.)
var sharedWorkerRef = regexp.MustCompile(`^warp/[a-z0-9][a-z0-9_-]*/[a-z0-9][a-z0-9_-]*@[^@\s][^@\r\n]*$`)

// IsSharedWorkerRef reports whether name is a versioned shared worker
// reference (warp/<roster>/<name>@<selector>) rather than a local worker name.
func IsSharedWorkerRef(name string) bool { return sharedWorkerRef.MatchString(name) }
