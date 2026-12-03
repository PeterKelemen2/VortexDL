package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// Storage versions of user_images rows (migration 00006).
const (
	// ImageLegacy is a Python-era row: the original upload sits under
	// PROFILE_IMAGE_UPLOAD_DIR at file_path and hasn't been imported yet.
	ImageLegacy = 1
	// ImageV2 is a row of the Go backend: a re-encoded master (and, once
	// cropped, its variants) under PROFILE_IMAGE_DIR/<user id>/<image id>.
	ImageV2 = 2
)

// Image is a user_images row. Width and Height are the master's (for legacy
// rows, whatever Python stored, possibly NULL). The crop is in master
// pixels; Go rows store whole numbers in the FLOAT columns.
type Image struct {
	ID             int64
	UserID         int64
	FilePath       string
	MimeType       string
	Width          sql.NullInt64
	Height         sql.NullInt64
	CropX          sql.NullFloat64
	CropY          sql.NullFloat64
	CropSize       sql.NullFloat64
	Active         bool
	StorageVersion int
	CreatedAt      Time
	UpdatedAt      Time
}

// HasCrop reports whether all three crop columns are set.
func (im Image) HasCrop() bool {
	return im.CropX.Valid && im.CropY.Valid && im.CropSize.Valid
}

// ImageCrop is a square crop in master pixels.
type ImageCrop struct {
	X, Y, Size int
}

const imageCols = `id, user_id, file_path, mime_type, original_width, original_height,
	crop_x, crop_y, crop_size, is_active, storage_version, created_at, updated_at`

func imageDest(im *Image) []any {
	return []any{&im.ID, &im.UserID, &im.FilePath, &im.MimeType, &im.Width, &im.Height,
		&im.CropX, &im.CropY, &im.CropSize, &im.Active, &im.StorageVersion, &im.CreatedAt, &im.UpdatedAt}
}

func scanImages(rows *sql.Rows) ([]Image, error) {
	defer rows.Close()
	var out []Image
	for rows.Next() {
		var im Image
		if err := rows.Scan(imageDest(&im)...); err != nil {
			return nil, fmt.Errorf("scan image: %w", err)
		}
		out = append(out, im)
	}
	return out, rows.Err()
}

// ImageDir is the folder of a Go image, relative to PROFILE_IMAGE_DIR. It is
// also what file_path holds for Go rows.
func ImageDir(userID, imageID int64) string {
	return strconv.FormatInt(userID, 10) + "/" + strconv.FormatInt(imageID, 10)
}

// NewImage holds the fields of an uploaded master.
type NewImage struct {
	UserID   int64
	MimeType string
	Width    int
	Height   int
	Now      Time
}

// InsertImage inserts an inactive, uncropped Go image and returns its ID.
// The user's file name isn't kept, so original_filename is empty.
func InsertImage(ctx context.Context, q Querier, n NewImage) (int64, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO user_images
		(user_id, file_path, original_filename, mime_type, original_width, original_height,
		 is_active, created_at, updated_at, storage_version)
		VALUES (?, '', '', ?, ?, ?, 0, ?, ?, ?)`,
		n.UserID, n.MimeType, n.Width, n.Height, n.Now, n.Now, ImageV2)
	if err != nil {
		return 0, fmt.Errorf("insert image: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("insert image: %w", err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE user_images SET file_path = ? WHERE id = ?`, ImageDir(n.UserID, id), id); err != nil {
		return 0, fmt.Errorf("insert image: %w", err)
	}
	return id, nil
}

// GetImage returns a Go image by ID. Legacy rows aren't found.
func GetImage(ctx context.Context, q Querier, id int64) (Image, error) {
	var im Image
	err := q.QueryRowContext(ctx, `SELECT `+imageCols+` FROM user_images WHERE id = ? AND storage_version = ?`,
		id, ImageV2).Scan(imageDest(&im)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, fmt.Errorf("load image: %w", err)
	}
	return im, nil
}

// GetUserImage returns a Go image by ID if userID owns it.
func GetUserImage(ctx context.Context, q Querier, id, userID int64) (Image, error) {
	im, err := GetImage(ctx, q, id)
	if err == nil && im.UserID != userID {
		return Image{}, ErrNotFound
	}
	return im, err
}

// ListUserImages returns the user's Go images, newest first.
func ListUserImages(ctx context.Context, q Querier, userID int64) ([]Image, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+imageCols+` FROM user_images
		WHERE user_id = ? AND storage_version = ? ORDER BY created_at DESC, id DESC`, userID, ImageV2)
	if err != nil {
		return nil, fmt.Errorf("list images: %w", err)
	}
	return scanImages(rows)
}

// ActiveImage returns the user's active Go image, or ErrNotFound.
func ActiveImage(ctx context.Context, q Querier, userID int64) (Image, error) {
	var im Image
	err := q.QueryRowContext(ctx, `SELECT `+imageCols+` FROM user_images
		WHERE user_id = ? AND is_active = 1 AND storage_version = ?`, userID, ImageV2).Scan(imageDest(&im)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Image{}, ErrNotFound
	}
	if err != nil {
		return Image{}, fmt.Errorf("load active image: %w", err)
	}
	return im, nil
}

