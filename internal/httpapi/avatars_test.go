package httpapi

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
)

// testImage returns a w×h opaque image: red on the left, blue on the right.
func testImage(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, image.Rect(0, 0, w/2, h), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(w/2, 0, w, h), image.NewUniform(color.RGBA{0, 0, 255, 255}), image.Point{}, draw.Src)
	return m
}

func pngOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// upload posts data as the multipart field, labelled with ctype.
func (c *client) upload(field, ctype string, data []byte) resp {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+field+`"; filename="../../etc/me.jpg"`)
	h.Set("Content-Type", ctype)
	pw, err := mw.CreatePart(h)
	if err != nil {
		c.t.Fatal(err)
	}
	_, _ = pw.Write(data)
	_ = mw.Close()
	return c.sendBody("POST", "/auth/me/avatars", mw.FormDataContentType(), body.Bytes())
}

func (c *client) sendBody(method, path, ctype string, body []byte) resp {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	r := resp{status: res.StatusCode, header: res.Header, raw: buf.Bytes()}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") && len(r.raw) > 0 && r.raw[0] == '{' {
		_ = json.Unmarshal(r.raw, &r.body)
	}
	return r
}

func (c *client) mustUpload(data []byte) map[string]any {
	c.t.Helper()
	r := c.upload("image", "image/png", data)
	if r.status != 201 {
		c.t.Fatalf("upload: %d %s", r.status, r.raw)
	}
	return r.body
}

func idPath(id any) string { return strconv.FormatInt(int64(id.(float64)), 10) }

func keys(m map[string]any) string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return strings.Join(k, ",")
}

func avatarStack(t *testing.T, o stackOpts) (*stack, *client, int64, *client, int64) {
	t.Helper()
	s := newStack(t, o)
	admin := setupAdmin(t, s)
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "bob", "role": "user", "password": pw})
	bob := s.client()
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	aid := int64(admin.must(200, "GET", "/auth/me", nil).body["id"].(float64))
	bid := int64(bob.must(200, "GET", "/auth/me", nil).body["id"].(float64))
	return s, admin, aid, bob, bid
}

