package httpapi

import (
	"encoding/json"
	"io"
	"net/url"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
)

func TestDestinationEndpoints(t *testing.T) {
	s, admin, bob := jobStack(t)

	var list []map[string]any
	if err := json.Unmarshal(admin.must(200, "GET", "/destinations", nil).raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0]["name"] != "Videos" || list[0]["writable"] != true || list[0]["total_bytes"].(float64) <= 0 {
		t.Fatalf("destinations: %v", list)
	}

	r := admin.must(201, "POST", "/destinations/Videos/folders", map[string]string{"path": "Shows/New Show/"})
	if r.body["path"] != "Shows/New Show" || r.body["destination"] != "Videos" {
		t.Fatalf("create folder: %v", r.body)
	}
	if d := s.expectAudit("createDestinationFolder", audit.DestinationFolderCreated, admin.myID(), audit.DestinationTarget("Videos")).Details; d["path"] != "Shows/New Show" || d["destination"] != "Videos" {
		t.Fatalf("folder audit details: %v", d)
	}
	if r := admin.do("POST", "/destinations/Videos/folders", map[string]string{"path": "Shows/New Show"}); r.status != 409 || r.code() != "folder_exists" {
		t.Fatalf("existing folder: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/destinations/Videos/folders", map[string]string{"path": "../escape"}); r.status != 422 {
		t.Fatalf("..: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/destinations/Nope/folders", map[string]string{"path": "x"}); r.status != 404 || r.code() != "destination_not_found" {
		t.Fatalf("unknown destination: %d %s", r.status, r.raw)
	}

	r = admin.must(200, "GET", "/destinations/Videos/browse?path=Shows", nil)
	folders := r.body["folders"].([]any)
	if r.body["path"] != "Shows" || len(folders) != 1 || folders[0].(map[string]any)["name"] != "New Show" || r.body["truncated"] != false {
		t.Fatalf("browse: %v", r.body)
	}
	if n := s.auditCount(audit.DestinationFolderCreated); n != 1 {
		t.Fatalf("refused folder creations audited: %d rows", n)
	}
	if r := admin.do("GET", "/destinations/Videos/browse?path="+url.QueryEscape("../.."), nil); r.status != 422 {
		t.Fatalf("browse ..: %d", r.status)
	}
	if r := admin.do("GET", "/destinations/Videos/browse?path=missing", nil); r.status != 404 || r.code() != "folder_not_found" {
		t.Fatalf("browse missing: %d %s", r.status, r.raw)
	}

	// Regular users get 403 everywhere, and learn nothing about names.
	for _, c := range []struct{ method, path string }{
		{"GET", "/destinations"}, {"GET", "/destinations/Videos/browse"}, {"GET", "/destinations/Nope/browse"},
		{"POST", "/destinations/Videos/folders"},
	} {
		if r := bob.do(c.method, c.path, map[string]string{"path": "x"}); r.status != 403 || r.code() != "forbidden" {
			t.Errorf("bob %s %s: %d %s", c.method, c.path, r.status, r.raw)
		}
	}
	if r := bob.do("POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok", "destination": "Nope"}); r.status != 403 {
		t.Errorf("bob + unknown destination: %d (must not reveal whether it exists)", r.status)
	}
}

func TestDownloadToDestinationHTTP(t *testing.T) {
	s, admin, _ := jobStack(t)
	r := admin.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok", "destination": "Videos", "subfolder": "Movies"})
	id := r.body["id"].(float64)
	if r.body["subfolder"] != "Movies" || r.body["destination"] != "Videos" {
		t.Fatalf("created: %v", r.body)
	}
	j := admin.waitJob(id, done)
	f := j["files"].([]any)[0].(map[string]any)
	if j["status"] != "finished" || f["relative_path"] != "Movies/Fake Video.mp4" || j["files_expire_at"] != nil {
		t.Fatalf("job: %v", j)
	}
	ja := s.expectAudit("createDownloadJob", audit.JobCompletedToDestination, admin.myID(), audit.JobTarget(int64(id)))
	if files, _ := ja.Details["files"].([]any); ja.Details["destination"] != "Videos" || ja.Details["subfolder"] != "Movies" ||
		len(files) != 1 || files[0] != "Movies/Fake Video.mp4" {
		t.Fatalf("job audit details: %v", ja.Details)
	}
	res := admin.raw("GET", "/jobs/"+jsonNum(id)+"/files/0", nil)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || string(body) != "video-bytes-0123456789" {
		t.Fatalf("download from the library: %d %q", res.StatusCode, body)
	}
	if r := admin.do("POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok", "subfolder": "Movies"}); r.status != 422 {
		t.Fatalf("subfolder with device: %d", r.status)
	}

	// After losing the admin role, the library copy is no longer served.
	if _, err := s.st.W.Exec(`UPDATE users SET role_id = (SELECT id FROM roles WHERE name='user') WHERE username = 'admin'`); err != nil {
		t.Fatal(err)
	}
	if r := admin.do("GET", "/jobs/"+jsonNum(id)+"/files/0", nil); r.status != 403 || r.code() != "destination_forbidden" {
		t.Fatalf("demoted admin: %d %s", r.status, r.raw)
	}
}
