#!/bin/sh
# Feature test matrix for VortexDL's minimal ffmpeg (docs/go-rewrite-plan.md
# §7). It runs in the Dockerfile's `ffmpeg-test` stage, and the final image
# depends on that stage, so a failure here fails the image build.
#
#  1. A FULL ffmpeg (Alpine's package, installed only in the test stage)
#     generates small inputs: separate H.264, VP9 and AV1 video, AAC and Opus
#     audio, HLS-style MPEG-TS, WebVTT and SRT subtitles, thumbnails.
#  2. The MINIMAL ffmpeg runs the commands yt-dlp's postprocessors issue for
#     every download option VortexDL offers (internal/ytdlp/options.go).
#  3. The MINIMAL ffprobe checks each output: streams present, codecs copied,
#     cover art attached, chapters and tags written.
#
# The quality option (best/1080p/...) only changes yt-dlp's format selection,
# not the ffmpeg commands, so the codec combinations below cover it.
#
# Usage: test-matrix.sh [WORKDIR [REPORT]]
# Environment: MIN_FFMPEG, MIN_FFPROBE (the binaries under test), FULL_FFMPEG
# (the generator), COMPONENTS (the components list used for the build).
# Exit status: 0 all passed, 1 a case failed, 2 the test inputs couldn't be
# made.
set -eu

MIN_FFMPEG=${MIN_FFMPEG:-/opt/ffmpeg/ffmpeg}
MIN_FFPROBE=${MIN_FFPROBE:-/opt/ffmpeg/ffprobe}
FULL_FFMPEG=${FULL_FFMPEG:-/usr/bin/ffmpeg}
COMPONENTS=${COMPONENTS:-$(dirname "$0")/components}
WORK=${1:-/tmp/ffmpeg-matrix}
REPORT=${2:-$WORK/report.txt}