func TestAvatarLifecycle(t *testing.T) {
	s, c, uid, _, _ := avatarStack(t, stackOpts{})

	// The type comes from the bytes: a PNG labelled image/gif is fine.
	r := c.upload("image", "image/gif", pngOf(t, testImage(300, 200)))
	if r.status != 201 {
		t.Fatalf("upload: %d %s", r.status, r.raw)
	}
	img := r.body
	id := idPath(img["id"])
	urls, _ := img["urls"].(map[string]any)
	if keys(img) != "created_at,crop,height,id,is_active,updated_at,urls,width" || img["width"] != 300.0 || img["height"] != 200.0 ||
		img["crop"] != nil || img["is_active"] != false || keys(urls) != "master" {
		t.Fatalf("uploaded: %v", img)
	}
	a := s.expectAudit("uploadAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid))
	if a.Details["change"] != "uploaded" || a.Details["image_id"] != img["id"] || a.Details["pruned"] != nil {
		t.Fatalf("upload audit details: %v", a.Details)
	}
	var stored int
	if err := s.st.R.QueryRow(`SELECT count(*) FROM user_images WHERE id = ? AND original_filename = '' AND storage_version = 2 AND file_path = ?`,
		id, strconv.FormatInt(uid, 10)+"/"+id).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("stored row: %d %v", stored, err)
	}

	if me := c.must(200, "GET", "/auth/me", nil); me.body["profile_image"] != nil {
		t.Fatalf("profile_image before a crop: %v", me.body["profile_image"])
	}
	list := c.must(200, "GET", "/auth/me/avatars", nil)
	var items []map[string]any
	if err := json.Unmarshal(list.raw, &items); err != nil || len(items) != 1 || items[0]["id"] != img["id"] {
		t.Fatalf("list: %s", list.raw)
	}

	// The master is served; the cropped sizes don't exist yet.
	m := c.must(200, "GET", urls["master"].(string), nil)
	if m.header.Get("Content-Type") != "image/jpeg" || m.header.Get("X-Content-Type-Options") != "nosniff" ||
		m.header.Get("Cache-Control") != "private, max-age=86400" {
		t.Fatalf("master headers: %v", m.header)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(m.raw)); err != nil || cfg.Width != 300 || cfg.Height != 200 {
		t.Fatalf("master: %+v %v", cfg, err)
	}
	c.must(404, "GET", "/media/avatars/"+id+"/avatar", nil)

	if r := c.do("POST", "/auth/me/avatars/"+id+"/activate", nil); r.status != 409 || r.code() != "not_cropped" {
		t.Fatalf("activate before crop: %d %s", r.status, r.raw)
	}

	// Crop validation.
	for _, tc := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"x": -1, "y": 0, "size": 100}, "x"},
		{map[string]any{"x": 0, "y": -1, "size": 100}, "y"},
		{map[string]any{"x": 0, "y": 0, "size": 31}, "size"},
		{map[string]any{"x": 0, "y": 0, "size": 201}, "size"},
		{map[string]any{"x": 101, "y": 0, "size": 200}, "x"},
		{map[string]any{"x": 0, "y": 1, "size": 200}, "y"},
		{map[string]any{"x": 0, "y": 0}, "size"},
		{map[string]any{"y": 0, "size": 50}, "x"},
	} {
		r := c.do("PUT", "/auth/me/avatars/"+id+"/crop", tc.body)
		f, _ := r.body["error"].(map[string]any)["fields"].(map[string]any)
		if r.status != 422 || f[tc.field] == nil {
			t.Errorf("crop %v: %d %s, want 422 on %s", tc.body, r.status, r.raw, tc.field)
		}
	}
	if r := c.do("PUT", "/auth/me/avatars/"+id+"/crop", map[string]any{"x": 0, "y": 0, "size": 50, "zoom": 2}); r.status != 400 {
		t.Fatalf("unknown field: %d", r.status)
	}
	if r := c.do("PUT", "/auth/me/avatars/"+id+"/crop", map[string]any{"x": 0.5, "y": 0, "size": 50}); r.status != 400 {
		t.Fatalf("fractional x: %d", r.status)
	}
	c.must(404, "PUT", "/auth/me/avatars/99999/crop", map[string]any{"x": 0, "y": 0, "size": 50})
	if n := s.auditCount(audit.AvatarChanged); n != 1 {
		t.Fatalf("refused crops wrote audit rows: %d", n)
	}

	// The square fits exactly in the bottom-right corner.
	r = c.must(200, "PUT", "/auth/me/avatars/"+id+"/crop", map[string]any{"x": 100, "y": 0, "size": 200})
	cr, _ := r.body["crop"].(map[string]any)
	urls, _ = r.body["urls"].(map[string]any)
	if r.body["is_active"] != true || cr["x"] != 100.0 || cr["y"] != 0.0 || cr["size"] != 200.0 ||
		keys(urls) != "avatar,master,preview,thumbnail" {
		t.Fatalf("cropped: %v", r.body)
	}
	a = s.expectAudit("cropAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid))
	if a.Details["change"] != "cropped" || a.Details["image_id"] != img["id"] {
		t.Fatalf("crop audit: %v", a.Details)
	}
	for v, size := range map[string]int{"avatar": 120, "thumbnail": 200, "preview": 420} {
		got := c.must(200, "GET", urls[v].(string), nil)
		cfg, _, err := image.DecodeConfig(bytes.NewReader(got.raw))
		if err != nil || cfg.Width != size || cfg.Height != size || got.header.Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %+v %v %s", v, cfg, err, got.header.Get("Content-Type"))
		}
	}

	// Me.profile_image is the active image.
	me := c.must(200, "GET", "/auth/me", nil)
	pi, _ := me.body["profile_image"].(map[string]any)
	if pi == nil || pi["id"] != img["id"] || keys(pi) != "created_at,crop,height,id,is_active,updated_at,urls,width" ||
		keys(pi["urls"].(map[string]any)) != "avatar,master,preview,thumbnail" {
		t.Fatalf("profile_image: %v", me.body["profile_image"])
	}
	if !strings.HasPrefix(pi["urls"].(map[string]any)["avatar"].(string), "/media/avatars/"+id+"/avatar?v=") {
		t.Fatalf("avatar URL: %v", pi["urls"])
	}

	// A second image, cropped, takes over; activating the first swaps back.
	second := c.mustUpload(jpegOf(t, testImage(64, 64)))
	sid := idPath(second["id"])
	c.must(200, "PUT", "/auth/me/avatars/"+sid+"/crop", map[string]any{"x": 0, "y": 0, "size": 64})
	if pi := c.must(200, "GET", "/auth/me", nil).body["profile_image"].(map[string]any); pi["id"] != second["id"] {
		t.Fatalf("active after second crop: %v", pi["id"])
	}
	r = c.must(200, "POST", "/auth/me/avatars/"+id+"/activate", nil)
	if r.body["is_active"] != true || r.body["id"] != img["id"] {
		t.Fatalf("activate: %v", r.body)
	}
	a = s.expectAudit("activateAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid))
	if a.Details["change"] != "activated" || a.Details["image_id"] != img["id"] {
		t.Fatalf("activate audit: %v", a.Details)
	}
	list = c.must(200, "GET", "/auth/me/avatars", nil)
	items = nil
	_ = json.Unmarshal(list.raw, &items)
	if len(items) != 2 || items[0]["id"] != second["id"] || items[0]["is_active"] != false || items[1]["is_active"] != true {
		t.Fatalf("list after swap: %s", list.raw)
	}
	c.must(404, "POST", "/auth/me/avatars/99999/activate", nil)

	// Deleting the active image leaves no avatar and no files.
	dir := filepath.Join(s.avatarCfg.Dir, strconv.FormatInt(uid, 10), id)
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	c.must(204, "DELETE", "/auth/me/avatars/"+id, nil)
	a = s.expectAudit("deleteAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid))
	if a.Details["change"] != "deleted" || a.Details["image_id"] != img["id"] {
		t.Fatalf("delete audit: %v", a.Details)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("image folder after delete: %v", err)
	}
	if me := c.must(200, "GET", "/auth/me", nil); me.body["profile_image"] != nil {
		t.Fatalf("profile_image after deleting it: %v", me.body["profile_image"])
	}
	c.must(404, "DELETE", "/auth/me/avatars/"+id, nil)
	c.must(404, "GET", "/media/avatars/"+id+"/master", nil)
	c.must(404, "DELETE", "/auth/me/avatars/abc", nil)
}

func TestAvatarVisibility(t *testing.T) {
	s, admin, _, bob, bid := avatarStack(t, stackOpts{})
	inactive := bob.mustUpload(pngOf(t, testImage(64, 64)))
	active := bob.mustUpload(pngOf(t, testImage(64, 64)))
	in, ac := idPath(inactive["id"]), idPath(active["id"])
	bob.must(200, "PUT", "/auth/me/avatars/"+ac+"/crop", map[string]any{"x": 0, "y": 0, "size": 64})

	// Signed in only.
	anon := s.client()
	for _, p := range []string{"/media/avatars/" + ac + "/avatar", "/media/avatars/" + in + "/master", "/media/avatars/1/x"} {
		anon.must(401, "GET", p, nil)
	}
	anon.must(401, "GET", "/auth/me/avatars", nil)
	if r := anon.upload("image", "image/png", pngOf(t, testImage(64, 64))); r.status != 401 {
		t.Fatalf("anonymous upload: %d", r.status)
	}
	anon.must(401, "PUT", "/auth/me/avatars/"+ac+"/crop", map[string]any{"x": 0, "y": 0, "size": 64})
	anon.must(401, "POST", "/auth/me/avatars/"+ac+"/activate", nil)
	anon.must(401, "DELETE", "/auth/me/avatars/"+ac, nil)

	// Others see the cropped sizes of the active image only; the master
	// (the whole uploaded photo) is the owner's.
	for _, v := range []string{"avatar", "thumbnail", "preview", "master"} {
		bob.must(200, "GET", "/media/avatars/"+ac+"/"+v, nil)
		want := 200
		if v == "master" {
			want = 404
		}
		admin.must(want, "GET", "/media/avatars/"+ac+"/"+v, nil)
	}
	admin.must(404, "GET", "/media/avatars/"+in+"/master", nil)
	bob.must(200, "GET", "/media/avatars/"+in+"/master", nil)
	for _, p := range []string{"/media/avatars/" + ac + "/original", "/media/avatars/" + ac + "/master.jpg",
		"/media/avatars/99999/avatar", "/media/avatars/0/avatar", "/media/avatars/-1/avatar", "/media/avatars/x/avatar"} {
		bob.must(404, "GET", p, nil)
	}

	// Another user's IDs don't exist for the /auth/me routes.
	admin.must(404, "PUT", "/auth/me/avatars/"+ac+"/crop", map[string]any{"x": 0, "y": 0, "size": 64})
	admin.must(404, "POST", "/auth/me/avatars/"+in+"/activate", nil)
	admin.must(404, "DELETE", "/auth/me/avatars/"+ac, nil)
	var items []map[string]any
	if err := json.Unmarshal(admin.must(200, "GET", "/auth/me/avatars", nil).raw, &items); err != nil || len(items) != 0 {
		t.Fatalf("admin's list: %v %v", items, err)
	}
	if n := s.auditCount(audit.AvatarChanged); n != 3 {
		t.Fatalf("%d audit rows, want 3 (bob's two uploads and a crop)", n)
	}

	// Once bob switches, the old image is private again.
	bob.must(200, "PUT", "/auth/me/avatars/"+in+"/crop", map[string]any{"x": 0, "y": 0, "size": 32})
	admin.must(404, "GET", "/media/avatars/"+ac+"/avatar", nil)
	admin.must(200, "GET", "/media/avatars/"+in+"/avatar", nil)
	_ = bid
}

func TestAvatarImageHeaders(t *testing.T) {
	s, c, _, _, _ := avatarStack(t, stackOpts{})
	// A transparent PNG keeps its format.
	m := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	img := c.mustUpload(pngOf(t, m))
	id := idPath(img["id"])
	r := c.must(200, "GET", "/media/avatars/"+id+"/master", nil)
	hd := r.header
	if hd.Get("Content-Type") != "image/png" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		hd.Get("Cache-Control") != "private, max-age=86400" || hd.Get("Content-Disposition") != "" {
		t.Fatalf("headers: %v", hd)
	}
	if !bytes.HasPrefix(r.raw, []byte("\x89PNG")) {
		t.Fatal("not a PNG")
	}
	// The page CSP lets same-origin <img> load these URLs, and the
	// resource policy allows same-origin use.
	page := c.must(200, "GET", "/auth/me", nil).header.Get("Content-Security-Policy")
	if !strings.Contains(page, "img-src 'self'") || hd.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("page CSP %q, CORP %q", page, hd.Get("Cross-Origin-Resource-Policy"))
	}
	_ = s
}

