package manager

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/pgp"
)

// publicKey is yt-dlp's release signing key, from public.key in the yt-dlp
// repository (unchanged since March 2023).
//
//go:embed yt-dlp-public.key
var publicKey []byte

// publicKeyFingerprint pins the embedded key, so a mistaken edit of the file
// fails loudly instead of trusting another key.
const publicKeyFingerprint = "ac0cbbe6848d6a873464af4e57cf65933b5a7581"

// DefaultKeyRing returns yt-dlp's signing key.
func DefaultKeyRing() ([]*pgp.PublicKey, error) {
	k, err := pgp.ReadArmoredPublicKey(publicKey)
	if err != nil {
		return nil, fmt.Errorf("embedded yt-dlp key: %w", err)
	}
	if k.Fingerprint() != publicKeyFingerprint {
		return nil, fmt.Errorf("embedded yt-dlp key: unexpected fingerprint")
	}
	return []*pgp.PublicKey{k}, nil
}

// verifySignature checks a detached signature (binary or armored) of data.
func verifySignature(kr []*pgp.PublicKey, data, sig []byte) error {
	return pgp.Verify(kr, data, sig, time.Now())
}

// checksumFor finds the SHA-256 of name in a SHA2-256SUMS file
// ("<hex>  <name>" per line, as sha256sum writes it).
func checksumFor(sums []byte, name string) ([]byte, bool) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		hash, file, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if !ok {
			continue
		}
		file = strings.TrimPrefix(strings.TrimSpace(file), "*") // binary-mode marker
		if file != name {
			continue
		}
		sum, err := hex.DecodeString(hash)
		if err != nil || len(sum) != 32 {
			return nil, false
		}
		return sum, true
	}
	return nil, false
}