abs() { case $1 in /*) echo "$1" ;; *) echo "$PWD/$1" ;; esac }
COMPONENTS=$(abs "$COMPONENTS")
WORK=$(abs "$WORK")
REPORT=$(abs "$REPORT")

die() {
    printf 'test-matrix: %s\n' "$*" >&2
    exit 2
}

[ -x "$MIN_FFMPEG" ] || die "minimal ffmpeg not found at $MIN_FFMPEG"
[ -x "$MIN_FFPROBE" ] || die "minimal ffprobe not found at $MIN_FFPROBE"
[ -x "$FULL_FFMPEG" ] || die "full ffmpeg not found at $FULL_FFMPEG (apk add ffmpeg)"
[ -r "$COMPONENTS" ] || die "components list not found at $COMPONENTS"
[ "$FULL_FFMPEG" != "$MIN_FFMPEG" ] || die "FULL_FFMPEG and MIN_FFMPEG are the same binary"

rm -rf "$WORK"
mkdir -p "$WORK/in" "$WORK/out" "$WORK/log"
cd "$WORK"

# --- case bookkeeping ----------------------------------------------------------

current=""
current_ok=1
passed=0
failed=0
passed_names=""
failed_names=""

# begin NAME DESCRIPTION: start a test case (and finish the previous one).
begin() {
    finish
    current=$1
    current_ok=1
    printf '%-28s %s\n' "$1" "$2"
}

finish() {
    [ -n "$current" ] || return 0
    if [ "$current_ok" = 1 ]; then
        passed=$((passed + 1))
        passed_names="$passed_names $current"
    else
        failed=$((failed + 1))
        failed_names="$failed_names $current"
    fi
    current=""
}

fail() {
    current_ok=0
    printf '    FAIL: %s\n' "$*"
}

indent() { sed 's/^/      | /'; }

# --- running the minimal ffmpeg like yt-dlp does --------------------------------

# ytdlp_ffmpeg OUTPUT ARGS...
# Mirrors yt-dlp's FFmpegPostProcessor.real_run_ffmpeg: "-y -loglevel
# repeat+info", then the inputs and options as the postprocessor builds them,
# then "-movflags +faststart" (yt-dlp adds it to every output) and the output
# path. yt-dlp prefixes every path with "file:", so the callers do too.
# -nostdin only keeps ffmpeg away from the build's stdin.
ytdlp_ffmpeg() {
    yf_out=$1
    shift
    yf_log=log/$current.log
    rm -f "$yf_out"
    if "$MIN_FFMPEG" -nostdin -y -loglevel repeat+info "$@" -movflags +faststart "file:$yf_out" >"$yf_log" 2>&1; then
        [ -s "$yf_out" ] || fail "ffmpeg exited 0 but $yf_out is empty"
    else
        yf_status=$?
        fail "minimal ffmpeg exited with status $yf_status; last lines of $WORK/$yf_log:"
        tail -n 20 "$yf_log" | indent
    fi
}

# --- checks with the minimal ffprobe --------------------------------------------

# streams FILE: one line per stream, e.g.
#   index=1|codec_name=png|codec_type=video|disposition:attached_pic=1|tag:filename=cover.png
streams() {
    "$MIN_FFPROBE" -v error \
        -show_entries 'stream=index,codec_type,codec_name:stream_disposition=attached_pic:stream_tags=language,mimetype,filename' \
        -of compact=p=0 "file:$1"
}

# expect_stream FILE TYPE CODEC [REGEX]: a TYPE stream with CODEC exists
# (and its line matches REGEX).
expect_stream() {
    [ "$current_ok" = 1 ] || return 0
    if ! es_list=$(streams "$1" 2>&1); then
        fail "ffprobe can't read $1:"
        printf '%s\n' "$es_list" | indent
        return 0
    fi
    es_match=$(printf '%s\n' "$es_list" |
        grep -E "(^|[|])codec_type=$2([|]|\$)" |
        grep -E "(^|[|])codec_name=$3([|]|\$)" |
        grep -E -- "${4:-.}" || true)
    if [ -z "$es_match" ]; then
        fail "$1: no $2 stream with codec $3${4:+ matching '$4'}; streams:"
        printf '%s\n' "$es_list" | indent
    fi
}

# expect_count FILE TYPE N: exactly N streams of TYPE.
expect_count() {
    [ "$current_ok" = 1 ] || return 0
    ec_n=$(streams "$1" 2>/dev/null | grep -cE "(^|[|])codec_type=$2([|]|\$)" || true)
    [ "$ec_n" = "$3" ] || fail "$1: expected $3 $2 stream(s), found $ec_n"
}

# expect_tag FILE REGEX: some stream line matches REGEX (attachments).
expect_tag() {
    [ "$current_ok" = 1 ] || return 0
    streams "$1" 2>/dev/null | grep -qE -- "$2" || {
        fail "$1: no stream matches '$2'; streams:"
        streams "$1" 2>&1 | indent
    }
}

# expect_format FILE GLOB: ffprobe's format_name matches GLOB.
expect_format() {
    [ "$current_ok" = 1 ] || return 0
    ef=$("$MIN_FFPROBE" -v error -show_entries format=format_name -of default=nw=1:nk=1 "file:$1" 2>&1 || true)
    # shellcheck disable=SC2254 # $2 is a pattern on purpose
    case $ef in
    $2) ;;
    *) fail "$1: container is '$ef', expected $2" ;;
    esac
}

# expect_title FILE TITLE: the title tag (file or stream level) is TITLE.
expect_title() {
    [ "$current_ok" = 1 ] || return 0
    "$MIN_FFPROBE" -v error -show_entries format_tags=title:stream_tags=title \
        -of default=nw=1:nk=1 "file:$1" 2>/dev/null | grep -qxF -- "$2" ||
        fail "$1: no title tag '$2'"
}

# expect_chapters FILE N: N chapters.
expect_chapters() {
    [ "$current_ok" = 1 ] || return 0
    ech=$("$MIN_FFPROBE" -v error -show_entries chapter=start_time -of csv=p=0 "file:$1" 2>/dev/null | grep -c . || true)
    [ "$ech" = "$2" ] || fail "$1: expected $2 chapters, found $ech"
}

# --- test inputs (full ffmpeg) ---------------------------------------------------

gen() {
    gen_name=$1
    shift
    "$FULL_FFMPEG" -hide_banner -nostdin -loglevel error -y "$@" >"log/gen-$gen_name.log" 2>&1 || {
        cat "log/gen-$gen_name.log" >&2
        die "the full ffmpeg could not generate test input '$gen_name'"
    }
}

full_has_encoder() {
    "$FULL_FFMPEG" -hide_banner -encoders 2>/dev/null | awk '{print $2}' | grep -qx -- "$1"
}

for enc in libx264 libvpx-vp9 aac libopus libmp3lame flac pcm_s16le libwebp mjpeg png; do
    full_has_encoder "$enc" || die "the full ffmpeg has no $enc encoder, needed for the test inputs"
done
# AV1: whichever encoder this Alpine architecture's ffmpeg has.
if full_has_encoder libsvtav1; then
    av1_enc=libsvtav1
    av1_opts="-c:v libsvtav1 -preset 12 -crf 50"
elif full_has_encoder libaom-av1; then
    av1_enc=libaom-av1
    av1_opts="-c:v libaom-av1 -usage realtime -cpu-used 8 -crf 50 -b:v 0"
elif full_has_encoder librav1e; then
    av1_enc=librav1e
    av1_opts="-c:v librav1e -speed 10 -qp 200"
else
    die "the full ffmpeg has no AV1 encoder (libsvtav1, libaom-av1 or librav1e)"
fi

echo "Generating test inputs with $("$FULL_FFMPEG" -version | head -n 1) (AV1: $av1_enc)"

VSRC=testsrc2=size=160x96:rate=25:duration=2
ASRC44=sine=frequency=440:sample_rate=44100:duration=2
ASRC48=sine=frequency=440:sample_rate=48000:duration=2
TSRC=testsrc2=size=320x180:rate=1

# Separate video and audio streams, as sites serve them (YouTube: H.264 and
# AV1 in mp4, VP9 in webm, AAC in m4a, Opus in webm). Short keyframe
# interval, as in real streams, so "-ss" with stream copy keeps video.
gen video-h264 -f lavfi -i "$VSRC" -c:v libx264 -preset ultrafast -g 10 -pix_fmt yuv420p in/video-h264.mp4
gen video-vp9 -f lavfi -i "$VSRC" -c:v libvpx-vp9 -deadline realtime -cpu-used 8 -b:v 200k -pix_fmt yuv420p in/video-vp9.webm
# shellcheck disable=SC2086 # split the encoder options on purpose
gen video-av1 -f lavfi -i "$VSRC" $av1_opts -pix_fmt yuv420p in/video-av1.mp4
gen audio-aac -f lavfi -i "$ASRC44" -c:a aac -b:a 96k in/audio-aac.m4a
gen audio-opus -f lavfi -i "$ASRC48" -c:a libopus -b:a 64k in/audio-opus.webm

# Already-merged files for the later postprocessors, made with the full
# ffmpeg so a merge failure doesn't cascade into every other case.
gen muxed-mp4 -i in/video-h264.mp4 -i in/audio-aac.m4a -map 0:v -map 1:a -c copy in/muxed.mp4
gen muxed-mkv -i in/muxed.mp4 -c copy in/muxed.mkv
gen muxed-webm -i in/video-vp9.webm -i in/audio-opus.webm -map 0:v -map 1:a -c copy in/muxed.webm

# HLS: yt-dlp's hlsnative downloader concatenates MPEG-TS segments into a
# file named after the format's extension (.mp4), with ADTS AAC audio.
gen hls-av -i in/video-h264.mp4 -i in/audio-aac.m4a -map 0:v -map 1:a -c copy -f mpegts in/hls-av.mp4
gen hls-audio -i in/audio-aac.m4a -c copy -f mpegts in/hls-audio.mp4

# Audio files after extraction, for metadata and thumbnail embedding.
gen song-mp3 -f lavfi -i "$ASRC44" -c:a libmp3lame -b:a 128k in/song.mp3
gen song-opus -f lavfi -i "$ASRC48" -c:a libopus -b:a 64k in/song.opus
gen song-flac -f lavfi -i "$ASRC44" -c:a flac in/song.flac
gen song-wav -f lavfi -i "$ASRC44" -c:a pcm_s16le in/song.wav

# Thumbnails: YouTube serves WebP (and JPEG).
gen thumb-webp -f lavfi -i "$TSRC" -frames:v 1 -c:v libwebp in/thumb.webp
gen thumb-png -f lavfi -i "$TSRC" -frames:v 1 -update 1 in/thumb.png
gen thumb-jpg -f lavfi -i "$TSRC" -frames:v 1 -update 1 in/thumb.jpg

cat >in/en.vtt <<'EOF'
WEBVTT

00:00:00.000 --> 00:00:01.000
Hello from the VortexDL test matrix

00:00:01.000 --> 00:00:02.000
Second cue
EOF

cat >in/de.srt <<'EOF'
1
00:00:00,000 --> 00:00:01,000
Hallo

2
00:00:01,000 --> 00:00:02,000
Zweiter Eintrag
EOF

# The FFMETADATA file FFmpegMetadataPP writes for --embed-chapters.
cat >in/chapters.meta <<'EOF'
;FFMETADATA1
[CHAPTER]
TIMEBASE=1/1000
START=0
END=1000
title=Intro
[CHAPTER]
TIMEBASE=1/1000
START=1000
END=2000
title=Main part
EOF

echo
echo "Minimal build: $("$MIN_FFMPEG" -version | head -n 1)"
echo

# --- 1. the binaries ---------------------------------------------------------------

# yt-dlp runs "ffmpeg -bsfs" and "ffprobe -version" to detect the version and
# features (setts decides how FFmpegFixupTimestampPP works).
begin version "ffmpeg/ffprobe run; version and -bsfs as yt-dlp reads them"
"$MIN_FFMPEG" -version 2>&1 | head -n 1 | grep -q '^ffmpeg version' || fail "ffmpeg -version"
"$MIN_FFPROBE" -version 2>&1 | head -n 1 | grep -q '^ffprobe version' || fail "ffprobe -version"
bsfs=$("$MIN_FFMPEG" -hide_banner -bsfs 2>&1 || true)
for b in aac_adtstoasc setts mjpeg2jpeg; do
    printf '%s\n' "$bsfs" | grep -qx -- "$b" || fail "'ffmpeg -bsfs' doesn't list $b"
done

# Networking is compiled out: only file and pipe exist, so ffmpeg can't be
# used to reach anything the SSRF guard would block.
begin no-network "only the file and pipe protocols exist"
protocols=$("$MIN_FFMPEG" -hide_banner -protocols 2>&1 | sed -e '/:$/d' -e 's/^[[:space:]]*//' -e '/^$/d' | sort -u)
for p in $protocols; do
    case $p in
    file | pipe) ;;
    *) fail "unexpected protocol: $p" ;;
    esac
