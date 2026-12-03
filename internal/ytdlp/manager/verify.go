package manager

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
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
func DefaultKeyRing() (openpgp.EntityList, error) {
	kr, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(publicKey))
	if err != nil {
		return nil, fmt.Errorf("embedded yt-dlp key: %w", err)
	}
	if len(kr) != 1 || hex.EncodeToString(kr[0].PrimaryKey.Fingerprint) != publicKeyFingerprint {
		return nil, fmt.Errorf("embedded yt-dlp key: unexpected fingerprint")
	}
	return kr, nil
}

// verifySignature checks a detached signature (binary or armored) of data.
func verifySignature(kr openpgp.KeyRing, data, sig []byte) error {
	var err error
	if bytes.HasPrefix(bytes.TrimSpace(sig), []byte("-----BEGIN")) {
		_, err = openpgp.CheckArmoredDetachedSignature(kr, bytes.NewReader(data), bytes.NewReader(sig), nil)
	} else {
		_, err = openpgp.CheckDetachedSignature(kr, bytes.NewReader(data), bytes.NewReader(sig), nil)
	}
	return err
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
