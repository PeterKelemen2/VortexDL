// Package ytdlp runs yt-dlp as a subprocess. Arguments are built only from
// the enumerated download options, never from user-supplied flags.
package ytdlp

import (
	"fmt"
	"strings"
)

// Options are the user's download choices (DownloadOptions in the API).
type Options struct {
	Quality        string `json:"quality"`
	AudioFormat    string `json:"audio_format"`
	AudioQuality   string `json:"audio_quality"`
	Container      string `json:"container"`
	EmbedSubtitles bool   `json:"embed_subtitles"`
	EmbedMetadata  bool   `json:"embed_metadata"`
	EmbedThumbnail bool   `json:"embed_thumbnail"`
	AllowPlaylist  bool   `json:"allow_playlist"`
}

// Allowed values.
var (
	Qualities      = []string{"best", "2160p", "1080p", "720p", "480p", "360p", "audio_only"}
	AudioFormats   = []string{"original", "mp3", "aac", "opus", "flac", "wav"}
	AudioQualities = []string{"best", "320k", "256k", "192k", "128k"}
	Containers     = []string{"auto", "mp4", "mkv", "webm"}
)

// formats maps a quality to a yt-dlp format selector.
var formats = map[string]string{
	"best":  "bestvideo+bestaudio/best",
	"2160p": "bestvideo[height<=2160]+bestaudio/best[height<=2160]/best",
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
	if o.AudioQuality == "" {
		o.AudioQuality = "best"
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
	check("audio_quality", o.AudioQuality, AudioQualities)
	check("container", o.Container, Containers)
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// AudioOnly reports whether the job extracts audio.
func (o Options) AudioOnly() bool { return o.Quality == "audio_only" }

// lossyAudio are the audio formats that are encoded at a bitrate. The
// others are copied as they are (original) or lossless (flac, wav).
var lossyAudio = map[string]bool{"mp3": true, "aac": true, "opus": true}

// audioArgs returns the yt-dlp arguments that extract the audio. "original"
// keeps the site's own stream ("--audio-format best"): no conversion, so no
// quality loss. A source already in the chosen codec is copied too, and then
// the bitrate does not apply.
func (o Options) audioArgs() []string {
	format := o.AudioFormat
	if format == "original" {
		format = "best"
	}
	a := []string{"--format", "bestaudio/best", "--extract-audio", "--audio-format", format}
	if !lossyAudio[o.AudioFormat] {
		return a
	}
	// yt-dlp reads a number over 10 as a bitrate in kbit/s and 0 to 10 as
	// a VBR level, 0 the best. ffmpeg's libopus has no VBR level, so its
	// "best" is a high bitrate instead of the encoder's 96k default.
	q := "0"
	switch {
	case o.AudioQuality != "best" && o.AudioQuality != "":
		q = strings.ToUpper(o.AudioQuality)
	case o.AudioFormat == "opus":
		q = "192K"
	}
	return append(a, "--audio-quality", q)
}
