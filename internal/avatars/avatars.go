// Package avatars stores and serves profile images (plan §3.7). Uploads go
// through internal/media, which re-encodes them; the original upload is
// never stored or served.
//
// Layout under PROFILE_IMAGE_DIR: <user id>/<image id>/<variant>.<jpg|png>,
// one folder per user, so deleting a user removes one folder. The master
// has the format of the row's mime_type. The cropped variants share one
// format, which can differ from the master's (a PNG master with an opaque
// crop gets JPEG variants), so their extension is the record of their type.
package avatars

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/media"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// MaxImagesPerUser is how many images a user keeps. An upload beyond it
// deletes the oldest inactive images.
const MaxImagesPerUser = 20

// Errors returned by the Service.
var (
	// ErrNotFound means the image doesn't exist or the caller may not see it.
	ErrNotFound = errors.New("avatars: image not found")
	// ErrNotCropped means the image can't be activated before it is cropped.
	ErrNotCropped = errors.New("not_cropped")
)

// CropError is a crop that doesn't fit the image. Fields maps x, y or size
// to a message.
type CropError struct {
	Fields map[string]string
}

func (e *CropError) Error() string { return fmt.Sprintf("avatars: invalid crop %v", e.Fields) }

// Service manages profile images.
type Service struct {
	cfg config.Avatars
	st  *store.Store
	log *slog.Logger
	now func() time.Time

	// locks serialise the changes of one user's images (by user ID modulo
	// the array size), so file operations that follow a commit, such as
	// removing a deleted image's folder, can't race with an upload that
	// reuses the ID.
	locks [32]sync.Mutex
}

// New returns a Service. log may be nil.
func New(cfg config.Avatars, st *store.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, st: st, log: log, now: time.Now}
}

// MaxBytes is the size cap of an upload.
func (s *Service) MaxBytes() int64 {
	if s.cfg.MaxBytes <= 0 {
		return media.DefaultLimits().MaxBytes
	}
	return s.cfg.MaxBytes
}

// URL is the path of one variant of an image. updated (the row's
// updated_at) is part of the URL, so a browser that cached the old crop
// fetches the new one.
func URL(imageID int64, variant string, updated time.Time) string {
	return fmt.Sprintf("/media/avatars/%d/%s?v=%d", imageID, variant, updated.UnixMilli())
}

// Image is a Go-format profile image.
type Image struct {
	ID        int64
	UserID    int64
	Width     int // master width, after EXIF orientation
	Height    int
	Crop      *media.Crop // nil until cropped
	Active    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// URLs maps each variant that exists to its URL: only the master before a
// crop.
func (im Image) URLs() map[string]string {
	out := map[string]string{media.VariantMaster: URL(im.ID, media.VariantMaster, im.UpdatedAt)}
	if im.Crop != nil {
		for _, v := range croppedVariants {
			out[v] = URL(im.ID, v, im.UpdatedAt)
		}
	}
	return out
}

var croppedVariants = []string{media.VariantAvatar, media.VariantThumbnail, media.VariantPreview}

func fromRow(r store.Image) Image {
	im := Image{
		ID: r.ID, UserID: r.UserID, Width: int(r.Width.Int64), Height: int(r.Height.Int64),
		Active: r.Active, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
	if r.HasCrop() {
		im.Crop = &media.Crop{X: int(r.CropX.Float64), Y: int(r.CropY.Float64), Size: int(r.CropSize.Float64)}
	}
	return im
}

func (s *Service) lock(userID int64) func() {
	m := &s.locks[uint64(userID)%uint64(len(s.locks))]
	m.Lock()
	return m.Unlock
}

// userDir is the folder of one user's images.
func (s *Service) userDir(userID int64) string {
	return filepath.Join(s.cfg.Dir, strconv.FormatInt(userID, 10))
}

// RemoveUserFiles deletes every stored image of userID. Call it after the
// user's rows are gone (admin user delete).
func (s *Service) RemoveUserFiles(userID int64) error {
	if userID <= 0 {
		return fmt.Errorf("avatars: bad user id %d", userID)
	}
	return os.RemoveAll(s.userDir(userID))
}

// root opens PROFILE_IMAGE_DIR, creating it if needed. All file access
// below it goes through the returned os.Root.
func (s *Service) root() (*os.Root, error) {
	if err := os.MkdirAll(s.cfg.Dir, 0o750); err != nil {
		return nil, fmt.Errorf("avatars: create image folder: %w", err)
	}
	r, err := os.OpenRoot(s.cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("avatars: open image folder: %w", err)
	}
	return r, nil
}

// extFor is the file extension of a master with mime type mt.
func extFor(mt string) string {
	if mt == "image/png" {
		return ".png"
	}
	return ".jpg"
}

// typeFor is the inverse of extFor.
func typeFor(ext string) string {
	if ext == ".png" {
		return "image/png"
	}
	return "image/jpeg"
}

var exts = []string{".jpg", ".png"}

// writeTemp writes data to a new hidden file in dir (relative to root) and
// returns its name. Rename it into place, or remove it.
func writeTemp(root *os.Root, dir string, data []byte) (string, error) {
	if err := root.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("avatars: create folder: %w", err)
	}
	for range 10 {
		name := path.Join(dir, fmt.Sprintf(".tmp-%016x", rand.Uint64()))
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("avatars: create file: %w", err)
		}
		_, werr := f.Write(data)
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = root.Remove(name)
			return "", fmt.Errorf("avatars: write file: %w", werr)
		}
		return name, nil
	}
	return "", errors.New("avatars: no free temporary file name")
}

