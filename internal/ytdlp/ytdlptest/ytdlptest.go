// Package ytdlptest provides a fake yt-dlp for tests. It is a POSIX shell
// script that checks the hardening options are present and then behaves
// according to the last path segment of the URL:
//
//	/ok          one file, progress lines, metadata
//	/badthumb    like /ok, but the thumbnail isn't an image
//	/playlist    three files with playlist metadata
//	/playlist-skip      entries 1 and 3 finish; entry 2 fails (an ERROR line
//	             that mentions the staging folder, leftover files), exit 1
//	/playlist-allfail   two ERROR lines, no file, exit 1
//	/playlist-toolarge  entry 1 finishes, entry 2 is over max-filesize
//	/partial     one file plus a leftover .part file
//	/toolarge    the max-filesize skip message, no file
//	/fail        an ERROR line that mentions the staging folder, exit 1
//	/unsupported "Unsupported URL", exit 1
//	/slow?pid=F  starts a child process, writes its PID to F, runs until killed
//	/wait?file=F waits until F exists, then saves one file
//	/fetch?url=U fetches U through --proxy with curl (SSRF tests)
//
// With --write-thumbnail it also handles thumbnails the way yt-dlp does:
// each entry's thumbnail is written next to its media and reported through
// the before_dl --print-to-file before the entry's first progress line, and
// moved to the "thumbnail:" --output template only when the entry finishes.
// An entry that fails or is too large leaves its thumbnail behind. The
// first entry's thumbnail is ThumbnailA, the others' ThumbnailB.
package ytdlptest

import (
	"os"
	"path/filepath"
	"testing"
)

// Version is what the fake prints for --version.
const Version = "2026.11.20"

// The fake's thumbnails are 32×32 PNGs. ThumbnailA is three quarters
// #c83c28 (left) and one quarter #2850b4; ThumbnailB is #30a050 only.
var (
	ThumbnailA = []string{"#c83c28", "#2850b4"}
	ThumbnailB = []string{"#30a050"}
)

// Script is the fake's source.
const Script = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "` + Version + `"; exit 0; fi
home="" info="" url="" proxy="" ignore=0 noexec=0
wthumb=0 thumbtmpl="" thumblist="" plthumb="unset"
while [ $# -gt 0 ]; do
	case "$1" in
	--ignore-config) ignore=1 ;;
	--no-exec) noexec=1 ;;
	--paths) shift; case "$1" in home:*) home="${1#home:}" ;; esac ;;
	--write-thumbnail) wthumb=1 ;;
	--output) shift; case "$1" in thumbnail:*) thumbtmpl="${1#thumbnail:}" ;; pl_thumbnail:*) plthumb="${1#pl_thumbnail:}" ;; esac ;;
	--print-to-file) shift; case "$1" in before_dl:*) shift; thumblist="$1" ;; *) shift; info="$1" ;; esac ;;
	--proxy) shift; proxy="$1" ;;
	--) shift; url="$1"; break ;;
	esac
	shift
done
if [ "$ignore" != 1 ] || [ "$noexec" != 1 ] || [ -z "$home" ] || [ -z "$info" ] || [ -z "$proxy" ] || [ -z "$url" ]; then
	echo "ERROR: fake yt-dlp: hardening options missing" >&2
	exit 2
fi
if [ "$(pwd)" != "$home" ]; then
	echo "ERROR: fake yt-dlp: not started in the staging folder" >&2
	exit 2
fi
# Without "pl_thumbnail:" yt-dlp would also save the playlist's thumbnail,
# under the default template: in the staging folder.
if [ "$wthumb" = 1 ] && { [ -z "$thumbtmpl" ] || [ -z "$thumblist" ] || [ -n "$plthumb" ]; }; then
	echo "ERROR: fake yt-dlp: thumbnail options incomplete" >&2
	exit 2
fi
pngA='\211PNG\015\012\032\012\000\000\000\015IHDR\000\000\000\040\000\000\000\040\010\002\000\000\000\374\030\355\243\000\000\0007IDATx\234b9a\243\301\100\015\220\040\322\003c\242\000\046\030\203V\140\324\202Q\013F\055\030\265\140\324\202Q\013F\055\030\265\140\324\202Q\013F\055\240\226\005\200\001\000\277\261\002o\052\030\025\241\000\000\000\000IEND\256B\140\202'
pngB='\211PNG\015\012\032\012\000\000\000\015IHDR\000\000\000\040\000\000\000\040\010\002\000\000\000\374\030\355\243\000\000\000\056IDATx\234b1X\020\300\100K\300\004c\214Z0j\301\250\005\243\026\214Z0j\301\250\005\243\026\214Z0j\301\250\005\203\335\002\300\000W\001\001c\203\203vj\000\000\000\000IEND\256B\140\202'
n=0
# thumb BASE DATA: the entry's thumbnail, next to its media, before the download.
thumb() {
	[ "$wthumb" = 1 ] || return 0
	n=$((n + 1))
	printf "$2" > "$1.png"
	mkdir -p "${thumblist%/*}"
	printf '["%s"]\n' "$1.png" >> "$thumblist"
}
# movethumb BASE: the thumbnail goes to the thumbnail template once the entry is done.
movethumb() {
	[ "$wthumb" = 1 ] || return 0
	d="${thumbtmpl%/*}"
	mkdir -p "$d"
	mv "$1.png" "$d/$(printf %05d "$n").png"
}
path="${url%%\?*}"
query=""
case "$url" in *\?*) query="${url#*\?}" ;; esac
case "$path" in
*/ok|*/badthumb)
	echo "[generic] Extracting URL: $url"
	case "$path" in
	*/ok) thumb "$home/Fake Video" "$pngA" ;;
	*) thumb "$home/Fake Video" 'not an image' ;;
	esac
	echo "VDLP-P downloading 0 22 NA NA NA NA NA"
	echo "VDLP-P downloading 11 22 NA 250.5 2 NA NA"
	echo "VDLP-P finished 22 22 NA NA NA NA NA"
	echo "[Merger] Merging formats into \"$home/Fake Video.mp4\""
	printf 'video-bytes-0123456789' > "$home/Fake Video.mp4"
	movethumb "$home/Fake Video"
	printf '{"id":"abc","title":"Fake Video","uploader":"Tester","duration":12.5,"webpage_url":"https://media.example/watch/abc","filepath":"%s"}\n' "$home/Fake Video.mp4" >> "$info"
	;;
