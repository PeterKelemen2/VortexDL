// Package pgp verifies detached OpenPGP signatures (RFC 4880, RFC 9580),
// limited to what yt-dlp's releases use: a version 4 RSA key and a version 4
// signature over a binary document, with SHA-256, SHA-384 or SHA-512.
//
// Trust comes from the caller pinning a key's fingerprint, not from the key
// file: user IDs and self-signatures in a key block are skipped.
package pgp

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	_ "crypto/sha256" // registers SHA-256 for crypto.Hash
	_ "crypto/sha512" // registers SHA-384 and SHA-512
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"strings"
	"time"
)

// Packet tags.
const (
	tagSignature = 2
	tagPublicKey = 6
)

// Public key algorithms: RSA (encrypt or sign) and RSA (sign only).
const (
	algoRSA     = 1
	algoRSASign = 3
)

// Signature subpacket types.
const (
	subCreationTime      = 2
	subExpirationTime    = 3
	subIssuerKeyID       = 16
	subIssuerFingerprint = 33
)

// sigTypeBinary is a signature of a binary document.
const sigTypeBinary = 0x00

// minRSABits is the smallest RSA key accepted.
const minRSABits = 2048

var hashes = map[byte]crypto.Hash{
	8:  crypto.SHA256,
	9:  crypto.SHA384,
	10: crypto.SHA512,
}

// ErrSignature means the signature is well formed but does not verify with
// any of the keys.
var ErrSignature = errors.New("pgp: signature does not verify with a trusted key")

// PublicKey is a version 4 RSA public key.
type PublicKey struct {
	pub         *rsa.PublicKey
	created     time.Time
	fingerprint [20]byte
}

// Fingerprint returns the key's version 4 fingerprint in lower-case hex.
func (k *PublicKey) Fingerprint() string { return hex.EncodeToString(k.fingerprint[:]) }

// KeyID returns the key's ID: the last 8 bytes of the fingerprint.
func (k *PublicKey) KeyID() uint64 { return binary.BigEndian.Uint64(k.fingerprint[12:]) }

// NewPublicKey makes a version 4 key from an RSA public key, created at t.
func NewPublicKey(pub *rsa.PublicKey, created time.Time) *PublicKey {
	body := []byte{4}
	body = binary.BigEndian.AppendUint32(body, uint32(created.Unix()))
	body = append(body, algoRSA)
	body = appendMPI(body, pub.N.Bytes())
	body = appendMPI(body, big.NewInt(int64(pub.E)).Bytes())
	k, err := parsePublicKey(body)
	if err != nil {
		panic(err) // only for keys smaller than minRSABits
	}
	return k
}

// ReadArmoredPublicKey reads the first public key in an armored key block,
// as `gpg --export --armor` writes it.
func ReadArmoredPublicKey(armored []byte) (*PublicKey, error) {
	b, err := dearmor(armored, "PGP PUBLIC KEY BLOCK")
	if err != nil {
		return nil, err
	}
	packets, err := readPackets(b)
	if err != nil {
		return nil, err
	}
	if len(packets) == 0 || packets[0].tag != tagPublicKey {
		return nil, errors.New("pgp: key block does not start with a public key")
	}
	return parsePublicKey(packets[0].body)
}

func parsePublicKey(body []byte) (*PublicKey, error) {
	if len(body) < 6 || body[0] != 4 {
		return nil, errors.New("pgp: only version 4 keys are supported")
	}
	created := time.Unix(int64(binary.BigEndian.Uint32(body[1:5])), 0)
	if algo := body[5]; algo != algoRSA && algo != algoRSASign {
		return nil, fmt.Errorf("pgp: key algorithm %d is not RSA", algo)
	}
	n, rest, err := readMPI(body[6:])
	if err != nil {
		return nil, err
	}
	e, rest, err := readMPI(rest)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("pgp: extra data after the RSA key")
	}
	if len(e) > 4 {
		return nil, errors.New("pgp: RSA exponent too large")
	}
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if pub.N.BitLen() < minRSABits {
		return nil, fmt.Errorf("pgp: RSA key has %d bits, need at least %d", pub.N.BitLen(), minRSABits)
	}
	if pub.E < 3 || pub.E&1 == 0 {
		return nil, errors.New("pgp: invalid RSA exponent")
	}
	// The v4 fingerprint is SHA-1 over 0x99, the two-byte body length and
	// the body.
	h := sha1.New()
	h.Write([]byte{0x99, byte(len(body) >> 8), byte(len(body))})
	h.Write(body)
	k := &PublicKey{pub: pub, created: created}
	h.Sum(k.fingerprint[:0])
	return k, nil
}