// List returns the user's images, newest first.
func (s *Service) List(ctx context.Context, userID int64) ([]Image, error) {
	rows, err := store.ListUserImages(ctx, s.st.R, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Image, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// Active returns the user's active image, or nil if there is none.
func (s *Service) Active(ctx context.Context, userID int64) (*Image, error) {
	r, err := store.ActiveImage(ctx, s.st.R, userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	im := fromRow(r)
	return &im, nil
}

func (s *Service) record(ctx context.Context, q store.Querier, actor audit.Actor, userID int64, details map[string]any, now store.Time) error {
	return audit.Record(ctx, q, actor, audit.Event{
		Action: audit.AvatarChanged, Target: audit.UserTarget(userID), Details: details,
	}, now.Time)
}

// Upload normalises an upload (see media.Normalize; its errors pass
// through) and stores it as a new, inactive and uncropped image of the user.
// Beyond MaxImagesPerUser, the oldest inactive images are deleted.
func (s *Service) Upload(ctx context.Context, actor audit.Actor, userID int64, r io.Reader) (Image, error) {
	upload, err := media.Normalize(ctx, r, media.Limits{MaxBytes: s.MaxBytes()})
	if err != nil {
		return Image{}, err
	}
	unlock := s.lock(userID)
	defer unlock()
	root, err := s.root()
	if err != nil {
		return Image{}, err
	}
	defer root.Close()

	userDir := strconv.FormatInt(userID, 10)
	tmp, err := writeTemp(root, userDir, upload.Data)
	if err != nil {
		return Image{}, err
	}
	defer func() { _ = root.Remove(tmp) }() // a no-op once renamed

	now := store.NewTime(s.now())
	var id int64
	var pruned []int64
	placed := false
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = store.InsertImage(ctx, tx, store.NewImage{
			UserID: userID, MimeType: upload.ContentType, Width: upload.Width, Height: upload.Height, Now: now,
		})
		if err != nil {
			return err
		}
		dir := store.ImageDir(userID, id)
		// A leftover folder of an earlier image with this ID (SQLite
		// reuses the largest rowid after a delete) must not mix in.
		if err := root.RemoveAll(dir); err != nil {
			return fmt.Errorf("avatars: clear folder: %w", err)
		}
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("avatars: create folder: %w", err)
		}
		if err := root.Rename(tmp, path.Join(dir, media.VariantMaster+extFor(upload.ContentType))); err != nil {
			return fmt.Errorf("avatars: store master: %w", err)
		}
		placed = true
		pruned, err = store.PruneUserImages(ctx, tx, userID, MaxImagesPerUser)
		if err != nil {
			return err
		}
		details := map[string]any{"change": "uploaded", "image_id": id}
		if len(pruned) > 0 {
			details["pruned"] = pruned
		}
		return s.record(ctx, tx, actor, userID, details, now)
	})
	if err != nil {
		if placed {
			_ = root.RemoveAll(store.ImageDir(userID, id))
		}
		return Image{}, err
	}
	for _, p := range pruned {
		if err := root.RemoveAll(store.ImageDir(userID, p)); err != nil {
			s.log.Warn("removing a pruned profile image failed", "image_id", p, "err", err)
		}
	}
	return Image{
		ID: id, UserID: userID, Width: upload.Width, Height: upload.Height,
		CreatedAt: now.Time, UpdatedAt: now.Time,
	}, nil
}