func TestAvatarUploadRejects(t *testing.T) {
	s, c, _, _, _ := avatarStack(t, stackOpts{avatarMaxBytes: 8 << 10})
	noise := image.NewRGBA(image.Rect(0, 0, 128, 128))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range noise.Pix {
		noise.Pix[i] = byte(rng.Uint32())
	}
	big := pngOf(t, noise)
	if len(big) <= 8<<10 {
		t.Fatalf("fixture is only %d bytes", len(big))
	}
	huge := bytes.Repeat([]byte{0}, 200<<10)

	for _, tc := range []struct {
		name, field, ctype string
		data               []byte
		status             int
		code               string
	}{
		{"text labelled jpeg", "image", "image/jpeg", []byte("hello, this is not an image"), 400, "unsupported_image"},
		{"gif", "image", "image/gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), 400, "unsupported_image"},
		{"too small", "image", "image/png", pngOf(t, testImage(16, 16)), 400, "unsupported_image"},
		{"over the cap", "image", "image/png", big, 400, "image_too_large"},
		{"far over the cap", "image", "image/png", huge, 400, "image_too_large"},
		{"too wide", "image", "image/png", pngOf(t, image.NewGray(image.Rect(0, 0, 8001, 32))), 400, "image_dimensions_too_large"},
		{"wrong field", "file", "image/png", pngOf(t, testImage(64, 64)), 400, "invalid_request"},
	} {
		r := c.upload(tc.field, tc.ctype, tc.data)
		if r.status != tc.status || r.code() != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, r.status, r.raw, tc.status, tc.code)
		}
	}
	if r := c.do("POST", "/auth/me/avatars", map[string]any{"image": "x"}); r.status != 400 || r.code() != "invalid_request" {
		t.Errorf("JSON body: %d %s", r.status, r.raw)
	}
	if n := s.auditCount(audit.AvatarChanged); n != 0 {
		t.Fatalf("refused uploads wrote %d audit rows", n)
	}
	var rows int
	_ = s.st.R.QueryRow(`SELECT count(*) FROM user_images`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("%d rows after refused uploads", rows)
	}
	// Just under the cap is fine.
	c.mustUpload(pngOf(t, testImage(64, 64)))
}