done
printf '%s\n' "$protocols" | grep -qx file || fail "file protocol missing"
"$MIN_FFMPEG" -nostdin -hide_banner -i http://127.0.0.1:9/x >log/no-network.log 2>&1 &&
    fail "opening an http:// URL succeeded"
grep -qi 'protocol not found' log/no-network.log || {
    fail "opening an http:// URL did not fail with 'Protocol not found':"
    indent <log/no-network.log
}

# Every component from the components list is in the binary (parsers can't
# be listed from the command line; the cases below use them).
begin components "every listed component is present"
while read -r kind names; do
    case $kind in '' | '#'* | protocol | parser) continue ;; esac
    for name in $names; do
        query=$name
        # Some configure names differ from the run-time names: the
        # image_png_pipe demuxer is called png_pipe, the movtext codec mov_text.
        case $kind:$name in
        demuxer:image_*_pipe) query=${name#image_} ;;
        decoder:movtext | encoder:movtext) query=mov_text ;;
        esac
        help=$("$MIN_FFMPEG" -hide_banner -h "$kind=$query" 2>&1 || true)
        # A codec that ffmpeg knows but that wasn't built prints "Codec 'x' is
        # known to FFmpeg, but no encoders for it are available".
        if [ -z "$help" ] || printf '%s\n' "$help" | grep -qiE "^unknown|not recognized|but no (en|de)coders"; then
            fail "$kind $name is missing"
        fi
    done