// checkCrop returns what is wrong with c for a w×h master, or nil.
func checkCrop(c media.Crop, w, h int) map[string]string {
	f := map[string]string{}
	if c.X < 0 {
		f["x"] = "Must be 0 or more."
	}
	if c.Y < 0 {
		f["y"] = "Must be 0 or more."
	}
	if c.Size < media.MinSide {
		f["size"] = fmt.Sprintf("Must be at least %d.", media.MinSide)
	}
	if len(f) > 0 {
		return f
	}
	if short := min(w, h); c.Size > short {
		f["size"] = fmt.Sprintf("Must be at most %d, the shorter side of the image.", short)
		return f
	}
	if c.X > w-c.Size {
		f["x"] = fmt.Sprintf("The square must fit inside the image: x + size must be at most %d.", w)
	}
	if c.Y > h-c.Size {
		f["y"] = fmt.Sprintf("The square must fit inside the image: y + size must be at most %d.", h)
	}
	if len(f) > 0 {
		return f
	}
	return nil
}

// Crop sets the square crop of one of the user's images, writes its
// variants and makes it the active image. A crop that doesn't fit returns a
// *CropError.
func (s *Service) Crop(ctx context.Context, actor audit.Actor, userID, imageID int64, c media.Crop) (Image, error) {
	unlock := s.lock(userID)
	defer unlock()
	row, err := store.GetUserImage(ctx, s.st.R, imageID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, err
	}
	if f := checkCrop(c, int(row.Width.Int64), int(row.Height.Int64)); f != nil {
		return Image{}, &CropError{Fields: f}
	}
	root, err := s.root()
	if err != nil {
		return Image{}, err
	}
	defer root.Close()
	dir := store.ImageDir(userID, imageID)
	master, err := root.ReadFile(path.Join(dir, media.VariantMaster+extFor(row.MimeType)))
	if err != nil {
		return Image{}, fmt.Errorf("avatars: read master of image %d: %w", imageID, err)
	}
	variants, err := media.Variants(ctx, master, c)
	if errors.Is(err, media.ErrBadCrop) {
		return Image{}, &CropError{Fields: map[string]string{"size": "The square must fit inside the image."}}
	}
	if err != nil {
		return Image{}, err
	}

	// The files are written before and renamed during the transaction, so
	// the write lock isn't held for the writes, and a failed update keeps
	// the old crop's files.
	staged, err := stageVariants(root, dir, variants)
	if err != nil {
		return Image{}, err
	}
	defer staged.cleanup()

	now := store.NewTime(s.now())
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := store.SetImageCrop(ctx, tx, userID, imageID, store.ImageCrop(c), now); err != nil {
			return err
		}
		if err := s.record(ctx, tx, actor, userID, map[string]any{"change": "cropped", "image_id": imageID}, now); err != nil {
			return err
		}
		return staged.place()
	})
	if errors.Is(err, store.ErrNotFound) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, err
	}
	out := fromRow(row)
	out.Crop, out.Active, out.UpdatedAt = &c, true, now.Time
	return out, nil
}

// stagedVariants are variant files written under temporary names.
type stagedVariants struct {
	root *os.Root
	dir  string
	ext  map[string]string // variant -> extension
	tmp  map[string]string // variant -> temporary name, until placed
}

// stageVariants writes each variant to a temporary file in dir. Call
// place to rename them into place, and cleanup in any case.
func stageVariants(root *os.Root, dir string, variants map[string]media.Image) (*stagedVariants, error) {
	sv := &stagedVariants{root: root, dir: dir, ext: map[string]string{}, tmp: map[string]string{}}
	for _, v := range croppedVariants {
		im, ok := variants[v]
		if !ok {
			sv.cleanup()
			return nil, fmt.Errorf("avatars: variant %s missing", v)
		}
		t, err := writeTemp(root, dir, im.Data)
		if err != nil {
			sv.cleanup()
			return nil, err
		}
		sv.ext[v], sv.tmp[v] = im.Ext, t
	}
	return sv, nil
}