*/playlist)
	for i in 1 2 3; do
		if [ "$i" = 1 ]; then thumb "$home/00$i - Track $i" "$pngA"; else thumb "$home/00$i - Track $i" "$pngB"; fi
		echo "VDLP-P downloading 50 100 NA NA NA $i 3"
		printf "track $i" > "$home/00$i - Track $i.mp3"
		movethumb "$home/00$i - Track $i"
		printf '{"id":"t%s","title":"Track %s","playlist_title":"Fake List","playlist_index":%s,"filepath":"x"}\n' "$i" "$i" "$i" >> "$info"
	done
	;;
*/playlist-skip)
	for i in 1 2 3; do
		if [ "$i" = 1 ]; then thumb "$home/00$i - Track $i" "$pngA"; else thumb "$home/00$i - Track $i" "$pngB"; fi
		echo "VDLP-P downloading 50 100 NA NA NA $i 3"
		if [ "$i" = 2 ]; then
			printf 'half' > "$home/002 - Track 2.f251.webm.part"
			printf 'video only' > "$home/002 - Track 2.f137.mp4"
			echo "ERROR: [youtube] t2: Private video (while writing $home/002 - Track 2.f251.webm.part)" >&2
			continue
		fi
		f="$home/00$i - Track $i.mp3"
		printf "track $i" > "$f"
		movethumb "$home/00$i - Track $i"
		printf '{"id":"t%s","title":"Track %s","playlist_title":"Fake List","playlist_index":%s,"filepath":"%s"}\n' "$i" "$i" "$i" "$f" >> "$info"
	done
	exit 1
	;;
*/playlist-allfail)
	echo "ERROR: [youtube] t1: Private video" >&2
	echo "ERROR: [youtube] t2: Video unavailable" >&2
	exit 1
	;;
*/playlist-toolarge)
	thumb "$home/001 - Track 1" "$pngA"
	f="$home/001 - Track 1.mp3"
	printf 'track 1' > "$f"
	movethumb "$home/001 - Track 1"
	printf '{"id":"t1","title":"Track 1","playlist_title":"Fake List","playlist_index":1,"filepath":"%s"}\n' "$f" >> "$info"
	thumb "$home/002 - Track 2" "$pngB"
	echo "[download] File is larger than max-filesize (2000 bytes > 1000 bytes). Aborting."
	;;
*/partial)
	printf 'clip' > "$home/Clip.webm"
	printf 'junk' > "$home/Clip.f137.mp4.part"
	printf '{"id":"c","title":"Clip"}\n' >> "$info"
	;;
*/toolarge)
	thumb "$home/Big Video" "$pngA"
	echo "[download] File is larger than max-filesize (2000 bytes > 1000 bytes). Aborting."
	;;
*/fail)
	echo "WARNING: something minor" >&2
	echo "ERROR: [generic] Unable to download webpage: HTTP Error 404: Not Found (while writing $home/x.part)" >&2
	exit 1
	;;
*/unsupported)
	echo "ERROR: Unsupported URL: $url" >&2
	exit 1
	;;
*/slow)
	echo "VDLP-P downloading 10 1000 NA NA NA NA NA"
	sleep 300 &
	echo $! > "${query#pid=}"
	wait
	;;
*/wait)
	thumb "$home/Waited" "$pngA"
	echo "VDLP-P downloading 10 1000 NA NA NA NA NA"
	f="${query#file=}"
	i=0
	while [ ! -e "$f" ]; do
		sleep 0.05
		i=$((i + 1))
		if [ $i -gt 400 ]; then echo "ERROR: fake yt-dlp: waited too long" >&2; exit 1; fi
	done
	printf 'waited' > "$home/Waited.mp4"
	movethumb "$home/Waited"
	printf '{"id":"w","title":"Waited"}\n' >> "$info"
	;;
*/fetch)
	if ! curl -sS -f -o /dev/null -x "$proxy" "${query#url=}" 2>/dev/null; then
		echo "ERROR: [generic] Unable to download webpage: Tunnel connection failed: 403 Forbidden" >&2
		exit 1
	fi
	printf 'fetched' > "$home/fetched.bin"
	;;
*)
	echo "ERROR: fake yt-dlp: unknown URL $url" >&2
	exit 1
	;;
esac
exit 0
`

// Binary writes the fake to a temporary folder and returns its path.
func Binary(t testing.TB) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(p, []byte(Script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}
