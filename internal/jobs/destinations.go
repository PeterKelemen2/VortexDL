package jobs

import (
	"context"
	"database/sql"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/library"
)

// Destinations lists the host destinations with their current state.
func (s *Service) Destinations() []library.Info { return s.lib.List() }

// Browse lists the subfolders of a destination folder.
func (s *Service) Browse(name, path string) (library.BrowseResult, error) {
	if s.lib == nil {
		return library.BrowseResult{}, library.ErrNotFound
	}
	return s.lib.Browse(name, path)
}

// CreateFolder creates a subfolder in a destination and records it in the
// audit log.
func (s *Service) CreateFolder(ctx context.Context, actor audit.Actor, name, path string) (string, error) {
	if s.lib == nil {
		return "", library.ErrNotFound
	}
	if !s.cfg.AllowCreateFolders {
		if _, ok := s.lib.Get(name); !ok {
			return "", library.ErrNotFound
		}
		return "", ErrFolderCreation
	}
	clean, err := s.lib.Mkdir(name, path)
	if err != nil {
		return "", err
	}
	now := s.now()
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		return audit.Record(ctx, tx, actor, audit.Event{Action: audit.DestinationFolderCreated, Target: audit.DestinationTarget(name),
			Details: map[string]any{"destination": name, "path": clean}}, now)
	})
	if err != nil {
		// The folder exists now; failing the request would only make the
		// admin try again and get folder_exists.
		s.log.Error("audit folder creation", "destination", name, "path", clean, "err", err)
	}
	return clean, nil
}
