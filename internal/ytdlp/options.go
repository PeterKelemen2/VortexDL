// Package ytdlp runs yt-dlp as a subprocess. Arguments are built only from
// the enumerated download options, never from user-supplied flags.
package ytdlp

import "fmt"

// Options are the user's download choices (DownloadOptions in the API).
type Options struct {
	Quality        string `json:"quality"`
	AudioFormat    string `json:"audio_format"`
	Container      string `json:"container"`
	EmbedSubtitles bool   `json:"embed_subtitles"`
	EmbedMetadata  bool   `json:"embed_metadata"`
	EmbedThumbnail bool   `json:"embed_thumbnail"`
	AllowPlaylist  bool   `json:"allow_playlist"`
}

// Allowed values.
var (
	Qualities    = []string{"best", "1080p", "720p", "480p", "360p", "audio_only"}
	AudioFormats = []string{"mp3", "aac", "flac", "opus", "wav"}
	Containers   = []string{"auto", "mp4", "mkv", "webm"}
)

// formats maps a quality to a yt-dlp format selector.
var formats = map[string]string{
	"best":  "bestvideo+bestaudio/best",
	"1080p": "bestvideo[height<=1080]+bestaudio/best[height<=1080]/best",
	"720p":  "bestvideo[height<=720]+bestaudio/best[height<=720]/best",
	"480p":  "bestvideo[height<=480]+bestaudio/best[height<=480]/best",
	"360p":  "bestvideo[height<=360]+bestaudio/best[height<=360]/best",
}

// WithDefaults fills in empty fields.
func (o Options) WithDefaults() Options {
	if o.Quality == "" {
		o.Quality = "best"
	}
	if o.AudioFormat == "" {
		o.AudioFormat = "mp3"
	}
	if o.Container == "" {
		o.Container = "auto"
	}
	return o
}

// Validate returns field errors keyed by the option's JSON name.
func (o Options) Validate() map[string]string {
	errs := map[string]string{}
	check := func(field, v string, allowed []string) {
		for _, a := range allowed {
			if v == a {
				return
			}
		}
		errs[field] = fmt.Sprintf("must be one of %v", allowed)
	}
	check("quality", o.Quality, Qualities)
	check("audio_format", o.AudioFormat, AudioFormats)
	check("container", o.Container, Containers)
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// AudioOnly reports whether the job extracts audio.
func (o Options) AudioOnly() bool { return o.Quality == "audio_only" }
