package pgp

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// yt-dlp's key and the signed checksum file of yt-dlp 2026.11.23.
var (
	realKeyFile = filepath.Join("..", "ytdlp", "manager", "yt-dlp-public.key")
	realSums    = filepath.Join("..", "ytdlp", "manager", "testdata", "SHA2-256SUMS")
	realSig     = filepath.Join("..", "ytdlp", "manager", "testdata", "SHA2-256SUMS.sig")
)

const realFingerprint = "ac0cbbe6848d6a873464af4e57cf65933b5a7581"

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func realKey(t *testing.T) *PublicKey {
	t.Helper()
	k, err := ReadArmoredPublicKey(readFile(t, realKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type testKey struct {
	priv *rsa.PrivateKey
	pub  *PublicKey
}

var testKeys = sync.OnceValue(func() [2]testKey {
	var out [2]testKey
	for i := range out {
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		out[i] = testKey{priv, NewPublicKey(&priv.PublicKey, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))}
	}
	return out
})

var (
	now     = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	created = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	data    = []byte("0123abcd  yt-dlp_linux\n")
)

func TestRealKey(t *testing.T) {
	k := realKey(t)
	if k.Fingerprint() != realFingerprint {
		t.Fatalf("fingerprint = %s, want %s (as gpg shows it)", k.Fingerprint(), realFingerprint)
	}
	if k.KeyID() != 0x57CF65933B5A7581 {
		t.Fatalf("key ID = %X", k.KeyID())
	}
	if k.pub.N.BitLen() != 4096 || k.pub.E != 65537 {
		t.Fatalf("key = %d bits, e = %d", k.pub.N.BitLen(), k.pub.E)
	}
}

func TestRealSignature(t *testing.T) {
	k := realKey(t)
	sums, sig := readFile(t, realSums), readFile(t, realSig)
	if err := Verify([]*PublicKey{k}, sums, sig, now); err != nil {
		t.Fatalf("yt-dlp's real signature: %v", err)
	}
	// Changing any byte of the signature must not give a valid signature,
	// except in the unhashed subpackets, which the signature doesn't cover.
	// The file has a 3-byte packet header.
	hashedEnd := 3 + 6 + int(binary.BigEndian.Uint16(sig[3+4:]))
	unhashedStart := hashedEnd + 2
	unhashedEnd := unhashedStart + int(binary.BigEndian.Uint16(sig[hashedEnd:]))
	for i := range sig {
		if i >= unhashedStart && i < unhashedEnd {
			continue
		}
		bad := bytes.Clone(sig)
		bad[i] ^= 0x01
		if err := Verify([]*PublicKey{k}, sums, bad, now); err == nil {
			t.Fatalf("signature with byte %d changed verifies", i)
		}
	}
	for i := range sums {
		bad := bytes.Clone(sums)
		bad[i] ^= 0x01
		if err := Verify([]*PublicKey{k}, bad, sig, now); !errors.Is(err, ErrSignature) {
			t.Fatalf("checksum file with byte %d changed: %v, want ErrSignature", i, err)
		}
	}
	if err := Verify(nil, sums, sig, now); !errors.Is(err, ErrSignature) {
		t.Fatalf("no keys: %v", err)
	}
	if err := Verify([]*PublicKey{testKeys()[0].pub}, sums, sig, now); !errors.Is(err, ErrSignature) {
		t.Fatalf("another key: %v", err)
	}
}

func TestRealSignatureArmored(t *testing.T) {
	sig := readFile(t, realSig)
	armored := "-----BEGIN PGP SIGNATURE-----\nComment: test\n\n" +
		wrap(base64.StdEncoding.EncodeToString(sig), 64) + "=abcd\n-----END PGP SIGNATURE-----\n"
	if err := Verify([]*PublicKey{realKey(t)}, readFile(t, realSums), []byte(armored), now); err != nil {
		t.Fatal(err)
	}
}

func wrap(s string, n int) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + "\r\n")
		s = s[n:]
	}
	b.WriteString(s + "\n")
	return b.String()
}

func TestSignRoundTrip(t *testing.T) {
	k := testKeys()
	sig, err := Sign(k[0].priv, k[0].pub, data, created)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify([]*PublicKey{k[1].pub, k[0].pub}, data, sig, now); err != nil {
		t.Fatalf("own signature: %v", err)
	}
	if err := Verify([]*PublicKey{k[1].pub}, data, sig, now); !errors.Is(err, ErrSignature) {
		t.Fatalf("other key: %v", err)
	}
	if err := Verify([]*PublicKey{k[0].pub}, append(bytes.Clone(data), 'x'), sig, now); !errors.Is(err, ErrSignature) {
		t.Fatalf("longer data: %v", err)
	}
	if err := Verify([]*PublicKey{k[0].pub}, data, append(bytes.Clone(sig), sig...), now); err == nil {
		t.Fatal("two signature packets accepted")
	}
	if err := Verify([]*PublicKey{k[0].pub}, data, sig[:len(sig)-1], now); err == nil {
		t.Fatal("truncated signature accepted")
	}
}

