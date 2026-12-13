package httpapi

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
)

// jobStack is a stack with the job service and a signed-in admin and user.
func jobStack(t *testing.T) (*stack, *client, *client) {
	t.Helper()
	s := newStack(t, stackOpts{jobs: true})
	admin := setupAdmin(t, s)
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "bob", "role": "user", "password": pw})
	bob := s.client()
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	return s, admin, bob
}

func (c *client) waitJob(id float64, cond func(map[string]any) bool) map[string]any {
	c.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		r := c.must(200, "GET", "/jobs/"+jsonNum(id), nil)
		if cond(r.body) {
			return r.body
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("job %v: condition not met: %v", id, r.body)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func done(j map[string]any) bool {
	st := j["status"]
	return st == "finished" || st == "failed" || st == "canceled"
}

func (c *client) raw(method, path string, hdr map[string]string) *http.Response {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.base+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestJobLifecycleHTTP(t *testing.T) {
	s, _, bob := jobStack(t)

	r := bob.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok", "options": map[string]any{"quality": "720p", "embed_metadata": true}})
	id := r.body["id"].(float64)
	if r.body["status"] != "queued" || r.body["destination"] != "device" || r.body["options"].(map[string]any)["container"] != "auto" {
		t.Fatalf("created: %v", r.body)
	}
	j := bob.waitJob(id, done)
	if j["status"] != "finished" {
		t.Fatalf("job: %v", j)
	}
	files := j["files"].([]any)
	f0 := files[0].(map[string]any)
	if len(files) != 1 || f0["name"] != "Fake Video.mp4" || f0["available"] != true || f0["relative_path"] != nil || j["files_expire_at"] == nil {
		t.Fatalf("files: %v", j)
	}
	if strings.Contains(string(bob.must(200, "GET", "/jobs/"+jsonNum(id), nil).raw), s.cfg.DeviceDir) {
		t.Fatal("response contains a server path")
	}
	if n := s.auditCount(audit.JobCompletedToDestination); n != 0 {
		t.Fatalf("device job audited as saved to a destination: %d rows", n)
	}

	// Whole file.
	res := bob.raw("GET", "/jobs/"+jsonNum(id)+"/files/0", nil)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || string(body) != "video-bytes-0123456789" || res.Header.Get("Content-Type") != "video/mp4" ||
		res.Header.Get("Accept-Ranges") != "bytes" || res.Header.Get("Content-Disposition") != `attachment; filename="Fake Video.mp4"` ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("file: %d %q %v", res.StatusCode, body, res.Header)
	}
	// Resume with Range.
	res = bob.raw("GET", "/jobs/"+jsonNum(id)+"/files/0", map[string]string{"Range": "bytes=12-"})
	body, _ = io.ReadAll(res.Body)
	if res.StatusCode != 206 || string(body) != "0123456789" {
		t.Fatalf("range: %d %q", res.StatusCode, body)
	}
	if r := bob.do("GET", "/jobs/"+jsonNum(id)+"/files/1", nil); r.status != 404 {
		t.Fatalf("index out of range: %d", r.status)
	}

	// Zip of all files.
	res = bob.raw("GET", "/jobs/"+jsonNum(id)+"/archive", nil)
	body, _ = io.ReadAll(res.Body)
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || res.Header.Get("Content-Type") != "application/zip" || len(zr.File) != 1 ||
		res.Header.Get("Content-Disposition") != `attachment; filename="Fake Video.zip"` {
		t.Fatalf("archive: %v %v", err, res.Header)
	}

	// The thumbnail copy, revalidated by ETag.
	if j["has_thumbnail"] != true {
		t.Fatalf("has_thumbnail: %v", j)
	}
	res = bob.raw("GET", "/jobs/"+jsonNum(id)+"/thumbnail", nil)
	body, _ = io.ReadAll(res.Body)
	etag := res.Header.Get("ETag")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || !bytes.HasPrefix(body, []byte{0xFF, 0xD8, 0xFF}) ||
		etag == "" || res.Header.Get("Cache-Control") != "private, no-cache" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("thumbnail: %d %v", res.StatusCode, res.Header)
	}
	if res = bob.raw("GET", "/jobs/"+jsonNum(id)+"/thumbnail", map[string]string{"If-None-Match": etag}); res.StatusCode != 304 {
		t.Fatalf("thumbnail revalidation: %d", res.StatusCode)
	}

	// Lists, filters and other users.
	var page jobPage
	if err := json.Unmarshal(bob.must(200, "GET", "/jobs?status=finished&page_size=5", nil).raw, &page); err != nil || page.Total != 1 || page.PageSize != 5 || len(page.Items) != 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	bob.must(422, "GET", "/jobs?status=done", nil)
	bob.must(422, "GET", "/jobs?page=0", nil)
	bob.must(422, "GET", "/jobs?page_size=101", nil)
	if r := s.client().do("GET", "/jobs/"+jsonNum(id), nil); r.status != 401 {
		t.Fatalf("anonymous: %d", r.status)
	}

	bob.must(409, "POST", "/jobs/"+jsonNum(id)+"/cancel", nil)
	bob.must(409, "POST", "/jobs/"+jsonNum(id)+"/retry", nil)
	bob.must(204, "DELETE", "/jobs/"+jsonNum(id), nil)
	bob.must(404, "GET", "/jobs/"+jsonNum(id), nil)
	bob.must(404, "GET", "/jobs/abc", nil)
}

func TestJobIsolationAndDestinations(t *testing.T) {
	_, admin, bob := jobStack(t)
	r := admin.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"})
	id := jsonNum(r.body["id"].(float64))
	admin.waitJob(r.body["id"].(float64), done)
	for _, path := range []string{"/jobs/" + id, "/jobs/" + id + "/files/0", "/jobs/" + id + "/archive", "/jobs/" + id + "/thumbnail"} {
		if r := bob.do("GET", path, nil); r.status != 404 {
			t.Errorf("bob GET %s: %d", path, r.status)
		}
	}
	if r := bob.do("POST", "/jobs/"+id+"/cancel", nil); r.status != 404 {
		t.Errorf("bob cancel: %d", r.status)
	}
	if r := bob.do("DELETE", "/jobs/"+id, nil); r.status != 404 {
		t.Errorf("bob delete: %d", r.status)
	}
	var page jobPage
	_ = json.Unmarshal(bob.must(200, "GET", "/jobs", nil).raw, &page)
	if page.Total != 0 {
		t.Fatalf("bob sees %d jobs", page.Total)
	}

	if r := bob.do("POST", "/jobs/downloads", map[string]any{"url": "https://x.example/v", "destination": "Videos"}); r.status != 403 || r.code() != "destination_forbidden" {
		t.Fatalf("user + host destination: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/jobs/downloads", map[string]any{"url": "https://x.example/v", "destination": "Nope"}); r.status != 404 || r.code() != "destination_not_found" {
		t.Fatalf("admin + unknown destination: %d %s", r.status, r.raw)
	}
	r = bob.do("POST", "/jobs/downloads", map[string]any{"url": "javascript:alert(1)", "options": map[string]any{"quality": "4k"}})
	f, _ := r.body["error"].(map[string]any)["fields"].(map[string]any)
	if r.status != 422 || f["url"] == nil || f["options.quality"] == nil {
		t.Fatalf("validation: %d %s", r.status, r.raw)
	}
	if r := bob.do("POST", "/jobs/downloads", map[string]any{"url": "https://x.example/v", "options": map[string]any{"format": "bestvideo --exec rm"}}); r.status != 400 {
		t.Fatalf("unknown option accepted: %d %s", r.status, r.raw)
	}
}

func TestQuotaHTTP(t *testing.T) {
	s := newStack(t, stackOpts{jobs: true, downloads: func(c *config.Downloads) { c.Quota = 1 }})
	a := setupAdmin(t, s)
	r := a.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"})
	a.waitJob(r.body["id"].(float64), done)
	if r := a.do("POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"}); r.status != 409 || r.code() != "quota_exceeded" {
		t.Fatalf("over quota: %d %s", r.status, r.raw)
	}
}

func TestUsageHTTP(t *testing.T) {
	s := newStack(t, stackOpts{jobs: true, downloads: func(c *config.Downloads) {
		c.Quota = 5 << 30
		c.Retention = 24 * time.Hour
	}})
	a := setupAdmin(t, s)
	if r := a.must(200, "GET", "/jobs/usage", nil); r.body["device_bytes"] != 0.0 || r.body["quota_bytes"] != float64(5<<30) || r.body["retention_seconds"] != 86400.0 {
		t.Fatalf("before: %v", r.body)
	}
	r := a.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"})
	a.waitJob(r.body["id"].(float64), done)
	if r := a.must(200, "GET", "/jobs/usage", nil); r.body["device_bytes"].(float64) <= 0 {
		t.Fatalf("after: %v", r.body)
	}
	if r := s.client().do("GET", "/jobs/usage", nil); r.status != 401 {
		t.Fatalf("anonymous: %d", r.status)
	}
}

func TestAttachmentHeader(t *testing.T) {
	for in, want := range map[string]string{
		"Fake Video.mp4":     `attachment; filename="Fake Video.mp4"`,
		"Ünïcode – 日本.mp3":   `attachment; filename*=utf-8''%C3%9Cn%C3%AFcode%20%E2%80%93%20%E6%97%A5%E6%9C%AC.mp3`,
		"a\"b/c\\d\r\nX.mp4": `attachment; filename=a_b_c_d__X.mp4`,
	} {
		if got := attachment(in); got != want {
			t.Errorf("attachment(%q) = %q, want %q", in, got, want)
		}
	}
}

// sseReader reads events from /events.
type sseReader struct {
	t   *testing.T
	res *http.Response
	br  *bufio.Reader
}

func (c *client) events() *sseReader {
	c.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", c.base+"/events", nil)
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		c.t.Fatalf("/events: %d %v", res.StatusCode, res.Header)
	}
	return &sseReader{t: c.t, res: res, br: bufio.NewReader(res.Body)}
}