done <"$COMPONENTS"

# --- 2. ffprobe calls yt-dlp makes ------------------------------------------------

# FFmpegPostProcessor.get_metadata_object, used by FFmpegFixupM3u8PP to see
# that an HLS download is really MPEG-TS.
begin probe-json "ffprobe -show_format -show_streams -print_format json"
"$MIN_FFPROBE" -hide_banner -show_format -show_streams -print_format json "file:in/hls-av.mp4" >log/probe-json.out 2>&1 ||
    fail "ffprobe json failed"
grep -q '"format_name": "mpegts"' log/probe-json.out || fail "HLS input not detected as mpegts"

# FFmpegPostProcessor.get_audio_codec (merger and audio extraction).
begin probe-audio-codec "ffprobe -show_streams (get_audio_codec)"
"$MIN_FFPROBE" -show_streams "file:in/audio-opus.webm" >log/probe-audio-codec.out 2>&1 || fail "ffprobe -show_streams failed"
grep -qx 'codec_name=opus' log/probe-audio-codec.out || fail "codec_name=opus not reported"
grep -qx 'codec_type=audio' log/probe-audio-codec.out || fail "codec_type=audio not reported"

# --- 3. FFmpegMergerPP: separate video + audio, stream copy --------------------
# yt-dlp: -i video -i audio -c copy -map 0:v:0 -map 1:a:0
# Container "auto" lets yt-dlp choose: mp4 when both parts are mp4-family,
# webm when both are webm, otherwise mkv.

