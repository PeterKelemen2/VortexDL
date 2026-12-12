package ytdlp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/reaper"
)

// RunConfig describes one yt-dlp run.
type RunConfig struct {
	Binary  string
	URL     string
	Options Options
	// Dir is the job's staging folder. yt-dlp writes its temporary and final
	// files only there.
	Dir string
	// InfoFile receives one JSON line of metadata per finished file. It must
	// be outside Dir.
	InfoFile         string
	Proxy            string
	MaxFileSize      int64
	PlaylistMaxItems int
	FFmpegPath       string
	CacheDir         string
	WindowsFilenames bool
	// ThumbnailDir, when set, makes yt-dlp save each entry's thumbnail and
	// move it into this folder once the entry is done. It must be outside
	// Dir. See OpenThumbnail and RemoveLeftoverThumbnails.
	ThumbnailDir string
	// Env is the complete environment of the process (see Env).
	Env []string
}

// Line prefixes of the templates below; nothing else yt-dlp prints starts
// with them.
const (
	progressPrefix      = "VDLP-P "
	postprocessPrefix   = "VDLP-PP "
	infoFields          = "id,title,uploader,duration,webpage_url,playlist_title,playlist_index,filepath"
	downloadTemplate    = "download:" + progressPrefix + "%(progress.status)s %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s %(progress.speed)s %(progress.eta)s %(info.playlist_autonumber)s %(info.n_entries)s"
	postprocessTemplate = "postprocess:" + postprocessPrefix + "%(progress.postprocessor)s %(progress.status)s"
)

// Args returns yt-dlp's arguments. The URL comes last, after "--", so it can
// never be read as an option.
func Args(c RunConfig) []string {
	o := c.Options.WithDefaults()
	a := []string{
		// Only our options count: no config files, plugins or --exec.
		"--ignore-config", "--no-plugin-dirs", "--no-exec",
		"--newline", "--progress",
		"--progress-template", downloadTemplate,
		"--progress-template", postprocessTemplate,
		"--print-to-file", "after_move:%(.{" + infoFields + "})j", escapeTemplate(c.InfoFile),
		"--paths", "home:" + c.Dir,
		"--paths", "temp:" + c.Dir,
		"--max-filesize", strconv.FormatInt(c.MaxFileSize, 10),
		"--socket-timeout", "30",
		// Native downloaders keep HLS/DASH fetches inside yt-dlp, and so
		// behind the egress proxy.
		"--downloader", "native",
		"--proxy", c.Proxy,
		"--cache-dir", c.CacheDir,
	}
	if c.FFmpegPath != "" {
		a = append(a, "--ffmpeg-location", c.FFmpegPath)
	}
	if c.WindowsFilenames {
		a = append(a, "--windows-filenames")
	}
	// Names are cut to a byte length (".150B") so long titles in multi-byte
	// scripts stay under the 255-byte file name limit.
	if o.AllowPlaylist {
		a = append(a, "--yes-playlist", "--playlist-items", fmt.Sprintf("1:%d", max(c.PlaylistMaxItems, 1)),
			"--output", "%(playlist_index&{:03d} - |)s%(title).150B.%(ext)s")
	} else {
		a = append(a, "--no-playlist", "--output", "%(title).180B.%(ext)s")
	}
	if o.AudioOnly() {
		a = append(a, "--format", "bestaudio/best", "--extract-audio", "--audio-format", o.AudioFormat)
	} else {
		a = append(a, "--format", formats[o.Quality])
		if o.Container != "auto" {
			a = append(a, "--merge-output-format", o.Container)
		}
	}
	if o.EmbedSubtitles {
		a = append(a, "--write-subs", "--sub-langs", "all,-live_chat", "--embed-subs")
	}
	if o.EmbedMetadata {
		a = append(a, "--embed-metadata", "--embed-chapters")
	}
	if o.EmbedThumbnail {
		a = append(a, "--embed-thumbnail")
	}
	if c.ThumbnailDir != "" {
		a = append(a, thumbnailArgs(c.ThumbnailDir)...)
	}
	return append(a, "--", c.URL)
}