// Verify checks that sig, a detached signature (binary or armored) holding
// exactly one signature packet, is a valid signature of data by one of keys
// at time now.
func Verify(keys []*PublicKey, data, sig []byte, now time.Time) error {
	if bytes.HasPrefix(bytes.TrimSpace(sig), []byte("-----BEGIN")) {
		var err error
		if sig, err = dearmor(sig, "PGP SIGNATURE"); err != nil {
			return err
		}
	}
	packets, err := readPackets(sig)
	if err != nil {
		return err
	}
	if len(packets) != 1 || packets[0].tag != tagSignature {
		return errors.New("pgp: want exactly one signature packet")
	}
	s, err := parseSignature(packets[0].body)
	if err != nil {
		return err
	}
	if s.expires > 0 && now.After(s.created.Add(s.expires)) {
		return errors.New("pgp: signature has expired")
	}

	h := s.hash.New()
	h.Write(data)
	h.Write(s.hashedPart)
	// Trailer: version, 0xff, and the length of the hashed part.
	h.Write([]byte{4, 0xff})
	h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(s.hashedPart))))
	digest := h.Sum(nil)
	if !bytes.Equal(digest[:2], s.left16[:]) {
		return ErrSignature
	}

	for _, k := range keys {
		if s.issuerFP != nil && !bytes.Equal(s.issuerFP, k.fingerprint[:]) {
			continue
		}
		if s.created.Before(k.created) {
			continue // made before the key existed
		}
		size := k.pub.Size()
		if len(s.value) > size {
			continue
		}
		padded := make([]byte, size)
		copy(padded[size-len(s.value):], s.value)
		if rsa.VerifyPKCS1v15(k.pub, s.hash, digest, padded) == nil {
			return nil
		}
	}
	return ErrSignature
}

type signature struct {
	hash       crypto.Hash
	hashedPart []byte // version through the hashed subpackets
	created    time.Time
	expires    time.Duration // 0: never
	issuerFP   []byte        // nil when the signature doesn't name one
	left16     [2]byte
	value      []byte
}

func parseSignature(body []byte) (*signature, error) {
	if len(body) < 6 || body[0] != 4 {
		return nil, errors.New("pgp: only version 4 signatures are supported")
	}
	if body[1] != sigTypeBinary {
		return nil, fmt.Errorf("pgp: signature type 0x%02x is not a binary document signature", body[1])
	}
	if algo := body[2]; algo != algoRSA && algo != algoRSASign {
		return nil, fmt.Errorf("pgp: signature algorithm %d is not RSA", algo)
	}
	s := &signature{}
	var ok bool
	if s.hash, ok = hashes[body[3]]; !ok {
		return nil, fmt.Errorf("pgp: hash algorithm %d is not supported", body[3])
	}
	hashedLen := int(binary.BigEndian.Uint16(body[4:6]))
	if len(body) < 6+hashedLen+2 {
		return nil, errTruncated
	}
	s.hashedPart = body[:6+hashedLen]
	if err := s.readSubpackets(body[6 : 6+hashedLen]); err != nil {
		return nil, err
	}
	if s.created.IsZero() {
		return nil, errors.New("pgp: signature has no creation time")
	}

	// The unhashed subpackets are not covered by the signature; only the
	// hashed ones are trusted, so they are skipped.
	rest := body[6+hashedLen:]
	unhashedLen := int(binary.BigEndian.Uint16(rest))
	if len(rest) < 2+unhashedLen+2 {
		return nil, errTruncated
	}
	rest = rest[2+unhashedLen:]
	copy(s.left16[:], rest)
	value, rest, err := readMPI(rest[2:])
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("pgp: extra data after the signature")
	}
	s.value = value
	return s, nil
}