merge() { # NAME DESCRIPTION OUT VIDEO AUDIO VCODEC ACODEC FORMAT_GLOB [EXTRA...]
    m_out=$3 m_v=$4 m_a=$5 m_vc=$6 m_ac=$7 m_fmt=$8
    begin "$1" "$2"
    shift 8
    ytdlp_ffmpeg "$m_out" -i "file:$m_v" -i "file:$m_a" -c copy -map 0:v:0 -map 1:a:0 "$@"
    expect_format "$m_out" "$m_fmt"
    expect_stream "$m_out" video "$m_vc"
    expect_stream "$m_out" audio "$m_ac"
}

MP4='mov,mp4,*'
MKV='matroska,webm'

merge merge-mp4-h264-aac "mp4 / auto: H.264 + AAC" out/merge-h264-aac.mp4 in/video-h264.mp4 in/audio-aac.m4a h264 aac "$MP4"
merge merge-mp4-av1-aac "mp4 / auto: AV1 + AAC" out/merge-av1-aac.mp4 in/video-av1.mp4 in/audio-aac.m4a av1 aac "$MP4"
merge merge-mp4-vp9-opus "mp4: VP9 + Opus" out/merge-vp9-opus.mp4 in/video-vp9.webm in/audio-opus.webm vp9 opus "$MP4"
merge merge-mp4-av1-opus "mp4: AV1 + Opus" out/merge-av1-opus.mp4 in/video-av1.mp4 in/audio-opus.webm av1 opus "$MP4"
merge merge-webm-vp9-opus "webm / auto: VP9 + Opus" out/merge-vp9-opus.webm in/video-vp9.webm in/audio-opus.webm vp9 opus "$MKV"
merge merge-webm-av1-opus "webm: AV1 + Opus" out/merge-av1-opus.webm in/video-av1.mp4 in/audio-opus.webm av1 opus "$MKV"
merge merge-mkv-h264-aac "mkv: H.264 + AAC" out/merge-h264-aac.mkv in/video-h264.mp4 in/audio-aac.m4a h264 aac "$MKV"
merge merge-mkv-vp9-aac "mkv / auto (mixed): VP9 + AAC" out/merge-vp9-aac.mkv in/video-vp9.webm in/audio-aac.m4a vp9 aac "$MKV"
merge merge-mkv-av1-opus "mkv / auto (mixed): AV1 + Opus" out/merge-av1-opus.mkv in/video-av1.mp4 in/audio-opus.webm av1 opus "$MKV"
merge merge-mkv-h264-opus "mkv: H.264 + Opus" out/merge-h264-opus.mkv in/video-h264.mp4 in/audio-opus.webm h264 opus "$MKV"
# Audio from an HLS (m3u8) format is ADTS in MPEG-TS; yt-dlp adds the bsf.
merge merge-mp4-hls-audio "mp4: H.264 + HLS AAC (-bsf:a:0 aac_adtstoasc)" out/merge-hls-audio.mp4 in/video-h264.mp4 in/hls-audio.mp4 h264 aac "$MP4" -bsf:a:0 aac_adtstoasc

# --- 4. Fixups -------------------------------------------------------------------
# FFmpegFixupPostProcessor._fixup: -i in <stream_copy_opts> <fixup opts> out,
# stream_copy_opts = -map 0 -dn -ignore_unknown [-c copy]