// place renames the variants into place and removes variant files of the
// other format left by an earlier crop.
func (sv *stagedVariants) place() error {
	for _, v := range croppedVariants {
		ext := sv.ext[v]
		if err := sv.root.Rename(sv.tmp[v], path.Join(sv.dir, v+ext)); err != nil {
			return fmt.Errorf("avatars: store %s: %w", v, err)
		}
		delete(sv.tmp, v)
		for _, other := range exts {
			if other != ext {
				if err := sv.root.Remove(path.Join(sv.dir, v+other)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return fmt.Errorf("avatars: remove old %s: %w", v, err)
				}
			}
		}
	}
	return nil
}

// cleanup removes the temporary files that weren't placed.
func (sv *stagedVariants) cleanup() {
	for _, t := range sv.tmp {
		_ = sv.root.Remove(t)
	}
}

// Activate makes a cropped image of the user the active one. It returns
// ErrNotCropped for an image without a crop.
func (s *Service) Activate(ctx context.Context, actor audit.Actor, userID, imageID int64) (Image, error) {
	unlock := s.lock(userID)
	defer unlock()
	row, err := store.GetUserImage(ctx, s.st.R, imageID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, err
	}
	if !row.HasCrop() {
		return Image{}, ErrNotCropped
	}
	if row.Active {
		return fromRow(row), nil // nothing changes, so nothing is recorded
	}
	now := store.NewTime(s.now())
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := store.ActivateImage(ctx, tx, userID, imageID, now); err != nil {
			return err
		}
		return s.record(ctx, tx, actor, userID, map[string]any{"change": "activated", "image_id": imageID}, now)
	})
	if errors.Is(err, store.ErrNotFound) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, err
	}
	out := fromRow(row)
	out.Active, out.UpdatedAt = true, now.Time
	return out, nil
}

// Delete removes one of the user's images, row first, then its files. If
// it was active, the user has no avatar afterwards.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, userID, imageID int64) error {
	unlock := s.lock(userID)
	defer unlock()
	now := store.NewTime(s.now())
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := store.DeleteUserImage(ctx, tx, imageID, userID); err != nil {
			return err
		}
		return s.record(ctx, tx, actor, userID, map[string]any{"change": "deleted", "image_id": imageID}, now)
	})
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	root, err := s.root()
	if err != nil {
		s.log.Warn("removing a deleted profile image's files failed", "image_id", imageID, "err", err)
		return nil
	}
	defer root.Close()
	if err := root.RemoveAll(store.ImageDir(userID, imageID)); err != nil {
		s.log.Warn("removing a deleted profile image's files failed", "image_id", imageID, "err", err)
	}
	return nil
}

// File is an open image file to serve.
type File struct {
	*os.File
	ContentType string
	ModTime     time.Time
}

// Open opens one variant of an image for viewerID. Anyone may see an active
// image; an inactive one only its owner. The cropped variants exist only
// after a crop. Everything else is ErrNotFound, so the response doesn't
// tell whether the image exists.
func (s *Service) Open(ctx context.Context, viewerID, imageID int64, variant string) (*File, error) {
	row, err := store.GetImage(ctx, s.st.R, imageID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Others see only the cropped sizes of an active image: the master is
	// the whole uploaded photo, which the owner may have cropped down to
	// their face for a reason.
	owner := row.UserID == viewerID
	if !owner && (!row.Active || variant == media.VariantMaster) {
		return nil, ErrNotFound
	}
	var names []string
	switch variant {
	case media.VariantMaster:
		names = []string{media.VariantMaster + extFor(row.MimeType)}
	case media.VariantAvatar, media.VariantThumbnail, media.VariantPreview:
		if !row.HasCrop() {
			return nil, ErrNotFound
		}
		for _, e := range exts {
			names = append(names, variant+e)
		}
	default:
		return nil, ErrNotFound
	}
	root, err := s.root()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir := store.ImageDir(row.UserID, row.ID)
	for _, n := range names {
		f, err := root.Open(path.Join(dir, n))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			f.Close()
			if err == nil {
				err = fmt.Errorf("avatars: %s is not a regular file", n)
			}
			return nil, err
		}
		return &File{File: f, ContentType: typeFor(path.Ext(n)), ModTime: fi.ModTime()}, nil
	}
	s.log.Warn("a profile image file is missing", "image_id", imageID, "variant", variant)
	return nil, ErrNotFound
}