func (s *signature) readSubpackets(b []byte) error {
	for len(b) > 0 {
		var n, hdr int
		switch o := b[0]; {
		case o < 192:
			n, hdr = int(o), 1
		case o < 255:
			if len(b) < 2 {
				return errTruncated
			}
			n, hdr = (int(o)-192)<<8+int(b[1])+192, 2
		default:
			if len(b) < 5 {
				return errTruncated
			}
			n, hdr = int(binary.BigEndian.Uint32(b[1:5])), 5
		}
		if n < 1 || n > len(b)-hdr {
			return errTruncated
		}
		typ, data := b[hdr]&0x7f, b[hdr+1:hdr+n]
		critical := b[hdr]&0x80 != 0
		b = b[hdr+n:]

		switch typ {
		case subCreationTime:
			if len(data) != 4 {
				return errors.New("pgp: bad creation time subpacket")
			}
			s.created = time.Unix(int64(binary.BigEndian.Uint32(data)), 0)
		case subExpirationTime:
			if len(data) != 4 {
				return errors.New("pgp: bad expiration time subpacket")
			}
			s.expires = time.Duration(binary.BigEndian.Uint32(data)) * time.Second
		case subIssuerFingerprint:
			if len(data) != 21 || data[0] != 4 {
				return errors.New("pgp: bad issuer fingerprint subpacket")
			}
			s.issuerFP = data[1:]
		case subIssuerKeyID:
			// The fingerprint, or trying each key, identifies the issuer.
		default:
			if critical {
				return fmt.Errorf("pgp: unknown critical subpacket %d", typ)
			}
		}
	}
	return nil
}

var errTruncated = errors.New("pgp: truncated data")

type packet struct {
	tag  byte
	body []byte
}

// readPackets splits b into packets, in the old or the new header format.
// Partial body lengths and indeterminate lengths are not supported: keys and
// signatures don't use them.
func readPackets(b []byte) ([]packet, error) {
	var out []packet
	for len(b) > 0 {
		ctb := b[0]
		if ctb&0x80 == 0 {
			return nil, errors.New("pgp: not an OpenPGP packet")
		}
		var tag byte
		var n uint64
		var hdr int
		if ctb&0x40 != 0 { // new format
			tag = ctb & 0x3f
			if len(b) < 2 {
				return nil, errTruncated
			}
			switch o := b[1]; {
			case o < 192:
				n, hdr = uint64(o), 2
			case o < 224:
				if len(b) < 3 {
					return nil, errTruncated
				}
				n, hdr = uint64(int(o)-192)<<8+uint64(b[2])+192, 3
			case o == 255:
				if len(b) < 6 {
					return nil, errTruncated
				}
				n, hdr = uint64(binary.BigEndian.Uint32(b[2:6])), 6
			default:
				return nil, errors.New("pgp: partial body lengths are not supported")
			}
		} else { // old format
			tag = (ctb >> 2) & 0x0f
			switch ctb & 3 {
			case 0:
				if len(b) < 2 {
					return nil, errTruncated
				}
				n, hdr = uint64(b[1]), 2
			case 1:
				if len(b) < 3 {
					return nil, errTruncated
				}
				n, hdr = uint64(binary.BigEndian.Uint16(b[1:3])), 3
			case 2:
				if len(b) < 5 {
					return nil, errTruncated
				}
				n, hdr = uint64(binary.BigEndian.Uint32(b[1:5])), 5
			default:
				return nil, errors.New("pgp: indeterminate packet lengths are not supported")
			}
		}
		if n > uint64(len(b)-hdr) {
			return nil, errTruncated
		}
		out = append(out, packet{tag: tag, body: b[hdr : hdr+int(n)]})
		b = b[hdr+int(n):]
	}
	return out, nil
}

