// Package ytdlptest provides a fake yt-dlp for tests. It is a POSIX shell
// script that checks the hardening options are present and then behaves
// according to the last path segment of the URL:
//
//	/ok          one file, progress lines, metadata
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
package ytdlptest

import (
	"os"
	"path/filepath"
	"testing"
)

// Version is what the fake prints for --version.
const Version = "2026.11.20"

// Script is the fake's source.
const Script = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "` + Version + `"; exit 0; fi
home="" info="" url="" proxy="" ignore=0 noexec=0
while [ $# -gt 0 ]; do
	case "$1" in
	--ignore-config) ignore=1 ;;
	--no-exec) noexec=1 ;;
	--paths) shift; case "$1" in home:*) home="${1#home:}" ;; esac ;;
	--print-to-file) shift; shift; info="$1" ;;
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
path="${url%%\?*}"
query=""
case "$url" in *\?*) query="${url#*\?}" ;; esac
case "$path" in
*/ok)
	echo "[generic] Extracting URL: $url"
	echo "VDLP-P downloading 0 22 NA NA NA NA NA"
	echo "VDLP-P downloading 11 22 NA 250.5 2 NA NA"
	echo "VDLP-P finished 22 22 NA NA NA NA NA"
	echo "[Merger] Merging formats into \"$home/Fake Video.mp4\""
	printf 'video-bytes-0123456789' > "$home/Fake Video.mp4"
	printf '{"id":"abc","title":"Fake Video","uploader":"Tester","duration":12.5,"webpage_url":"https://media.example/watch/abc","filepath":"%s"}\n' "$home/Fake Video.mp4" >> "$info"
	;;
*/playlist)
	for i in 1 2 3; do
		echo "VDLP-P downloading 50 100 NA NA NA $i 3"
		printf "track $i" > "$home/00$i - Track $i.mp3"
		printf '{"id":"t%s","title":"Track %s","playlist_title":"Fake List","playlist_index":%s,"filepath":"x"}\n' "$i" "$i" "$i" >> "$info"
	done
	;;
*/playlist-skip)
	for i in 1 2 3; do
		echo "VDLP-P downloading 50 100 NA NA NA $i 3"
		if [ "$i" = 2 ]; then
			printf 'half' > "$home/002 - Track 2.f251.webm.part"
			printf 'video only' > "$home/002 - Track 2.f137.mp4"
			echo "ERROR: [youtube] t2: Private video (while writing $home/002 - Track 2.f251.webm.part)" >&2
			continue
		fi
		f="$home/00$i - Track $i.mp3"
		printf "track $i" > "$f"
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
	f="$home/001 - Track 1.mp3"
	printf 'track 1' > "$f"
	printf '{"id":"t1","title":"Track 1","playlist_title":"Fake List","playlist_index":1,"filepath":"%s"}\n' "$f" >> "$info"
	echo "[download] File is larger than max-filesize (2000 bytes > 1000 bytes). Aborting."
	;;
*/partial)
	printf 'clip' > "$home/Clip.webm"
	printf 'junk' > "$home/Clip.f137.mp4.part"
	printf '{"id":"c","title":"Clip"}\n' >> "$info"
	;;
*/toolarge)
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
	echo "VDLP-P downloading 10 1000 NA NA NA NA NA"
	f="${query#file=}"
	i=0
	while [ ! -e "$f" ]; do
		sleep 0.05
		i=$((i + 1))
		if [ $i -gt 400 ]; then echo "ERROR: fake yt-dlp: waited too long" >&2; exit 1; fi
	done
	printf 'waited' > "$home/Waited.mp4"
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