# FFmpegFixupM3u8PP: hlsnative output (MPEG-TS in a .mp4) into real mp4.
begin fixup-m3u8 "FFmpegFixupM3u8PP: MPEG-TS -> mp4, aac_adtstoasc"
ytdlp_ffmpeg out/fixup-m3u8.mp4 -i file:in/hls-av.mp4 -map 0 -dn -ignore_unknown -c copy -f mp4 -bsf:a aac_adtstoasc
expect_format out/fixup-m3u8.mp4 "$MP4"
expect_stream out/fixup-m3u8.mp4 video h264
expect_stream out/fixup-m3u8.mp4 audio aac

# FFmpegFixupM4aPP: DASH m4a into a normal mp4 container.
begin fixup-m4a "FFmpegFixupM4aPP: -f mp4"
ytdlp_ffmpeg out/fixup-m4a.m4a -i file:in/audio-aac.m4a -map 0 -dn -ignore_unknown -c copy -f mp4
expect_stream out/fixup-m4a.m4a audio aac

# FFmpegFixupStretchedPP: set the display aspect ratio without re-encoding.
begin fixup-stretched "FFmpegFixupStretchedPP: -aspect"
ytdlp_ffmpeg out/fixup-stretched.mp4 -i file:in/muxed.mp4 -map 0 -dn -ignore_unknown -c copy -aspect 16:9
expect_stream out/fixup-stretched.mp4 video h264

# FFmpegFixupTimestampPP (ffmpeg with setts): websocket downloads.
begin fixup-timestamp "FFmpegFixupTimestampPP: -bsf setts"
ytdlp_ffmpeg out/fixup-timestamp.mp4 -i file:in/muxed.mp4 -c copy -bsf setts=ts=TS-STARTPTS -map 0 -dn -ignore_unknown -ss 0.001
expect_stream out/fixup-timestamp.mp4 video h264
expect_stream out/fixup-timestamp.mp4 audio aac

# --- 5. FFmpegExtractAudioPP (quality "audio_only", each audio format) ------
# yt-dlp: -i in -vn -acodec <codec> <quality opts> out. The default
# --audio-quality 5 becomes -q:a 5.0 for libmp3lame and -q:a 2.05 for aac.
# Without a conversion yt-dlp copies (-acodec copy).

extract() { # NAME DESCRIPTION IN OUT CODEC FORMAT_GLOB ARGS...
    x_in=$3 x_out=$4 x_codec=$5 x_fmt=$6
    begin "$1" "$2"
    shift 6
    ytdlp_ffmpeg "$x_out" -i "file:$x_in" -vn "$@"
    expect_format "$x_out" "$x_fmt"
    expect_stream "$x_out" audio "$x_codec"
    expect_count "$x_out" video 0
}

extract extract-mp3 "mp3: Opus -> libmp3lame" in/audio-opus.webm out/extract.mp3 mp3 mp3 -acodec libmp3lame -q:a 5.0
extract extract-mp3-from-video "mp3: from a muxed file (format fallback 'best')" in/muxed.mp4 out/extract-video.mp3 mp3 mp3 -acodec libmp3lame -q:a 5.0
# yt-dlp's "aac" target is ADTS (-f adts); the file extension has differed
# between yt-dlp versions (.aac or .m4a), so both containers are checked.
extract extract-aac "aac: Opus -> aac (.aac, ADTS)" in/audio-opus.webm out/extract.aac aac aac -acodec aac -q:a 2.05
extract extract-aac-m4a "aac: Opus -> aac (.m4a)" in/audio-opus.webm out/extract-aac.m4a aac "$MP4" -acodec aac -q:a 2.05
extract extract-aac-copy "aac: copy AAC out of mp4 (-f adts)" in/muxed.mp4 out/extract-copy.aac aac aac -acodec copy -f adts
extract extract-flac "flac: Opus -> flac" in/audio-opus.webm out/extract.flac flac flac -acodec flac
extract extract-opus "opus: AAC -> libopus" in/audio-aac.m4a out/extract.opus opus ogg -acodec libopus
extract extract-opus-copy "opus: copy Opus out of webm" in/audio-opus.webm out/extract-copy.opus opus ogg -acodec copy
extract extract-wav "wav: Opus -> pcm_s16le" in/audio-opus.webm out/extract.wav pcm_s16le wav