func TestAvatarPruning(t *testing.T) {
	s, c, uid, _, _ := avatarStack(t, stackOpts{})
	data := pngOf(t, testImage(40, 40))
	var ids []string
	for range 20 {
		ids = append(ids, idPath(c.mustUpload(data)["id"]))
	}
	// The oldest is the active one, so it survives.
	c.must(200, "PUT", "/auth/me/avatars/"+ids[0]+"/crop", map[string]any{"x": 0, "y": 0, "size": 40})
	if a := s.expectAudit("uploadAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid)); a.Details["pruned"] != nil {
		t.Fatalf("pruned at 20: %v", a.Details)
	}
	newest := c.mustUpload(data)
	a := s.expectAudit("uploadAvatar", audit.AvatarChanged, uid, audit.UserTarget(uid))
	pruned, _ := a.Details["pruned"].([]any)
	if len(pruned) != 1 || idPath(pruned[0]) != ids[1] || a.Details["image_id"] != newest["id"] {
		t.Fatalf("audit after the 21st upload: %v, want %s pruned", a.Details, ids[1])
	}
	var items []map[string]any
	_ = json.Unmarshal(c.must(200, "GET", "/auth/me/avatars", nil).raw, &items)
	if len(items) != 20 || items[0]["id"] != newest["id"] || idPath(items[19]["id"]) != ids[0] {
		t.Fatalf("%d images after pruning", len(items))
	}
	if _, err := os.Stat(filepath.Join(s.avatarCfg.Dir, strconv.FormatInt(uid, 10), ids[1])); !os.IsNotExist(err) {
		t.Fatalf("pruned folder: %v", err)
	}
	c.must(404, "GET", "/media/avatars/"+ids[1]+"/master", nil)
}

