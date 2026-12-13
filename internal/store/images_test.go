package store_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/store/storetest"
)

// The Python backend didn't enforce one active image per user. Migration
// 00006 keeps the newest active row and adds the unique index.
func TestMigrationKeepsNewestActiveImage(t *testing.T) {
	ctx := context.Background()
	path := storetest.NewLegacyDB(t, store.LegacyAlembicHead)
	db, err := sql.Open(store.DriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	const ts = "2026-01-05 10:00:00.000000"
	for _, row := range []struct {
		id, user int
		active   bool
	}{{1, 2, true}, {2, 2, true}, {3, 2, false}, {4, 1, true}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO user_images
			(id, user_id, file_path, original_filename, mime_type, is_active, created_at, updated_at)
			VALUES (?, ?, 'profile_images/x.jpg', 'x.jpg', 'image/jpeg', ?, ?, ?)`, row.id, row.user, row.active, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st := open(t, path)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		query string
		want  int
	}{
		{`SELECT count(*) FROM user_images WHERE is_active = 1 AND user_id = 2`, 1},
		{`SELECT count(*) FROM user_images WHERE is_active = 1 AND user_id = 2 AND id = 2`, 1},
		{`SELECT count(*) FROM user_images WHERE is_active = 1 AND user_id = 1 AND id = 4`, 1},
		{`SELECT count(*) FROM user_images`, 4},
		{`SELECT count(*) FROM user_images WHERE storage_version = 1`, 4},
	} {
		if got := count(t, st, c.query); got != c.want {
			t.Errorf("%s = %d, want %d", c.query, got, c.want)
		}
	}
	// The index now refuses a second active image.
	if _, err := st.W.ExecContext(ctx, `UPDATE user_images SET is_active = 1 WHERE id = 1`); !store.IsUniqueViolation(err) {
		t.Fatalf("second active image: err = %v, want a unique violation", err)
	}
}

func TestImageQueries(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "img.db"))
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := store.NewTime(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	if _, err := st.W.ExecContext(ctx, `INSERT INTO users (id, username, hashed_password, role_id, created_at, updated_at, is_verified, totp_enabled)
		VALUES (7, 'u', 'x', 2, ?, ?, 1, 0), (8, 'v', 'x', 2, ?, ?, 1, 0)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	insert := func(user int64, at time.Duration) int64 {
		t.Helper()
		id, err := store.InsertImage(ctx, st.W, store.NewImage{UserID: user, MimeType: "image/png", Width: 100, Height: 50,
			Now: store.NewTime(now.Add(at))})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b, other := insert(7, 0), insert(7, time.Second), insert(8, 0)

	im, err := store.GetUserImage(ctx, st.R, a, 7)
	if err != nil || im.FilePath != store.ImageDir(7, a) || im.StorageVersion != store.ImageV2 || im.Active || im.HasCrop() ||
		im.Width.Int64 != 100 || im.Height.Int64 != 50 || !im.CreatedAt.Equal(now.Time) {
		t.Fatalf("GetUserImage = %+v, %v", im, err)
	}
	if _, err := store.GetUserImage(ctx, st.R, other, 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another user's image: %v, want ErrNotFound", err)
	}
	list, err := store.ListUserImages(ctx, st.R, 7)
	if err != nil || len(list) != 2 || list[0].ID != b || list[1].ID != a {
		t.Fatalf("ListUserImages = %+v, %v; want newest first", list, err)
	}

	if err := store.SetImageCrop(ctx, st.W, 7, a, store.ImageCrop{X: 1, Y: 2, Size: 40}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetImageCrop(ctx, st.W, 7, other, store.ImageCrop{X: 0, Y: 0, Size: 40}, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("crop of another user's image: %v", err)
	}
	act, err := store.ActiveImage(ctx, st.R, 7)
	if err != nil || act.ID != a || act.CropX.Float64 != 1 || act.CropY.Float64 != 2 || act.CropSize.Float64 != 40 {
		t.Fatalf("ActiveImage = %+v, %v", act, err)
	}
	// Activating b switches a off (the unique index would refuse otherwise).
	if err := store.ActivateImage(ctx, st.W, 7, b, now); err != nil {
		t.Fatal(err)
	}
	if act, _ := store.ActiveImage(ctx, st.R, 7); act.ID != b {
		t.Fatalf("active after switch: %d, want %d", act.ID, b)
	}

	// Pruning keeps the active image and the newest ones.
	var ids []int64
	for i := range 4 {
		ids = append(ids, insert(7, time.Duration(10+i)*time.Second))
	}
	pruned, err := store.PruneUserImages(ctx, st.W, 7, 3)
	if err != nil {
		t.Fatal(err)
	}
	// 6 images, keep 3: a (oldest inactive), ids[0] and ids[1] go; b is active.
	if len(pruned) != 3 || pruned[0] != a || pruned[1] != ids[0] || pruned[2] != ids[1] {
		t.Fatalf("pruned %v, want [%d %d %d]", pruned, a, ids[0], ids[1])
	}
	if n := count(t, st, `SELECT count(*) FROM user_images WHERE user_id = 7`); n != 3 {
		t.Fatalf("%d images left, want 3", n)
	}
	if _, err := store.DeleteUserImage(ctx, st.W, other, 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleting another user's image: %v", err)
	}
	if _, err := store.DeleteUserImage(ctx, st.W, b, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActiveImage(ctx, st.R, 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("active after deleting it: %v", err)
	}
}

func TestConvertLegacyImage(t *testing.T) {
	ctx := context.Background()
	st := open(t, storetest.NewLegacyDB(t, store.LegacyAlembicHead))
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const ts = "2025-06-01 08:00:00.000000"
	if _, err := st.W.ExecContext(ctx, `INSERT INTO user_images
		(id, user_id, file_path, original_filename, mime_type, crop_x, crop_y, crop_size, is_active, created_at, updated_at)
		VALUES (5, 2, 'profile_images/2/a.webp', 'me.webp', 'image/webp', 1.5, 2.5, 99.9, 1, ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetImage(ctx, st.R, 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a legacy row is visible as a Go image: %v", err)
	}
	legacy, err := store.LegacyImages(ctx, st.R)
	if err != nil || len(legacy) != 1 || legacy[0].FilePath != "profile_images/2/a.webp" || legacy[0].CropSize.Float64 != 99.9 {
		t.Fatalf("LegacyImages = %+v, %v", legacy, err)
	}
	now := store.NewTime(time.Now())
	imp := store.ImportedImage{MimeType: "image/jpeg", Width: 300, Height: 200, Crop: &store.ImageCrop{X: 1, Y: 2, Size: 99}, Now: now}
	if err := store.ConvertLegacyImage(ctx, st.W, 5, imp); err != nil {
		t.Fatal(err)
	}
	if err := store.ConvertLegacyImage(ctx, st.W, 5, imp); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second conversion: %v, want ErrNotFound", err)
	}
	im, err := store.GetImage(ctx, st.R, 5)
	if err != nil || im.FilePath != "profile_images/2/a.webp" || im.MimeType != "image/jpeg" || !im.Active || im.CropX.Float64 != 1 ||
		im.CropSize.Float64 != 99 || im.Width.Int64 != 300 || im.CreatedAt.Format("2006-01-02") != "2025-06-01" {
		t.Fatalf("converted row = %+v, %v", im, err)
	}
}
