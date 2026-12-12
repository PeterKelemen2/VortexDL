package jobs

import (
	"strings"
	"testing"
)

// The message names the host without the port, for IPv4, IPv6 and names.
func TestBlockedErrorNamesTheHost(t *testing.T) {
	for target, host := range map[string]string{
		"127.0.0.1:8080":          "127.0.0.1",
		"[::1]:8080":              "::1",
		"[::ffff:127.0.0.1]:8080": "::ffff:127.0.0.1",
		"localtest.me:8080":       "localtest.me",
		"10.0.0.2":                "10.0.0.2", // no port
	} {
		e := blockedError(target)
		if e.code != "private_address_blocked" || !strings.Contains(e.msg, "reach "+host+", which") {
			t.Errorf("%s: %+v", target, e)
		}
	}
}
