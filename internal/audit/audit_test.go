package audit

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

// The Action constants and the AuditAction enum in the API spec must name
// the same actions, so the audit-log filter accepts every recorded action.
func TestActionsMatchSpec(t *testing.T) {
	f, err := os.Open("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var spec []string
	in, items := false, false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "    AuditAction:":
			in = true
		case in && strings.TrimSpace(line) == "enum:":
			items = true
		case in && items && strings.HasPrefix(line, "        - "):
			spec = append(spec, strings.TrimPrefix(line, "        - "))
		case in && items:
			in = false
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(spec) == 0 {
		t.Fatal("AuditAction enum not found in api/openapi.yaml")
	}
	var code []string
	for _, a := range Actions {
		code = append(code, string(a))
	}
	slices.Sort(spec)
	slices.Sort(code)
	if !slices.Equal(spec, code) {
		t.Fatalf("audit.Actions and the AuditAction enum differ:\ncode: %v\nspec: %v", code, spec)
	}
	if len(slices.Compact(code)) != len(Actions) {
		t.Fatal("audit.Actions has duplicates")
	}
}