// escapeTemplate escapes '%' for options that take an output template.
func escapeTemplate(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// Env builds a minimal environment for yt-dlp: none of the server's own
// variables (secrets included) are passed on.
func Env(home string) []string {
	env := []string{
		"HOME=" + home,
		"LANG=C.UTF-8",
		"LC_ALL=C.UTF-8",
		"PYTHONIOENCODING=utf-8",
		"PYTHONUTF8=1",
	}
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	env = append(env, "PATH="+path)
	for _, k := range []string{"TMPDIR", "TZ", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Progress is a parsed progress update.
type Progress struct {
	// Stage is downloading or postprocessing.
	Stage         string
	Percent       int
	Downloaded    *int64
	Total         *int64
	Speed         *float64
	ETA           *int64
	PlaylistIndex *int
	PlaylistCount *int
}

// Stages reported in Progress.
const (
	StageDownloading    = "downloading"
	StagePostprocessing = "postprocessing"
)

// Info is the metadata of one finished file.
type Info struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Uploader      string   `json:"uploader"`
	Duration      *float64 `json:"duration"`
	WebpageURL    string   `json:"webpage_url"`
	PlaylistTitle string   `json:"playlist_title"`
	PlaylistIndex *int     `json:"playlist_index"`
	Filepath      string   `json:"filepath"`
}

// Result is the outcome of a run that started.
type Result struct {
	ExitCode int
	// Error is the last "ERROR:" line yt-dlp printed, without the prefix.
	Error string
	// Errors are the first MaxErrors "ERROR:" lines, without the prefix,
	// and ErrorCount is how many there were. In a playlist yt-dlp prints
	// one for each entry it skips.
	Errors     []string
	ErrorCount int
	// TooLarge is set when yt-dlp skipped a file over --max-filesize.
	TooLarge bool
	// UnknownOption is set when yt-dlp didn't accept an option (too old).
	UnknownOption bool
	Infos         []Info
	// StderrTail is the end of stderr, for the server log.
	StderrTail []string
}

// MaxErrors caps Result.Errors, so a huge playlist of unavailable entries
// can't grow it without bound.
const MaxErrors = 20

// ErrStart wraps a failure to start the process.
var ErrStart = errors.New("yt-dlp could not be started")

// Run runs yt-dlp until it exits or ctx is canceled. Canceling ctx kills
// yt-dlp and every process it started (ffmpeg).
func Run(ctx context.Context, c RunConfig, onProgress func(Progress)) (Result, error) {
	tmp, cleanTmp, err := runTempDir()
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrStart, err)
	}
	defer cleanTmp()
	cmd := exec.CommandContext(ctx, c.Binary, Args(c)...)
	cmd.Env = withTempDir(c.Env, tmp)
	cmd.Dir = c.Dir
	cmd.Stdin = nil
	setupProcess(cmd)
	cmd.Cancel = func() error { killTree(cmd); return nil }
	cmd.WaitDelay = 5 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{}, err
	}
	if err := reaper.Start(cmd); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrStart, err)
	}
	defer reaper.Done(cmd)
	lowerPriority(cmd)

	var res Result
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		p := newProgressParser()
		readLines(stdout, func(line string) {
			if strings.Contains(line, "larger than max-filesize") {
				mu.Lock()
				res.TooLarge = true
				mu.Unlock()
			}
			if pr, ok := p.parse(line); ok && onProgress != nil {
				onProgress(pr)
			}
		})
	}()
	go func() {
		defer wg.Done()
		readLines(stderr, func(line string) {
			mu.Lock()
			defer mu.Unlock()
			if msg, ok := strings.CutPrefix(line, "ERROR: "); ok {
				res.Error = msg
				res.ErrorCount++
				if len(res.Errors) < MaxErrors {
					res.Errors = append(res.Errors, msg)
				}
			}
			if strings.Contains(line, "no such option") {
				res.UnknownOption = true
			}
			res.StderrTail = append(res.StderrTail, line)
			if len(res.StderrTail) > 20 {
				res.StderrTail = res.StderrTail[1:]
			}
		})
	}()
	wg.Wait()
	err = cmd.Wait()
	killTree(cmd) // leftover ffmpeg children, if any

	if ctx.Err() != nil {
		return res, context.Cause(ctx)
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
		if res.ExitCode < 0 {
			res.ExitCode = 1 // killed by a signal
		}
	default:
		return res, err
	}
	res.Infos = readInfos(c.InfoFile)
	return res, nil
}

