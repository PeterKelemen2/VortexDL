package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

// A deleted INITIAL_ADMIN_PASSWORD_FILE stops the server only while an admin
// still has to be created.
func TestBootstrapWithDeletedPasswordFile(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc := users.NewService(st)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := config.BootstrapAdmin{Username: "admin", PasswordFileMissing: true}

	if err := bootstrapAdmin(ctx, svc, b, log); err == nil || !strings.Contains(err.Error(), "no admin yet") {
		t.Fatalf("no admin yet: %v", err)
	}
	if _, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "admin", Role: "admin", Password: "a-long-enough-password"}); err != nil {
		t.Fatal(err)
	}
	if err := bootstrapAdmin(ctx, svc, b, log); err != nil {
		t.Fatalf("admin exists: %v", err)
	}
}