// subpackets builds hashed subpackets: creation time, then extra.
func subpackets(at time.Time, extra ...[]byte) []byte {
	b := []byte{5, subCreationTime}
	b = binary.BigEndian.AppendUint32(b, uint32(at.Unix()))
	for _, e := range extra {
		b = append(b, byte(len(e)))
		b = append(b, e...)
	}
	return b
}

func TestSignatureChecks(t *testing.T) {
	k := testKeys()[0]
	keys := []*PublicKey{k.pub}
	expiry := func(d time.Duration) []byte {
		return binary.BigEndian.AppendUint32([]byte{subExpirationTime}, uint32(d.Seconds()))
	}
	otherFP := append([]byte{subIssuerFingerprint, 4}, testKeys()[1].pub.fingerprint[:]...)
	cases := []struct {
		name    string
		hashed  []byte
		sigType byte
		hashID  byte
		ok      bool
	}{
		{"SHA-256", subpackets(created), sigTypeBinary, 8, true},
		{"SHA-384", subpackets(created), sigTypeBinary, 9, true},
		{"no issuer fingerprint", subpackets(created), sigTypeBinary, 10, true},
		{"not yet expired", subpackets(created, expiry(60*24*time.Hour)), sigTypeBinary, 10, true},
		{"unknown non-critical subpacket", subpackets(created, []byte{100, 1, 2}), sigTypeBinary, 10, true},
		{"SHA-1", subpackets(created), sigTypeBinary, 2, false},
		{"MD5", subpackets(created), sigTypeBinary, 1, false},
		{"text signature", subpackets(created), 0x01, 10, false},
		{"key certification", subpackets(created), 0x13, 10, false},
		{"expired", subpackets(created, expiry(24*time.Hour)), sigTypeBinary, 10, false},
		{"unknown critical subpacket", subpackets(created, []byte{0x80 | 100, 1}), sigTypeBinary, 10, false},
		{"names another issuer", subpackets(created, otherFP), sigTypeBinary, 10, false},
		{"older than the key", subpackets(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)), sigTypeBinary, 10, false},
		{"no creation time", []byte{}, sigTypeBinary, 10, false},
	}
	for _, c := range cases {
		sig, err := sign(k.priv, k.pub, data, c.hashed, c.sigType, c.hashID)
		if err != nil {
			t.Fatal(err)
		}
		if err := Verify(keys, data, sig, now); (err == nil) != c.ok {
			t.Errorf("%s: Verify = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestReadArmoredPublicKeyRejects(t *testing.T) {
	for name, in := range map[string]string{
		"empty":      "",
		"no armor":   "mQINBGP78C4BEAD0rF9z",
		"signature":  "-----BEGIN PGP SIGNATURE-----\n\niQ==\n-----END PGP SIGNATURE-----\n",
		"no end":     "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nmQ==\n",
		"bad base64": "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\n!!!!\n-----END PGP PUBLIC KEY BLOCK-----\n",
	} {
		if _, err := ReadArmoredPublicKey([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte{4, 0, 0, 0, 0, algoRSA}
	body = appendMPI(body, small.N.Bytes())
	body = appendMPI(body, []byte{1, 0, 1})
	if _, err := parsePublicKey(body); err == nil {
		t.Error("1024-bit key accepted")
	}
}

func TestPacketHeaders(t *testing.T) {
	body := bytes.Repeat([]byte{7}, 300)
	for name, hdr := range map[string][]byte{
		"old 1-byte length": {0x80 | 2<<2 | 0, 200},
		"old 2-byte length": {0x80 | 2<<2 | 1, 1, 44},
		"old 4-byte length": {0x80 | 2<<2 | 2, 0, 0, 1, 44},
		"new 1-byte length": {0xc0 | 2, 100},
		"new 2-byte length": {0xc0 | 2, 192, 108}, // (192-192)<<8 + 108 + 192 = 300
		"new 5-byte length": {0xc0 | 2, 255, 0, 0, 1, 44},
	} {
		n := map[string]int{"old 1-byte length": 200, "new 1-byte length": 100}[name]
		if n == 0 {
			n = 300
		}
		ps, err := readPackets(append(bytes.Clone(hdr), body[:n]...))
		if err != nil || len(ps) != 1 || ps[0].tag != 2 || len(ps[0].body) != n {
			t.Errorf("%s: %d packets, err %v", name, len(ps), err)
		}
	}
	for name, in := range map[string][]byte{
		"not a packet":  {0x00, 1, 2},
		"indeterminate": {0x80 | 2<<2 | 3, 1, 2},
		"partial":       {0xc0 | 2, 224, 1},
		"truncated":     {0xc0 | 2, 10, 1, 2},
		"huge":          {0xc0 | 2, 255, 0xff, 0xff, 0xff, 0xff, 1},
	} {
		if _, err := readPackets(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzVerify(f *testing.F) {
	k := testKeys()[0]
	sig, err := Sign(k.priv, k.pub, data, created)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sig)
	if real, err := os.ReadFile(realSig); err == nil {
		f.Add(real)
	}
	f.Fuzz(func(t *testing.T, sig []byte) {
		_ = Verify([]*PublicKey{k.pub}, data, sig, now) // must not panic
	})
}
