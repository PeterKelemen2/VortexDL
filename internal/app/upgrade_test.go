package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/store/storetest"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

// The phase 6 exit criterion, in process: a data volume left by the Python
// version goes in, the Go server starts on it (migrating it), and the
// existing users log in with their old passwords. The server is started a
// second time on the migrated volume, as after an upgrade and a restart,
// and the users (whose hashes are argon2id by then) log in again.
//
// The Docker variant of this test is in the README ("Upgrading from the
// Python version").
func TestUpgradeFromPythonVolume(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Cleanup(func() { ytdlp.SetTempRoot("") })

	// The old container's layout: /app/data/app.db, /app/uploads,
	// /app/downloads.
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dataDir, "app.db")
	// The literal revision id, as a real Python install has it, so a wrong
	// store.LegacyAlembicHead fails here.
	copyFile(t, storetest.NewLegacyDB(t, "0014_add_jobs_user_status_index"), dbPath)
	oldDownload := filepath.Join(root, "downloads", "2", "old video.mp4")
	if err := os.MkdirAll(filepath.Dir(oldDownload), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDownload, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Bob's profile photo: the original under /app/uploads and its row, with
	// a crop in the Python version's float columns.
	original := filepath.Join(root, "uploads", "profile_images", "2", "me.jpg")
	if err := os.MkdirAll(filepath.Dir(original), 0o755); err != nil {
		t.Fatal(err)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 300, 200)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, jpg.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyDB, err := sql.Open(store.DriverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO user_images (id, user_id, file_path, original_filename, mime_type,
			original_width, original_height, crop_x, crop_y, crop_size, is_active, created_at, updated_at)
		VALUES (1, 2, 'profile_images/2/me.jpg', 'me.jpg', 'image/jpeg', 300, 200, 10.7, 0, 150.2, 1,
			'2026-01-05 10:00:00.123456', '2026-01-05 10:00:00.123456')`); err != nil {
		t.Fatal(err)
	}
	legacyDB.Close()

	for run := 1; run <= 2; run++ {
		base, stop := startServer(t, map[string]string{
			"DATABASE_PATH": dbPath,
			"YTDLP_PATH":    ytdlptest.Binary(t), // no yt-dlp download in tests
			"LOG_LEVEL":     "warn",
		})
		for _, u := range []struct{ name, pw, role string }{
			{storetest.LegacyAdmin, storetest.LegacyAdminPassword, "admin"},
			{storetest.LegacyUser, storetest.LegacyUserPassword, "user"},
		} {
			c := newClient(t)
			if code := c.do("POST", base+"/auth/login", map[string]string{"username": u.name, "password": u.pw}, nil); code != http.StatusOK {
				t.Fatalf("run %d: login %s = %d", run, u.name, code)
			}
			var me struct {
				Username string `json:"username"`
				Role     string `json:"role"`
			}
			if code := c.do("GET", base+"/auth/me", nil, &me); code != http.StatusOK || me.Username != u.name || me.Role != u.role {
				t.Fatalf("run %d: /auth/me = %d %+v", run, code, me)
			}
			if code := c.do("POST", base+"/auth/login", map[string]string{"username": u.name, "password": u.pw + "x"}, nil); code != http.StatusUnauthorized {
				t.Fatalf("run %d: wrong password for %s = %d, want 401", run, u.name, code)
			}
			if u.name == storetest.LegacyUser {
				checkImportedAvatar(t, c, base)
			}
		}
		stop()

		// After the first start the legacy hashes are upgraded to argon2id.
		st, err := store.Open(context.Background(), dbPath)
		if err != nil {
			t.Fatal(err)
		}
		var legacy int
		if err := st.R.QueryRow(`SELECT count(*) FROM users WHERE hashed_password LIKE '$2%'`).Scan(&legacy); err != nil {
			t.Fatal(err)
		}
		st.Close()
		if legacy != 0 {
			t.Fatalf("run %d: %d users still have a bcrypt hash after logging in", run, legacy)
		}
	}

	// Old download files are left where they are (plan §6, item 6).
	if b, err := os.ReadFile(oldDownload); err != nil || string(b) != "old" {
		t.Fatalf("old download: %q, %v", b, err)
	}
}

// checkImportedAvatar waits for the background import of the Python-era
// photo, then fetches its avatar size.
func checkImportedAvatar(t *testing.T, c *client, base string) {
	t.Helper()
	var me struct {
		ProfileImage *struct {
			Crop *struct{ X, Y, Size int } `json:"crop"`
			URLs map[string]string         `json:"urls"`
		} `json:"profile_image"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if c.do("GET", base+"/auth/me", nil, &me); me.ProfileImage != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Python-era profile photo was not imported")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Python truncated its float crop with int().
	if cr := me.ProfileImage.Crop; cr == nil || cr.X != 10 || cr.Y != 0 || cr.Size != 150 {
		t.Fatalf("imported crop: %+v", me.ProfileImage.Crop)
	}
	res, err := c.c.Get(base + me.ProfileImage.URLs["avatar"])
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	cfg, _, err := image.DecodeConfig(res.Body)
	if res.StatusCode != http.StatusOK || err != nil || cfg.Width != 120 || cfg.Height != 120 {
		t.Fatalf("avatar: %d %+v %v", res.StatusCode, cfg, err)
	}
}

// startServer runs Serve with env on a free local port until stop is
// called, and returns its base URL once /health answers.
func startServer(t *testing.T, env map[string]string) (base string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	env["LISTEN_ADDR"] = addr
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()

	base = "http://" + addr
	deadline := time.Now().Add(15 * time.Second)
	for {
		res, err := http.Get(base + "/health")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case err := <-done:
			cancel()
			t.Fatalf("Serve stopped during startup: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("the server did not answer /health: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("Serve did not stop")
		}
	}
	t.Cleanup(stop)
	return base, stop
}

type client struct {
	t *testing.T
	c *http.Client
}

func newClient(t *testing.T) *client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, c: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

// do sends body as JSON and decodes a JSON answer into out, if given.
func (c *client) do(method, url string, body, out any) int {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode < 300 {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			c.t.Fatalf("%s %s: %v", method, url, err)
		}
	}
	return res.StatusCode
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