// readLines calls fn for each line of r, cutting lines over 64 KiB, and
// keeps reading to the end so the process never blocks on a full pipe.
func readLines(r io.Reader, fn func(string)) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, isPrefix, err := br.ReadLine()
		if len(line) > 0 || (err == nil && !isPrefix) {
			fn(strings.TrimRight(string(line), "\r"))
		}
		for isPrefix && err == nil {
			_, isPrefix, err = br.ReadLine()
		}
		if err != nil {
			return
		}
	}
}

func readInfos(path string) []Info {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Info
	readLines(io.LimitReader(f, 16<<20), func(line string) {
		var in Info
		if json.Unmarshal([]byte(line), &in) == nil {
			out = append(out, in)
		}
	})
	return out
}

// postprocessorTags are yt-dlp's log prefixes for ffmpeg steps.
var postprocessorTags = []string{"[Merger]", "[ExtractAudio]", "[EmbedSubtitle]", "[Metadata]", "[EmbedThumbnail]",
	"[FixupM3u8]", "[FixupM4a]", "[FixupStretched]", "[FixupDuration]", "[FixupTimestamp]", "[VideoConvertor]",
	"[VideoRemuxer]", "[ThumbnailsConvertor]", "[SubtitlesConvertor]", "[ModifyChapters]"}

type progressParser struct {
	last Progress
}

func newProgressParser() *progressParser { return &progressParser{} }

func (p *progressParser) parse(line string) (Progress, bool) {
	if rest, ok := strings.CutPrefix(line, progressPrefix); ok {
		f := strings.Fields(rest)
		if len(f) != 8 || f[0] != "downloading" && f[0] != "finished" {
			return Progress{}, false
		}
		pr := Progress{
			Stage:         StageDownloading,
			Downloaded:    parseInt(f[1]),
			Total:         parseInt(f[2]),
			Speed:         parseFloat(f[4]),
			ETA:           parseInt(f[5]),
			PlaylistIndex: parseSmall(f[6]),
			PlaylistCount: parseSmall(f[7]),
		}
		if pr.Total == nil {
			pr.Total = parseInt(f[3])
		}
		frac := 0.0
		if f[0] == "finished" {
			frac = 1
		} else if pr.Total != nil && *pr.Total > 0 && pr.Downloaded != nil {
			frac = math.Min(float64(*pr.Downloaded)/float64(*pr.Total), 1)
		}
		if pr.PlaylistIndex != nil && pr.PlaylistCount != nil && *pr.PlaylistCount > 1 && *pr.PlaylistIndex >= 1 {
			frac = (float64(*pr.PlaylistIndex-1) + frac) / float64(*pr.PlaylistCount)
		}
		// 100 is reserved for the finished job.
		pr.Percent = min(int(frac*100), 99)
		p.last = pr
		return pr, true
	}
	isPost := strings.HasPrefix(line, postprocessPrefix)
	for _, tag := range postprocessorTags {
		if isPost || strings.HasPrefix(line, tag) {
			pr := p.last
			pr.Stage = StagePostprocessing
			pr.Speed, pr.ETA = nil, nil
			return pr, true
		}
	}
	return Progress{}, false
}

func parseFloat(s string) *float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	return &f
}

func parseInt(s string) *int64 {
	f := parseFloat(s)
	if f == nil || *f > math.MaxInt64/2 {
		return nil
	}
	n := int64(*f)
	return &n
}

func parseSmall(s string) *int {
	n := parseInt(s)
	if n == nil || *n > math.MaxInt32 {
		return nil
	}
	i := int(*n)
	return &i
}