# --- 6. FFmpegMetadataPP (--embed-metadata --embed-chapters) ----------------
# yt-dlp: -i in -i in.meta <-map 0 -dn -ignore_unknown -c copy> -map_metadata 1
#         -metadata key=value ... -metadata:s:N language=...
# For m4a: -map 0 -dn -ignore_unknown -vn -acodec copy (no -c copy).

TITLE=VortexDL-matrix
META="-metadata title=$TITLE -metadata date=20260101 -metadata description=matrix -metadata synopsis=matrix -metadata purl=https://example.invalid/watch -metadata comment=https://example.invalid/watch -metadata artist=VortexDL"

metadata() { # NAME DESCRIPTION IN OUT CHAPTERS(yes|no) COPYOPTS...
    md_in=$3 md_out=$4 md_ch=$5
    begin "$1" "$2"
    shift 5
    # shellcheck disable=SC2086 # $META is a list of arguments
    ytdlp_ffmpeg "$md_out" -i "file:$md_in" -i file:in/chapters.meta "$@" -map_metadata 1 $META -metadata:s:0 language=eng
    expect_title "$md_out" "$TITLE"
    if [ "$md_ch" = yes ]; then expect_chapters "$md_out" 2; fi
}

COPY="-map 0 -dn -ignore_unknown -c copy"
# shellcheck disable=SC2086
{
    metadata meta-mp4 "mp4: tags + chapters" in/muxed.mp4 out/meta.mp4 yes $COPY
    metadata meta-mkv "mkv: tags + chapters" in/muxed.mkv out/meta.mkv yes $COPY
    metadata meta-webm "webm: tags + chapters" in/muxed.webm out/meta.webm yes $COPY
    metadata meta-mp3 "mp3: ID3 tags + chapters" in/song.mp3 out/meta.mp3 yes $COPY
    metadata meta-m4a "m4a: tags + chapters" in/audio-aac.m4a out/meta.m4a yes -map 0 -dn -ignore_unknown -vn -acodec copy
    metadata meta-opus "opus: tags" in/song.opus out/meta.opus no $COPY
    metadata meta-flac "flac: tags" in/song.flac out/meta.flac no $COPY
    metadata meta-wav "wav: tags" in/song.wav out/meta.wav no $COPY
}

# --- 7. FFmpegEmbedSubtitlePP (--write-subs --embed-subs) ---------------------
# yt-dlp: -i video -i sub1 -i sub2 -map 0 -dn -ignore_unknown -c copy
#         [-c:s mov_text for mp4] -map -0:s -map 1:0 -metadata:s:s:0 language=..
# webm only takes WebVTT subtitles.

begin subs-mp4 "mp4: WebVTT + SRT -> mov_text"
ytdlp_ffmpeg out/subs.mp4 -i file:in/muxed.mp4 -i file:in/en.vtt -i file:in/de.srt \
    -map 0 -dn -ignore_unknown -c copy -c:s mov_text -map -0:s \
    -map 1:0 -metadata:s:s:0 language=eng -map 2:0 -metadata:s:s:1 language=deu
expect_count out/subs.mp4 subtitle 2
expect_stream out/subs.mp4 subtitle mov_text 'language=eng'
expect_stream out/subs.mp4 subtitle mov_text 'language=deu'
expect_stream out/subs.mp4 video h264

begin subs-mkv "mkv: WebVTT + SRT, copied"
ytdlp_ffmpeg out/subs.mkv -i file:in/muxed.mkv -i file:in/en.vtt -i file:in/de.srt \
    -map 0 -dn -ignore_unknown -c copy -map -0:s \
    -map 1:0 -metadata:s:s:0 language=eng -map 2:0 -metadata:s:s:1 language=deu
expect_stream out/subs.mkv subtitle webvtt 'language=eng'
expect_stream out/subs.mkv subtitle subrip 'language=deu'

begin subs-webm "webm: WebVTT, copied"
ytdlp_ffmpeg out/subs.webm -i file:in/muxed.webm -i file:in/en.vtt \
    -map 0 -dn -ignore_unknown -c copy -map -0:s -map 1:0 -metadata:s:s:0 language=eng
