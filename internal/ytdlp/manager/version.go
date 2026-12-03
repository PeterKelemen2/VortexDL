package manager

import (
	"regexp"
	"strconv"
	"strings"
)

// versionRE is the only version form accepted from GitHub: yt-dlp's date
// versions, with a build suffix on nightly. Anything else is ignored, so a
// strange tag can never end up in a file path.
var versionRE = regexp.MustCompile(`^[0-9]{4}\.[0-9]{2}\.[0-9]{2}(\.[0-9]+)?$`)

// ValidVersion reports whether v is a yt-dlp version.
func ValidVersion(v string) bool { return len(v) <= 32 && versionRE.MatchString(v) }

// Compare returns -1, 0 or 1 as a is older than, equal to or newer than b,
// comparing the dot-separated parts as numbers. A missing part counts as 0,
// so 2026.11.20 < 2026.11.20.5.
func Compare(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		var x, y uint64
		if i < len(pa) {
			x, _ = strconv.ParseUint(pa[i], 10, 64)
		}
		if i < len(pb) {
			y, _ = strconv.ParseUint(pb[i], 10, 64)
		}
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	}
	return 0
}