// readMPI reads a multiprecision integer: a two-byte bit count, then the
// big-endian bytes.
func readMPI(b []byte) (value, rest []byte, err error) {
	if len(b) < 2 {
		return nil, nil, errTruncated
	}
	bits := int(binary.BigEndian.Uint16(b))
	n := (bits + 7) / 8
	if bits == 0 || len(b)-2 < n {
		return nil, nil, errTruncated
	}
	return b[2 : 2+n], b[2+n:], nil
}

func appendMPI(b, value []byte) []byte {
	value = bytes.TrimLeft(value, "\x00")
	n := len(value) * 8
	if len(value) > 0 {
		n -= 8 - bits.Len8(value[0])
	}
	b = binary.BigEndian.AppendUint16(b, uint16(n))
	return append(b, value...)
}

// dearmor decodes ASCII armor of the given type ("PGP SIGNATURE"). The
// CRC-24 line is not checked: a corrupted block fails the key pin or the
// signature check anyway.
func dearmor(armored []byte, blockType string) ([]byte, error) {
	begin := "-----BEGIN " + blockType + "-----"
	end := "-----END " + blockType + "-----"
	s := string(armored)
	i := strings.Index(s, begin)
	if i < 0 {
		return nil, fmt.Errorf("pgp: no %q armor", blockType)
	}
	s = s[i+len(begin):]
	j := strings.Index(s, end)
	if j < 0 {
		return nil, fmt.Errorf("pgp: %q armor has no end line", blockType)
	}
	lines := strings.Split(s[:j], "\n")[1:] // [0] is the rest of the BEGIN line
	var body strings.Builder
	headers := true
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if headers {
			if line == "" {
				headers = false
				continue
			}
			if strings.Contains(line, ": ") {
				continue // an armor header such as "Comment: ..."
			}
			headers = false
		}
		if strings.HasPrefix(line, "=") {
			break // the CRC-24 line
		}
		body.WriteString(line)
	}
	b, err := base64.StdEncoding.DecodeString(body.String())
	if err != nil {
		return nil, fmt.Errorf("pgp: %q armor: %w", blockType, err)
	}
	return b, nil
}

// Sign makes a detached binary signature of data with SHA-512, the way
// yt-dlp's releases are signed. Tests use it to sign fixtures.
func Sign(priv *rsa.PrivateKey, key *PublicKey, data []byte, created time.Time) ([]byte, error) {
	var hashed []byte
	hashed = append(hashed, 5, subCreationTime)
	hashed = binary.BigEndian.AppendUint32(hashed, uint32(created.Unix()))
	hashed = append(hashed, 22, subIssuerFingerprint, 4)
	hashed = append(hashed, key.fingerprint[:]...)
	return sign(priv, key, data, hashed, sigTypeBinary, 10)
}

// sign signs data with the given hashed subpackets, signature type and hash
// algorithm ID.
func sign(priv *rsa.PrivateKey, key *PublicKey, data, hashed []byte, sigType, hashID byte) ([]byte, error) {
	hash, ok := hashes[hashID]
	if !ok {
		hash = crypto.SHA512 // tests of unsupported IDs: any valid value will do
	}
	body := []byte{4, sigType, algoRSA, hashID}
	body = binary.BigEndian.AppendUint16(body, uint16(len(hashed)))
	body = append(body, hashed...)

	h := hash.New()
	h.Write(data)
	h.Write(body)
	h.Write([]byte{4, 0xff})
	h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(body))))
	digest := h.Sum(nil)
	value, err := rsa.SignPKCS1v15(nil, priv, hash, digest)
	if err != nil {
		return nil, err
	}

	unhashed := []byte{9, subIssuerKeyID}
	unhashed = binary.BigEndian.AppendUint64(unhashed, key.KeyID())
	body = binary.BigEndian.AppendUint16(body, uint16(len(unhashed)))
	body = append(body, unhashed...)
	body = append(body, digest[:2]...)
	body = appendMPI(body, value)

	// A new-format packet header with a five-byte length.
	out := []byte{0xc0 | tagSignature, 255}
	out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
	return append(out, body...), nil
}
