package ytdlp

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// How a run with RunConfig.ThumbnailDir gets its thumbnails (checked
// against yt-dlp's YoutubeDL.process_info and EmbedThumbnailPP):
//
//   - --write-thumbnail writes each entry's best thumbnail into the temp
//     path (Dir), named after the media ("Title.webp"), before the download
//     starts. The before_dl print runs right after that, so the printed path
//     is a complete file by the time the entry's first progress line shows.
//   - The "thumbnail:" output template is only the final name: yt-dlp moves
//     the file there in after_move, together with the media. It points into
//     ThumbnailDir, so a thumbnail never becomes one of the job's files.
//   - An entry that never reaches post-processing (over --max-filesize, a
//     failed download) leaves its thumbnail in Dir. RemoveLeftoverThumbnails
//     deletes it.
//   - --embed-thumbnail deletes the thumbnail after embedding it, unless
//     --write-thumbnail is also given. Here it is, so the file is kept and
//     moved like any other (a PNG or JPEG converted only for embedding is
//     still deleted).
//   - "pl_thumbnail:" (empty) turns off the playlist's own thumbnail, which
//     would otherwise land in Dir under the default template. yt-dlp does
//     the same when only --embed-thumbnail is given.

// thumbnailList is the file in ThumbnailDir that gets one line per entry,
// before its download: a JSON list of the thumbnail paths written for it.
const thumbnailList = "thumbnails.jsonl"

func thumbnailArgs(dir string) []string {
	return []string{
		"--write-thumbnail",
		// autonumber keeps the entries of a playlist apart, in order.
		"--output", "thumbnail:" + filepath.Join(escapeTemplate(dir), "%(autonumber)s.%(ext)s"),
		"--output", "pl_thumbnail:",
		"--print-to-file", "before_dl:%(thumbnails.:.filepath)j", escapeTemplate(filepath.Join(dir, thumbnailList)),
	}
}

// writtenThumbnails returns the thumbnail paths yt-dlp reported so far,
// first entry first. Only paths inside Dir count.
func writtenThumbnails(c RunConfig) []string {
	if c.ThumbnailDir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(c.ThumbnailDir, thumbnailList))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	readLines(io.LimitReader(f, 1<<20), func(line string) {
		var paths []string
		if json.Unmarshal([]byte(line), &paths) != nil {
			return // "NA": no thumbnail for this entry
		}
		for _, p := range paths {
			if inside(c.Dir, p) {
				out = append(out, filepath.Clean(p))
			}
		}
	})
	return out
}

// OpenThumbnail opens the first entry's thumbnail, wherever it is at the
// moment: in Dir while the entry downloads, or in ThumbnailDir after yt-dlp
// moved it. Once open, the file stays readable even if yt-dlp moves it. It
// returns fs.ErrNotExist when there is no thumbnail (yet).
func OpenThumbnail(c RunConfig) (*os.File, error) {
	if c.ThumbnailDir == "" {
		return nil, fs.ErrNotExist
	}
	written := writtenThumbnails(c)
	var candidates []string
	if len(written) > 0 {
		candidates = append(candidates, written[0])
	}
	// Moved thumbnails, in entry order (os.ReadDir sorts by name).
	entries, _ := os.ReadDir(c.ThumbnailDir)
	for _, e := range entries {
		if e.Name() != thumbnailList {
			candidates = append(candidates, filepath.Join(c.ThumbnailDir, e.Name()))
		}
	}
	if len(written) > 1 {
		candidates = append(candidates, written[1:]...)
	}
	for _, p := range candidates {
		if f, err := openRegular(p); err == nil {
			return f, nil
		}
	}
	return nil, fs.ErrNotExist
}

// RemoveLeftoverThumbnails deletes the thumbnails a finished run left in
// Dir: those of entries that never reached post-processing. A path that
// yt-dlp also reported as a finished file is kept.
func RemoveLeftoverThumbnails(c RunConfig, res Result) {
	keep := make(map[string]bool, len(res.Infos))
	for _, in := range res.Infos {
		if in.Filepath == "" {
			continue
		}
		p := in.Filepath
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.Dir, p)
		}
		keep[filepath.Clean(p)] = true
	}
	for _, p := range writtenThumbnails(c) {
		if !keep[p] {
			_ = os.Remove(p)
		}
	}
}

// openRegular opens p only if it is a regular file (never a FIFO, which
// would block, or a symlink).
func openRegular(p string) (*os.File, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return os.Open(p)
}

// inside reports whether p is an absolute path below dir.
func inside(dir, p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
