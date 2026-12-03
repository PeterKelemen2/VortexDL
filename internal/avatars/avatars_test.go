package avatars

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/media"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

var (
	red   = color.RGBA{255, 0, 0, 255}
	green = color.RGBA{0, 255, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	white = color.RGBA{255, 255, 255, 255}
)

// quadrants returns a w×h image with red, green, blue and white quarters,
// top-left, top-right, bottom-left and bottom-right.
func quadrants(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, image.Rect(0, 0, w/2, h/2), image.NewUniform(red), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(w/2, 0, w, h/2), image.NewUniform(green), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(0, h/2, w/2, h), image.NewUniform(blue), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(w/2, h/2, w, h), image.NewUniform(white), image.Point{}, draw.Src)
	return m
}

func pngBytes(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type env struct {
	t   *testing.T
	svc *Service
	st  *store.Store
	cfg config.Avatars
	// outside is a folder next to LegacyDir that the import must not read.
	outside string
}

const legacyTS = "2025-03-04 05:06:07.000000"

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username, hashed_password, role_id, created_at, updated_at, is_verified, totp_enabled)
		VALUES (1, 'ann', 'x', 1, ?, ?, 1, 0), (2, 'bob', 'x', 2, ?, ?, 1, 0)`, legacyTS, legacyTS, legacyTS, legacyTS); err != nil {
		t.Fatal(err)
	}
	cfg := config.Avatars{Dir: filepath.Join(dir, "avatars"), MaxBytes: 1 << 20, LegacyDir: filepath.Join(dir, "uploads")}
	e := &env{t: t, svc: New(cfg, st, nil), st: st, cfg: cfg, outside: filepath.Join(dir, "outside")}
	for _, d := range []string{cfg.LegacyDir, e.outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// legacyFile writes an original under LegacyDir.
func (e *env) legacyFile(rel string, data []byte) {
	e.t.Helper()
	p := filepath.Join(e.cfg.LegacyDir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// legacyRow inserts a Python-era row. A nil crop leaves the columns NULL.
func (e *env) legacyRow(id, user int64, filePath string, active bool, crop *[3]float64) {
	e.t.Helper()
	var cx, cy, cs any
	if crop != nil {
		cx, cy, cs = crop[0], crop[1], crop[2]
	}
	if _, err := e.st.W.Exec(`INSERT INTO user_images
		(id, user_id, file_path, original_filename, mime_type, original_width, original_height,
		 crop_x, crop_y, crop_size, is_active, created_at, updated_at)
		VALUES (?, ?, ?, 'holiday.jpg', 'image/jpeg', 1, 1, ?, ?, ?, ?, ?, ?)`,
		id, user, filePath, cx, cy, cs, active, legacyTS, legacyTS); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) row(id int64) (store.Image, bool) {
	e.t.Helper()
	var im store.Image
	err := e.st.R.QueryRow(`SELECT id, user_id, file_path, mime_type, original_width, original_height,
		crop_x, crop_y, crop_size, is_active, storage_version, created_at, updated_at FROM user_images WHERE id = ?`, id).
		Scan(&im.ID, &im.UserID, &im.FilePath, &im.MimeType, &im.Width, &im.Height, &im.CropX, &im.CropY, &im.CropSize,
			&im.Active, &im.StorageVersion, &im.CreatedAt, &im.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Image{}, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return im, true
}

// files lists the names in an image's folder.
func (e *env) files(user, id int64) []string {
	e.t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.cfg.Dir, store.ImageDir(user, id)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, en := range ents {
		out = append(out, en.Name())
	}
	return out
}

// snapshot hashes every file below dir, so tests can show it is unchanged.
func snapshot(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = sha256.Sum256(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decodeFile(t *testing.T, p string) image.Image {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, _, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func near(c color.Color, want color.RGBA) bool {
	r, g, b, _ := c.RGBA()
	d := func(a uint32, w uint8) bool { x := int(a>>8) - int(w); return x > -40 && x < 40 }
	return d(r, want.R) && d(g, want.G) && d(b, want.B)
}

func crop(x, y, s float64) *[3]float64 { return &[3]float64{x, y, s} }

func TestImportLegacy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// 200×100: red, green on top; blue, white below.
	jpg := jpegBytes(t, quadrants(200, 100))
	e.legacyFile("profile_images/2/a.jpg", jpg)
	e.legacyFile("profile_images/2/b.png", pngBytes(t, quadrants(200, 100)))
	e.legacyFile("profile_images/2/c.jpg", jpg)
	e.legacyFile("profile_images/1/d.jpg", jpg)
	e.legacyFile("profile_images/1/text.jpg", []byte("not an image at all"))
	if err := os.WriteFile(filepath.Join(e.outside, "secret.png"), pngBytes(t, quadrants(64, 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(e.outside, "secret.png"), filepath.Join(e.cfg.LegacyDir, "profile_images", "link.png")); err != nil {
		t.Fatal(err)
	}

	e.legacyRow(10, 2, "profile_images/2/a.jpg", false, crop(10.9, 5.7, 40.99))     // crop reused, truncated
	e.legacyRow(11, 2, "profile_images/2/b.png", true, crop(180.2, -3, 80))         // clamped into the master
	e.legacyRow(12, 1, "profile_images/1/d.jpg", true, nil)                         // centred square
	e.legacyRow(13, 2, "profile_images/2/c.jpg", false, crop(0, 0, 20))             // too small: no crop
	e.legacyRow(14, 1, "profile_images/1/gone.jpg", false, nil)                     // missing
	e.legacyRow(15, 1, "profile_images/1/text.jpg", false, nil)                     // not an image
	e.legacyRow(16, 2, "../outside/secret.png", false, nil)                         // leaves the folder
	e.legacyRow(17, 2, filepath.Join(e.outside, "secret.png"), false, nil)          // absolute
	e.legacyRow(18, 2, "profile_images/link.png", false, nil)                       // symlink out of the folder
	e.legacyRow(19, 1, "profile_images/1/../../profile_images/1/d.jpg", false, nil) // stays inside: fine

	before := snapshot(t, e.cfg.LegacyDir)
	outsideBefore := snapshot(t, e.outside)

	if err := e.svc.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}

	type want struct {
		crop  *media.Crop
		files []string
	}
	all := []string{"avatar.jpg", "master.jpg", "preview.jpg", "thumbnail.jpg"}
	for id, w := range map[int64]want{
		10: {&media.Crop{X: 10, Y: 5, Size: 40}, all},
		11: {&media.Crop{X: 120, Y: 0, Size: 80}, all},
		12: {&media.Crop{X: 50, Y: 0, Size: 100}, all},
		13: {nil, []string{"master.jpg"}},
		19: {nil, []string{"master.jpg"}},
	} {
		r, ok := e.row(id)
		if !ok {
			t.Errorf("row %d was removed", id)
			continue
		}
		// file_path keeps pointing at the Python original (rollback).
		if r.StorageVersion != store.ImageV2 || !strings.HasPrefix(r.FilePath, "profile_images/") || r.MimeType != "image/jpeg" ||
			r.Width.Int64 != 200 || r.Height.Int64 != 100 || r.CreatedAt.Format(time.DateTime) != "2025-03-04 05:06:07" {
			t.Errorf("row %d = %+v", id, r)
		}
		got := fromRow(r).Crop
		if (got == nil) != (w.crop == nil) || got != nil && *got != *w.crop {
			t.Errorf("row %d crop = %v, want %v", id, got, w.crop)
		}
		if f := e.files(r.UserID, id); !equal(f, w.files) {
			t.Errorf("row %d files = %v, want %v", id, f, w.files)
		}
	}
	if r, _ := e.row(11); !r.Active {
		t.Error("the active flag was lost")
	}
	// Rows without a usable original are never deleted (a wrongly mounted
	// folder must not cost users their photos): they stay legacy rows,
	// retried at the next start, with no files.
	for _, id := range []int64{14, 15, 16, 17, 18} {
		if r, ok := e.row(id); !ok || r.StorageVersion != store.ImageLegacy {
			t.Errorf("row %d: %+v, %v; want it kept as a legacy row", id, r, ok)
		}
		if f := e.files(2, id); f != nil {
			t.Errorf("row %d has files %v", id, f)
		}
	}

	// Row 10's crop starts in the red quarter; row 11's covers green and white.
	if m := decodeFile(t, filepath.Join(e.cfg.Dir, "2", "10", "avatar.jpg")); !near(m.At(60, 60), red) || m.Bounds().Dx() != 120 {
		t.Errorf("row 10 avatar: %v at the centre, %v", m.At(60, 60), m.Bounds())
	}
	if m := decodeFile(t, filepath.Join(e.cfg.Dir, "2", "11", "preview.jpg")); !near(m.At(10, 10), green) || !near(m.At(10, 400), white) {
		t.Errorf("row 11 preview: %v top, %v bottom", m.At(10, 10), m.At(10, 400))
	}

	// The originals and the outside folder are untouched.
	if after := snapshot(t, e.cfg.LegacyDir); !equalSnap(before, after) {
		t.Error("the legacy folder changed")
	}
	if after := snapshot(t, e.outside); !equalSnap(outsideBefore, after) {
		t.Error("the outside folder changed")
	}

	// A second run changes nothing.
	state := snapshot(t, e.cfg.Dir)
	r10, _ := e.row(10)
	if err := e.svc.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if !equalSnap(state, snapshot(t, e.cfg.Dir)) {
		t.Error("the second run rewrote files")
	}
	if again, _ := e.row(10); again.UpdatedAt != r10.UpdatedAt {
		t.Error("the second run rewrote a row")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalSnap(a, b map[string][32]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A run that stopped after writing files but before updating the row is
// redone; leftovers of it don't survive.
func TestImportLegacyRedoesInterruptedRow(t *testing.T) {
	e := newEnv(t)
	e.legacyFile("p/a.png", pngBytes(t, quadrants(64, 64)))
	e.legacyRow(3, 2, "p/a.png", true, nil)
	stale := filepath.Join(e.cfg.Dir, "2", "3")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"avatar.png", ".tmp-1-2", "master.jpg"} {
		if err := os.WriteFile(filepath.Join(stale, n), []byte("half"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.ImportLegacy(context.Background()); err != nil {
		t.Fatal(err)
	}
	r, ok := e.row(3)
	if !ok || r.StorageVersion != store.ImageV2 {
		t.Fatalf("row = %+v, %v", r, ok)
	}
	if f := e.files(2, 3); !equal(f, []string{"avatar.jpg", "master.jpg", "preview.jpg", "thumbnail.jpg"}) {
		t.Fatalf("files = %v", f)
	}
}

func TestImportLegacyKeepsRowsWithoutFolder(t *testing.T) {
	e := newEnv(t)
	if err := os.RemoveAll(e.cfg.LegacyDir); err != nil {
		t.Fatal(err)
	}
	e.legacyRow(3, 2, "p/a.png", true, nil)
	if err := e.svc.ImportLegacy(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r, ok := e.row(3); !ok || r.StorageVersion != store.ImageLegacy {
		t.Fatalf("row = %+v, %v; want it kept for a later start", r, ok)
	}
}

func TestImportLegacyStopsOnCancel(t *testing.T) {
	e := newEnv(t)
	e.legacyFile("p/a.png", pngBytes(t, quadrants(64, 64)))
	e.legacyRow(3, 2, "p/a.png", true, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.svc.ImportLegacy(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if r, ok := e.row(3); !ok || r.StorageVersion != store.ImageLegacy {
		t.Fatalf("row = %+v, %v; want it untouched", r, ok)
	}
}

func TestLegacyCrop(t *testing.T) {
	row := func(x, y, s float64) store.Image {
		var im store.Image
		im.CropX.Float64, im.CropX.Valid = x, true
		im.CropY.Float64, im.CropY.Valid = y, true
		im.CropSize.Float64, im.CropSize.Valid = s, true
		return im
	}
	nan := func() float64 { var z float64; return z / z }()
	for _, c := range []struct {
		row  store.Image
		want *media.Crop
	}{
		{row(1.9, 2.9, 50.9), &media.Crop{X: 1, Y: 2, Size: 50}},
		{row(-5, 90, 50), &media.Crop{X: 0, Y: 50, Size: 50}},
		{row(0, 0, 500), &media.Crop{X: 0, Y: 0, Size: 100}},
		{row(0, 0, 31.99), nil},
		{row(nan, 0, 50), nil},
		{row(0, 0, 1e300), nil},
		{store.Image{}, nil},
	} {
		got := legacyCrop(c.row, 200, 100)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("legacyCrop(%v, %v, %v) = %v, want %v", c.row.CropX, c.row.CropY, c.row.CropSize, got, c.want)
		}
	}
}

// An upload whose commit fails leaves no files behind.
func TestUploadFailureRemovesFiles(t *testing.T) {
	e := newEnv(t)
	// User 99 doesn't exist, so the insert fails on the foreign key.
	_, err := e.svc.Upload(context.Background(), audit.System, 99, bytes.NewReader(pngBytes(t, quadrants(64, 64))))
	if err == nil {
		t.Fatal("upload for a missing user succeeded")
	}
	left := snapshot(t, e.cfg.Dir)
	if len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

// Parallel changes of one user's images keep one active image, and every
// row has its folder and nothing else.
func TestConcurrentChanges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	data := pngBytes(t, quadrants(64, 64))
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 8 {
		wg.Go(func() {
			for j := range 4 {
				im, err := e.svc.Upload(ctx, audit.System, 2, bytes.NewReader(data))
				if err != nil {
					errs <- err
					return
				}
				switch (i + j) % 3 {
				case 0:
					_, err = e.svc.Crop(ctx, audit.System, 2, im.ID, media.Crop{X: j, Y: 0, Size: 40})
				case 1:
					err = e.svc.Delete(ctx, audit.System, 2, im.ID)
				}
				if err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	list, err := e.svc.List(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	want := map[string]bool{}
	for _, im := range list {
		if im.Active {
			active++
		}
		want[strconv.FormatInt(im.ID, 10)] = true
		if f := e.files(2, im.ID); len(f) != 1 && len(f) != 4 {
			t.Errorf("image %d files: %v", im.ID, f)
		}
	}
	if active != 1 || len(list) > MaxImagesPerUser {
		t.Fatalf("%d active of %d images", active, len(list))
	}
	ents, _ := os.ReadDir(filepath.Join(e.cfg.Dir, "2"))
	for _, en := range ents {
		if !want[en.Name()] {
			t.Errorf("stray entry %s", en.Name())
		}
	}
}

// A PNG master's variants are JPEG for an opaque crop and PNG otherwise;
// re-cropping replaces the old format's files.
func TestRecropSwitchesFormat(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := image.NewNRGBA(image.Rect(0, 0, 128, 64))
	draw.Draw(m, image.Rect(0, 0, 64, 64), image.NewUniform(red), image.Point{}, draw.Src)
	im, err := e.svc.Upload(ctx, audit.System, 2, bytes.NewReader(pngBytes(t, m)))
	if err != nil {
		t.Fatal(err)
	}
	all := func(ext string) []string {
		return []string{"avatar" + ext, "master.png", "preview" + ext, "thumbnail" + ext}
	}
	for _, tc := range []struct {
		x    int
		ext  string
		mime string
	}{{0, ".jpg", "image/jpeg"}, {64, ".png", "image/png"}, {0, ".jpg", "image/jpeg"}} {
		if _, err := e.svc.Crop(ctx, audit.System, 2, im.ID, media.Crop{X: tc.x, Y: 0, Size: 64}); err != nil {
			t.Fatal(err)
		}
		if f := e.files(2, im.ID); !equal(f, all(tc.ext)) {
			t.Fatalf("crop at %d: files %v", tc.x, f)
		}
		f, err := e.svc.Open(ctx, 1, im.ID, media.VariantThumbnail)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if f.ContentType != tc.mime {
			t.Fatalf("crop at %d: served as %s", tc.x, f.ContentType)
		}
	}
	if f, err := e.svc.Open(ctx, 2, im.ID, media.VariantMaster); err != nil || f.ContentType != "image/png" { // the owner
		t.Fatalf("master: %v %v", f, err)
	} else {
		f.Close()
	}
}

// Startup removes what a crash left behind (temp files in the user folder
// and in image folders, and image folders whose row was never committed),
// but nothing fresh, which an upload running at the same time may still use.
func TestImportRemovesStaleLeftovers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	im, err := e.svc.Upload(ctx, audit.System, 2, bytes.NewReader(pngBytes(t, quadrants(64, 64))))
	if err != nil {
		t.Fatal(err)
	}
	userDir := filepath.Join(e.cfg.Dir, "2")
	imageDir := filepath.Join(userDir, strconv.FormatInt(im.ID, 10))
	orphanOld, orphanNew := filepath.Join(userDir, "900"), filepath.Join(userDir, "901")
	for _, d := range []string{orphanOld, orphanNew} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) string {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	staleUser, freshUser := write(filepath.Join(userDir, ".tmp-a")), write(filepath.Join(userDir, ".tmp-b"))
	staleImage := write(filepath.Join(imageDir, ".tmp-c"))
	old := time.Now().Add(-2 * staleTemp)
	for _, p := range []string{staleUser, staleImage, orphanOld, imageDir} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{staleUser, staleImage, orphanOld} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s kept: %v", p, err)
		}
	}
	for _, p := range []string{freshUser, orphanNew, filepath.Join(imageDir, "master.jpg")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
}
