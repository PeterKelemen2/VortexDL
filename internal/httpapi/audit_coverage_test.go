package httpapi

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// auditExempt lists the mutating endpoints that write no audit row, with the
// reason. Everything that changes accounts, sessions, roles, passwords,
// destinations or yt-dlp must be audited and asserted with expectAudit
// instead.
var auditExempt = map[string]string{
	"requestEmailVerification": "only emails a link; the account changes when the link is used, which verifyEmail audits",
	"requestPasswordReset":     "only emails a link; the password changes when the link is used, which resetPassword audits",
	"cancelJob":                "acts on the caller's own job only; the job's history (status, finished_at, error) is the record",
	"retryJob":                 "acts on the caller's own job only; the job's history (status, finished_at, error) is the record",
	"deleteJob":                "acts on the caller's own stopped job only; it removes that job's record and device files, nothing shared or security-relevant",
	"dismissYtdlpUpdate":       "a per-admin display preference (hides the update banner); changes no setting",
}

// specPath is api/openapi.yaml, relative to this package.
const specPath = "../../api/openapi.yaml"

// mutatingOperations returns the operationIds of the POST, PUT, PATCH and
// DELETE operations under paths: in the spec. It reads the layout the spec
// uses (paths at 2 spaces, methods at 4, operationId at 6), so no YAML
// library is needed.
func mutatingOperations(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ops []string
	inPaths := false
	pending := "" // a mutating method whose operationId hasn't been seen yet
	route := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " ")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		key := strings.TrimSuffix(strings.TrimSpace(line), ":")
		switch {
		case line == "paths:":
			inPaths = true
			continue
		case !inPaths || line == "" || strings.HasPrefix(key, "#"):
			continue
		}
		if pending != "" && indent <= 4 {
			return nil, fmt.Errorf("%s %s has no operationId", pending, route)
		}
		switch {
		case indent == 0: // the next top-level key
			inPaths = false
		case indent == 2 && strings.HasPrefix(key, "/"):
			route = key
		case indent == 4 && slices.Contains([]string{"post", "put", "patch", "delete"}, key):
			pending = key
		case indent == 6 && strings.HasPrefix(key, "operationId:") && pending != "":
			ops = append(ops, strings.TrimSpace(strings.TrimPrefix(key, "operationId:")))
			pending = ""
		}
	}
	if pending != "" {
		return nil, fmt.Errorf("%s %s has no operationId", pending, route)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return ops, nil
}

// auditCoverageProblems compares the spec's mutating operations with the
// ones tests asserted an audit row for and with auditExempt.
func auditCoverageProblems() []string {
	ops, err := mutatingOperations(specPath)
	if err != nil {
		return []string{"read " + specPath + ": " + err.Error()}
	}
	if len(ops) == 0 {
		return []string{"no mutating operations found in " + specPath}
	}
	var problems []string
	for _, op := range ops {
		_, covered := auditCovered.Load(op)
		_, exempt := auditExempt[op]
		switch {
		case covered && exempt:
			problems = append(problems, op+": exempt in auditExempt but also asserted with expectAudit; remove the exemption")
		case !covered && !exempt:
			problems = append(problems, op+": no test asserts its audit row with expectAudit (or exempt it in auditExempt with a reason)")
		}
	}
	for op := range auditExempt {
		if !slices.Contains(ops, op) {
			problems = append(problems, op+": exempt in auditExempt but not a mutating operation in the spec; remove the exemption")
		}
	}
	auditCovered.Range(func(k, _ any) bool {
		if !slices.Contains(ops, k.(string)) {
			problems = append(problems, k.(string)+": expectAudit names an operationId that is not a mutating operation in the spec")
		}
		return true
	})
	slices.Sort(problems)
	return problems
}

// checkAuditCoverage runs after the package's tests (from TestMain). When
// they all ran and passed, every mutating endpoint in the spec must have
// had its audit row asserted or be exempt. It returns the exit code.
func checkAuditCoverage(code int) int {
	if code != 0 || testing.Short() {
		return code
	}
	for _, name := range []string{"test.run", "test.skip", "test.list"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return code // only part of the package ran
		}
	}
	problems := auditCoverageProblems()
	if len(problems) == 0 {
		return code
	}
	fmt.Fprintln(os.Stderr, "FAIL: audit coverage (every mutating endpoint needs an expectAudit assertion):")
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, "\t"+p)
	}
	return 1
}

func TestMutatingOperationsFromSpec(t *testing.T) {
	ops, err := mutatingOperations(specPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"register", "logout", "updateMe", "revokeSession", "createDestinationFolder", "updateYtdlpSettings", "deleteJob"} {
		if !slices.Contains(ops, want) {
			t.Errorf("%s missing from %v", want, ops)
		}
	}
	for _, read := range []string{"getHealth", "getMe", "listSessions", "listJobs", "adminListAuditEvents", "adminGetSettings", "getYtdlpStatus"} {
		if slices.Contains(ops, read) {
			t.Errorf("read-only %s counted as mutating", read)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(ops)))) != len(ops) {
		t.Errorf("duplicate operationIds: %v", ops)
	}
	for op, reason := range auditExempt {
		if !slices.Contains(ops, op) || strings.TrimSpace(reason) == "" {
			t.Errorf("exemption %s: not a mutating operation, or no reason", op)
		}
	}
}