// legacyImportMaxBytes is the least size cap for originals of the Python
// version, which had its own limits.
const legacyImportMaxBytes = 20 << 20

// ImportLegacy re-encodes the Python version's images (storage_version 1)
// into PROFILE_IMAGE_DIR. The server runs it once in the background at
// startup.
//
// Each row becomes a Go row with the same ID, owner, active flag and
// created_at. A Python crop is reused, clamped into the master; an active
// image without a usable crop gets a centred square, so its user keeps an
// avatar. Rows whose original is missing, outside PROFILE_IMAGE_UPLOAD_DIR
// or not a usable image are deleted. The originals are never changed. The
// files are written before the row is updated, so an interrupted run redoes
// the unfinished rows the next time.
func (s *Service) ImportLegacy(ctx context.Context) error {
	s.removeStaleTemp(ctx)
	rows, err := store.LegacyImages(ctx, s.st.R)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	legacy, err := os.OpenRoot(s.cfg.LegacyDir)
	if err != nil {
		// The rows stay for a later start with the folder mounted.
		s.log.Warn("profile images of the Python version can't be imported: their folder can't be opened",
			"dir", s.cfg.LegacyDir, "images", len(rows), "err", err)
		return nil
	}
	defer legacy.Close()
	root, err := s.root()
	if err != nil {
		return err
	}
	defer root.Close()

	var imported, skipped, failed int
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := s.importOne(ctx, legacy, root, row)
		switch {
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			failed++
			s.log.Warn("importing a profile image failed; it is retried at the next start", "image_id", row.ID, "err", err)
		case res == importSkipped:
			skipped++
		case res == importDone:
			imported++
		}
	}
	s.log.Info("imported profile images of the Python version",
		"imported", imported, "skipped", skipped, "failed", failed)
	return nil
}

type importResult int

const (
	importDone    importResult = iota
	importSkipped              // left as it is: no usable original
	importGone                 // the row disappeared meanwhile
)

func (s *Service) importOne(ctx context.Context, legacy, root *os.Root, row store.Image) (importResult, error) {
	unlock := s.lock(row.UserID)
	defer unlock()

	f, err := legacy.Open(row.FilePath)
	if err != nil {
		if transientOpenError(err) {
			return 0, fmt.Errorf("open original: %w", err)
		}
		return s.skipLegacy(row, "the original is missing or outside the upload folder", err)
	}
	master, err := media.Normalize(ctx, f, media.Limits{MaxBytes: max(s.cfg.MaxBytes, legacyImportMaxBytes)})
	f.Close()
	if errors.Is(err, media.ErrUnsupported) || errors.Is(err, media.ErrTooLarge) || errors.Is(err, media.ErrDimensions) {
		return s.skipLegacy(row, "the original is not a usable image", err)
	}
	if err != nil {
		return 0, err
	}

	crop := legacyCrop(row, master.Width, master.Height)
	if crop == nil && row.Active {
		side := min(master.Width, master.Height)
		crop = &media.Crop{X: (master.Width - side) / 2, Y: (master.Height - side) / 2, Size: side}
	}
	var variants map[string]media.Image
	if crop != nil {
		if variants, err = media.Variants(ctx, master.Data, *crop); err != nil {
			return 0, err
		}
	}

	dir := store.ImageDir(row.UserID, row.ID)
	// Files of an interrupted earlier run are replaced as a whole.
	if err := root.RemoveAll(dir); err != nil {
		return 0, fmt.Errorf("clear folder: %w", err)
	}
	tmp, err := writeTemp(root, dir, master.Data)
	if err != nil {
		return 0, err
	}
	if err := root.Rename(tmp, path.Join(dir, media.VariantMaster+master.Ext)); err != nil {
		_ = root.Remove(tmp)
		return 0, fmt.Errorf("store master: %w", err)
	}
	if variants != nil {
		staged, err := stageVariants(root, dir, variants)
		if err != nil {
			return 0, err
		}
		err = staged.place()
		staged.cleanup()
		if err != nil {
			return 0, err
		}
	}

	imp := store.ImportedImage{MimeType: master.ContentType, Width: master.Width, Height: master.Height,
		Now: store.NewTime(s.now())}
	if crop != nil {
		c := store.ImageCrop(*crop)
		imp.Crop = &c
	}
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		return store.ConvertLegacyImage(ctx, tx, row.ID, imp)
	})
	if errors.Is(err, store.ErrNotFound) {
		_ = root.RemoveAll(dir)
		return importGone, nil
	}
	if err != nil {
		return 0, err
	}
	return importDone, nil
}

