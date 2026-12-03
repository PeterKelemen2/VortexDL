package httpapi

import (
	"testing"
	"time"
)

// An admin's change to a user reaches that user's open event streams at
// once, not at the next heartbeat (20 s here): a demoted admin gets no more
// admin events, and the stream ends with session_revoked.
func TestAdminChangesReachOpenStreamsAtOnce(t *testing.T) {
	s := newStack(t, stackOpts{jobs: true})
	admin := setupAdmin(t, s)
	carol := s.addUser(admin, "carol", "admin")
	carolID := s.userID("carol")

	ev := carol.events()
	ev.next() // ready
	start := time.Now()
	admin.must(200, "PATCH", userPath(carolID, ""), map[string]any{"confirm_username": "carol", "role": "user"})
	// Published after the demotion's response: carol must not get it.
	s.hub.PublishAdmins("probe", map[string]any{})
	name, _, ok := ev.next()
	if !ok || name != "session_revoked" {
		t.Fatalf("first event after the demotion: %q %v, want session_revoked", name, ok)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("session_revoked took %v; it should not wait for the heartbeat", d)
	}

	// The same for a sign-out by an admin.
	dave := s.addUser(admin, "dave", "user")
	ev = dave.events()
	ev.next()
	start = time.Now()
	admin.must(204, "DELETE", userPath(s.userID("dave"), "/sessions"), nil)
	if name, _, ok := ev.next(); !ok || name != "session_revoked" || time.Since(start) > 5*time.Second {
		t.Fatalf("after sign-out: %q %v after %v", name, ok, time.Since(start))
	}
}