// ActivateImage makes image id the user's only active image. The other
// active row is switched off first, because the unique index allows one
// active image per user. It returns ErrNotFound if the user has no such Go
// image.
func ActivateImage(ctx context.Context, q Querier, userID, id int64, now Time) error {
	if _, err := q.ExecContext(ctx, `UPDATE user_images SET is_active = 0
		WHERE user_id = ? AND is_active = 1 AND id <> ?`, userID, id); err != nil {
		return fmt.Errorf("deactivate images: %w", err)
	}
	res, err := q.ExecContext(ctx, `UPDATE user_images SET is_active = 1, updated_at = ?
		WHERE id = ? AND user_id = ? AND storage_version = ?`, now, id, userID, ImageV2)
	if err != nil {
		return fmt.Errorf("activate image: %w", err)
	}
	return oneRow(res)
}

// SetImageCrop stores the crop of a Go image and makes it the user's active
// image.
func SetImageCrop(ctx context.Context, q Querier, userID, id int64, c ImageCrop, now Time) error {
	res, err := q.ExecContext(ctx, `UPDATE user_images SET crop_x = ?, crop_y = ?, crop_size = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND storage_version = ?`, c.X, c.Y, c.Size, now, id, userID, ImageV2)
	if err != nil {
		return fmt.Errorf("crop image: %w", err)
	}
	if err := oneRow(res); err != nil {
		return err
	}
	return ActivateImage(ctx, q, userID, id, now)
}

// DeleteUserImage deletes a Go image of the user and returns the row.
func DeleteUserImage(ctx context.Context, q Querier, id, userID int64) (Image, error) {
	im, err := GetUserImage(ctx, q, id, userID)
	if err != nil {
		return Image{}, err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM user_images WHERE id = ?`, id); err != nil {
		return Image{}, fmt.Errorf("delete image: %w", err)
	}
	return im, nil
}

// PruneUserImages deletes the user's oldest inactive Go images until at
// most keep remain, and returns the IDs it deleted.
func PruneUserImages(ctx context.Context, q Querier, userID int64, keep int) ([]int64, error) {
	var total int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM user_images WHERE user_id = ? AND storage_version = ?`,
		userID, ImageV2).Scan(&total); err != nil {
		return nil, fmt.Errorf("count images: %w", err)
	}
	if total <= keep {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM user_images
		WHERE user_id = ? AND storage_version = ? AND is_active = 0
		ORDER BY created_at, id LIMIT ?`, userID, ImageV2, total-keep)
	if err != nil {
		return nil, fmt.Errorf("prune images: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("prune images: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("prune images: %w", err)
	}
	for _, id := range ids {
		if _, err := q.ExecContext(ctx, `DELETE FROM user_images WHERE id = ?`, id); err != nil {
			return nil, fmt.Errorf("prune images: %w", err)
		}
	}
	return ids, nil
}

// LegacyImages returns the rows not imported yet (storage_version 1),
// oldest first.
func LegacyImages(ctx context.Context, q Querier) ([]Image, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+imageCols+` FROM user_images
		WHERE storage_version = ? ORDER BY id`, ImageLegacy)
	if err != nil {
		return nil, fmt.Errorf("list legacy images: %w", err)
	}
	return scanImages(rows)
}

// ImportedImage is what a legacy row becomes once its original is
// re-encoded. A nil Crop clears the crop.
type ImportedImage struct {
	MimeType string
	Width    int
	Height   int
	Crop     *ImageCrop
	Now      Time
}

// ConvertLegacyImage turns legacy row id into a Go row, keeping its ID,
// owner, active flag and created_at. file_path keeps pointing at the
// Python original, so the Python backend still finds it after a rollback
// (Go computes the image folder from the IDs). It returns ErrNotFound if
// the row is gone or was converted already.
func ConvertLegacyImage(ctx context.Context, q Querier, id int64, n ImportedImage) error {
	var cx, cy, cs sql.NullInt64
	if n.Crop != nil {
		cx = sql.NullInt64{Int64: int64(n.Crop.X), Valid: true}
		cy = sql.NullInt64{Int64: int64(n.Crop.Y), Valid: true}
		cs = sql.NullInt64{Int64: int64(n.Crop.Size), Valid: true}
	}
	res, err := q.ExecContext(ctx, `UPDATE user_images SET storage_version = ?, mime_type = ?,
			original_width = ?, original_height = ?,
			crop_x = ?, crop_y = ?, crop_size = ?, updated_at = ?
		WHERE id = ? AND storage_version = ?`,
		ImageV2, n.MimeType, n.Width, n.Height, cx, cy, cs, n.Now, id, ImageLegacy)
	if err != nil {
		return fmt.Errorf("convert legacy image: %w", err)
	}
	return oneRow(res)
}

func oneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
