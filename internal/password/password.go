// Package password hashes and verifies passwords and enforces the password policy.
//
// New hashes are argon2id in the PHC string format. Hashes written by the
// Python backend, bcrypt(base64(sha256(password))), still verify. After a
// successful login with one, the caller should store a new hash (NeedsRehash).
package password

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// Params are argon2id cost parameters.
type Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
	KeyLen    uint32
	SaltLen   uint32
}

// DefaultParams take roughly 100 ms on a typical home-server CPU.
var DefaultParams = Params{MemoryKiB: 64 * 1024, Time: 3, Threads: 2, KeyLen: 32, SaltLen: 16}

// ErrUnknownFormat means the stored hash is neither argon2id nor legacy bcrypt.
var ErrUnknownFormat = errors.New("password: unknown hash format")

// Each argon2id hash uses MemoryKiB of RAM. The semaphore bounds how many run
// at once, so a burst of logins can't exhaust memory.
var hashSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)))

// Hash returns an argon2id hash of pw with DefaultParams.
func Hash(pw string) (string, error) {
	return HashWith(pw, DefaultParams)
}

// HashWith returns an argon2id hash of pw with the given parameters.
func HashWith(pw string, p Params) (string, error) {
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: read salt: %w", err)
	}
	key := derive(pw, salt, p)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.MemoryKiB, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

func derive(pw string, salt []byte, p Params) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(pw), salt, p.Time, p.MemoryKiB, p.Threads, p.KeyLen)
}

// Verify checks pw against an encoded hash. needsRehash is true when the
// password matched but the hash should be replaced: it is a legacy bcrypt
// hash, or argon2id with parameters other than DefaultParams.
func Verify(encoded, pw string) (ok, needsRehash bool, err error) {
	switch {
	case strings.HasPrefix(encoded, "$argon2id$"):
		p, salt, key, err := parseArgon2id(encoded)
		if err != nil {
			return false, false, err
		}
		got := derive(pw, salt, p)
		if subtle.ConstantTimeCompare(got, key) != 1 {
			return false, false, nil
		}
		return true, p != DefaultParams, nil
	case strings.HasPrefix(encoded, "$2a$"), strings.HasPrefix(encoded, "$2b$"), strings.HasPrefix(encoded, "$2y$"):
		err := bcrypt.CompareHashAndPassword([]byte(encoded), legacyPrehash(pw))
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, false, nil
		}
		if err != nil {
			return false, false, fmt.Errorf("password: legacy hash: %w", err)
		}
		return true, true, nil
	default:
		return false, false, ErrUnknownFormat
	}
}

// legacyPrehash reproduces the Python backend's input to bcrypt:
// base64(sha256(password)), which is always 44 bytes and so under bcrypt's
// 72-byte limit.
func legacyPrehash(pw string) []byte {
	d := sha256.Sum256([]byte(pw))
	return []byte(base64.StdEncoding.EncodeToString(d[:]))
}

func parseArgon2id(encoded string) (Params, []byte, []byte, error) {
	// $argon2id$v=19$m=65536,t=3,p=2$<salt>$<key>
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 {
		return Params{}, nil, nil, fmt.Errorf("%w: malformed argon2id hash", ErrUnknownFormat)
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Params{}, nil, nil, fmt.Errorf("%w: unsupported argon2 version", ErrUnknownFormat)
	}
	var p Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &p.Threads); err != nil {
		return Params{}, nil, nil, fmt.Errorf("%w: bad argon2id parameters", ErrUnknownFormat)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return Params{}, nil, nil, fmt.Errorf("%w: bad salt", ErrUnknownFormat)
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return Params{}, nil, nil, fmt.Errorf("%w: bad key", ErrUnknownFormat)
	}
	// Refuse absurd parameters from a tampered row instead of allocating them.
	if p.MemoryKiB == 0 || p.MemoryKiB > 1<<20 || p.Time == 0 || p.Time > 16 || p.Threads == 0 ||
		len(salt) < 8 || len(key) < 16 || len(key) > 64 {
		return Params{}, nil, nil, fmt.Errorf("%w: argon2id parameters out of range", ErrUnknownFormat)
	}
	p.SaltLen = uint32(len(salt))
	p.KeyLen = uint32(len(key))
	return p, salt, key, nil
}