expect_stream out/subs.webm subtitle webvtt 'language=eng'
expect_stream out/subs.webm video vp9

# --- 8. Thumbnails (--embed-thumbnail) ------------------------------------------
# FFmpegThumbnailsConvertorPP.convert_thumbnail: -f image2 -pattern_type none
# -i thumb.webp -update 1 [-bsf:v mjpeg2jpeg for jpg] out. EmbedThumbnailPP
# converts anything but jpg/png to png, except for mkv.

begin thumb-webp-png "convert WebP -> PNG"
ytdlp_ffmpeg out/thumb.png -f image2 -pattern_type none -i file:in/thumb.webp -update 1
expect_stream out/thumb.png video png

begin thumb-webp-jpg "convert WebP -> JPEG (mjpeg2jpeg)"
ytdlp_ffmpeg out/thumb.jpg -f image2 -pattern_type none -i file:in/thumb.webp -update 1 -bsf:v mjpeg2jpeg
expect_stream out/thumb.jpg video mjpeg

# EmbedThumbnailPP, mp3: ID3v2 APIC frame.
for img in png jpg; do
    codec=png
    [ "$img" = jpg ] && codec=mjpeg
    begin "thumb-mp3-$img" "mp3: attach $img cover (ID3 APIC)"
    ytdlp_ffmpeg "out/thumb-$img.mp3" -i file:in/song.mp3 -i "file:in/thumb.$img" \
        -c copy -map 0:0 -map 1:0 -write_id3v1 1 -id3v2_version 3 \
        -metadata:s:1 'title="Album cover"' -metadata:s:1 'comment=Cover (front)'
    expect_stream "out/thumb-$img.mp3" audio mp3
    expect_stream "out/thumb-$img.mp3" video "$codec" 'attached_pic=1'
done

# EmbedThumbnailPP, mp4/m4a with ffmpeg (yt-dlp tries mutagen first, and the
# standalone yt-dlp build bundles mutagen; this is the fallback).
begin thumb-mp4 "mp4: attach PNG cover (-disposition attached_pic)"
ytdlp_ffmpeg out/thumb.mp4 -i file:in/muxed.mp4 -i file:in/thumb.png \
    -map 0 -dn -ignore_unknown -c copy -c:s mov_text -map 1 -disposition:2 attached_pic
expect_stream out/thumb.mp4 video h264
expect_stream out/thumb.mp4 audio aac
expect_stream out/thumb.mp4 video png 'attached_pic=1'

begin thumb-m4a "m4a: attach JPEG cover"
ytdlp_ffmpeg out/thumb.m4a -i file:in/audio-aac.m4a -i file:in/thumb.jpg \
    -map 0 -dn -ignore_unknown -c copy -c:s mov_text -map 1 -disposition:1 attached_pic
expect_stream out/thumb.m4a audio aac
expect_stream out/thumb.m4a video mjpeg 'attached_pic=1'

# EmbedThumbnailPP, mkv: the thumbnail is attached as a file, unconverted.
begin thumb-mkv "mkv: attach WebP as a Matroska attachment"
ytdlp_ffmpeg out/thumb.mkv -i file:in/muxed.mkv -map 0 -dn -ignore_unknown -c copy \
    -attach file:in/thumb.webp -metadata:s:2 mimetype=image/webp -metadata:s:2 filename=cover.webp
expect_stream out/thumb.mkv video h264
expect_tag out/thumb.mkv 'tag:filename=cover[.]webp'

finish

# --- summary --------------------------------------------------------------------

echo
if [ "$failed" -gt 0 ]; then
    echo "FFMPEG FEATURE MATRIX FAILED: $failed failed, $passed passed."
    echo "Failed:$failed_names"
    echo "Logs are in $WORK/log. A failing case usually means a component is"
    echo "missing from docker/ffmpeg/components."
    exit 1
fi

echo "ffmpeg feature matrix: all $passed cases passed."
{
    echo "VortexDL minimal ffmpeg: feature test matrix passed ($passed cases)"
    "$MIN_FFMPEG" -version | head -n 1
    echo "Test inputs made with: $("$FULL_FFMPEG" -version | head -n 1) (AV1 encoder: $av1_enc)"
    echo
    printf '%s\n' $passed_names
} >"$REPORT"
