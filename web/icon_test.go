package web

import (
	"bytes"
	"encoding/base64"
	"os"
	"regexp"
	"testing"
)

// The Dockerfile's dev.dozzle.icon label is the favicon as a data URI. The
// label has to be a literal, so this test keeps it in step with the file.
func TestDozzleIconMatchesFavicon(t *testing.T) {
	dockerfile, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	favicon, err := os.ReadFile("../frontend/public/favicon.svg")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^LABEL dev\.dozzle\.icon="data:image/svg\+xml;base64,([A-Za-z0-9+/=]+)"$`).FindSubmatch(dockerfile)
	if m == nil {
		t.Fatal("Dockerfile has no dev.dozzle.icon label with a base64 SVG data URI")
	}
	// Dozzle ignores a value over 16 KB.
	if n := len(m[0]) - len(`LABEL dev.dozzle.icon=""`); n > 16*1024 {
		t.Fatalf("dev.dozzle.icon is %d bytes, Dozzle's limit is 16 KB", n)
	}
	got, err := base64.StdEncoding.DecodeString(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, favicon) {
		t.Fatal(`dev.dozzle.icon differs from frontend/public/favicon.svg; regenerate it with:
  echo "data:image/svg+xml;base64,$(base64 -w0 frontend/public/favicon.svg)"`)
	}
}