// next returns the next event's name and data, skipping comments and retry
// lines. ok is false when the stream ended.
func (r *sseReader) next() (name, data string, ok bool) {
	r.t.Helper()
	for {
		line, err := r.br.ReadString('\n')
		if err != nil {
			return "", "", false
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			name = line[7:]
		case strings.HasPrefix(line, "data: "):
			data = line[6:]
		case line == "" && name != "":
			return name, data, true
		}
	}
}

func TestEventStream(t *testing.T) {
	old := sseHeartbeat
	sseHeartbeat = 200 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = old })

	_, admin, bob := jobStack(t)
	ev := bob.events()
	name, data, ok := ev.next()
	if !ok || name != "ready" || data != `{"server_version":"test"}` {
		t.Fatalf("first event: %q %q", name, data)
	}
	adminEv := admin.events()
	adminEv.next() // ready

	r := bob.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"})
	id := r.body["id"].(float64)
	seen := map[string]bool{}
	for !seen["finished"] {
		name, data, ok := ev.next()
		if !ok {
			t.Fatalf("stream ended; seen %v", seen)
		}
		if name != "job_update" {
			continue
		}
		var j map[string]any
		if err := json.Unmarshal([]byte(data), &j); err != nil || j["id"] != id {
			t.Fatalf("job_update: %q", data)
		}
		seen[j["status"].(string)] = true
	}
	if !seen["queued"] || !seen["running"] {
		t.Fatalf("statuses seen: %v", seen)
	}

	// The admin's stream doesn't get bob's job events, only pings.
	admin.must(204, "POST", "/auth/logout", nil)
	name, _, ok = adminEv.next()
	if !ok || name != "session_revoked" {
		t.Fatalf("after logout: %q %v", name, ok)
	}
	if _, _, ok := adminEv.next(); ok {
		t.Fatal("stream continued after session_revoked")
	}
}