// The Python version's images show up once imported.
func TestImportedAvatarIsServed(t *testing.T) {
	s, c, uid, _, _ := avatarStack(t, stackOpts{})
	if err := os.MkdirAll(filepath.Join(s.avatarCfg.LegacyDir, "profile_images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.avatarCfg.LegacyDir, "profile_images", "a.png"), pngOf(t, testImage(80, 60)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.W.Exec(`INSERT INTO user_images (id, user_id, file_path, original_filename, mime_type, is_active, created_at, updated_at)
		VALUES (50, ?, 'profile_images/a.png', 'a.png', 'image/png', 1, '2025-01-01 00:00:00', '2025-01-01 00:00:00')`, uid); err != nil {
		t.Fatal(err)
	}
	if me := c.must(200, "GET", "/auth/me", nil); me.body["profile_image"] != nil {
		t.Fatalf("legacy row shown before import: %v", me.body["profile_image"])
	}
	c.must(404, "GET", "/media/avatars/50/master", nil)
	c.must(404, "DELETE", "/auth/me/avatars/50", nil)
	if err := s.avatars.ImportLegacy(t.Context()); err != nil {
		t.Fatal(err)
	}
	pi, _ := c.must(200, "GET", "/auth/me", nil).body["profile_image"].(map[string]any)
	crop, _ := pi["crop"].(map[string]any)
	if pi["id"] != 50.0 || crop["x"] != 10.0 || crop["size"] != 60.0 || pi["is_active"] != true {
		t.Fatalf("imported profile_image: %v", pi)
	}
	c.must(200, "GET", pi["urls"].(map[string]any)["avatar"].(string), nil)
}

// The login response's user is a Me, so it carries the active avatar too.
func TestLoginReturnsProfileImage(t *testing.T) {
	_, _, _, bob, _ := avatarStack(t, stackOpts{})
	id := idPath(bob.mustUpload(pngOf(t, testImage(100, 100)))["id"])
	bob.must(200, "PUT", "/auth/me/avatars/"+id+"/crop", map[string]any{"x": 0, "y": 0, "size": 100})
	r := bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	pi, _ := r.body["user"].(map[string]any)["profile_image"].(map[string]any)
	if pi == nil || idPath(pi["id"]) != id || pi["is_active"] != true {
		t.Fatalf("login user.profile_image: %s", r.raw)
	}
}