// skipLegacy leaves a row whose original can't be used as it is. The row
// is never deleted: a wrongly mounted upload folder must not cost anyone
// their photo (plan §6), and the next start tries again. Until then the
// user shows no avatar.
func (s *Service) skipLegacy(row store.Image, why string, cause error) (importResult, error) {
	s.log.Warn("a profile image of the Python version can't be imported: "+why+"; it is kept and retried at the next start",
		"image_id", row.ID, "user_id", row.UserID, "file", row.FilePath, "err", cause)
	return importSkipped, nil
}

// transientOpenError reports whether opening an original failed for a
// reason that may go away (permissions, I/O), as opposed to a file that is
// missing or a path that leaves the upload folder.
func transientOpenError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false // for example, the path leaves the folder
	}
	return errno != syscall.ENOENT && errno != syscall.ENOTDIR && errno != syscall.ELOOP
}

// legacyCrop turns the Python crop into master pixels. Python truncated the
// floats with int() and cropped the EXIF-oriented image, as the master is.
// The square is clamped into the master; nil means there is no usable crop.
func legacyCrop(row store.Image, w, h int) *media.Crop {
	if !row.HasCrop() {
		return nil
	}
	x, okX := truncate(row.CropX.Float64)
	y, okY := truncate(row.CropY.Float64)
	size, okS := truncate(row.CropSize.Float64)
	if !okX || !okY || !okS {
		return nil
	}
	size = min(size, w, h)
	if size < media.MinSide {
		return nil
	}
	return &media.Crop{X: min(max(x, 0), w-size), Y: min(max(y, 0), h-size), Size: size}
}

// truncate is Python's int() for floats in a sane range.
func truncate(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1<<30 {
		return 0, false
	}
	return int(f), true
}

// staleTemp is how old a temp file must be before startup removes it; an
// upload running at the same time is far younger.
const staleTemp = time.Hour

// removeStaleTemp deletes what a crash left in PROFILE_IMAGE_DIR: temp
// files of an upload, a crop or an import (in <user>/ or <user>/<image>/),
// and image folders whose row was never committed. Only entries older than
// staleTemp go, so an upload running meanwhile is left alone.
func (s *Service) removeStaleTemp(ctx context.Context) {
	stale := func(e fs.DirEntry) bool {
		info, err := e.Info()
		return err == nil && s.now().Sub(info.ModTime()) > staleTemp
	}
	removeTemps := func(dir string) {
		files, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, f := range files {
			if f.Type().IsRegular() && strings.HasPrefix(f.Name(), ".tmp-") && stale(f) {
				if os.Remove(filepath.Join(dir, f.Name())) == nil {
					s.log.Info("removed a leftover temp file of a profile image", "file", filepath.Join(dir, f.Name()))
				}
			}
		}
	}
	users, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return
	}
	for _, u := range users {
		uid, err := strconv.ParseInt(u.Name(), 10, 64)
		if !u.IsDir() || err != nil {
			continue
		}
		userDir := filepath.Join(s.cfg.Dir, u.Name())
		removeTemps(userDir)
		images, err := os.ReadDir(userDir)
		if err != nil {
			continue
		}
		for _, im := range images {
			id, err := strconv.ParseInt(im.Name(), 10, 64)
			if !im.IsDir() || err != nil {
				continue
			}
			dir := filepath.Join(userDir, im.Name())
			row, err := store.GetImage(ctx, s.st.R, id)
			switch {
			case errors.Is(err, store.ErrNotFound) || err == nil && row.UserID != uid:
				if stale(im) && os.RemoveAll(dir) == nil {
					s.log.Info("removed the folder of a profile image that was never saved", "dir", dir)
				}
			case err == nil:
				removeTemps(dir)
			}
		}
	}
}
