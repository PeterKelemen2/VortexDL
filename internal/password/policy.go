package password

import (
	"bufio"
	"crypto/rand"
	_ "embed"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"
)

// Length limits, counted in characters (Unicode code points), as the Python
// backend counted them.
const (
	MinLength = 12
	MaxLength = 128
)

// PolicyError explains why a password was rejected. Code matches the API
// error codes in api/openapi.yaml.
type PolicyError struct {
	Code    string
	Message string
}

func (e *PolicyError) Error() string { return e.Message }

//go:embed common.txt
var commonList string

var common = loadCommon(commonList)

func loadCommon(s string) map[string]struct{} {
	m := map[string]struct{}{}
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m[strings.ToLower(line)] = struct{}{}
	}
	return m
}

// CheckPolicy returns a *PolicyError if pw may not be used. The rules follow
// NIST SP 800-63B: a length range and a list of common passwords, with no
// character-class rules.
func CheckPolicy(pw string) error {
	if !utf8.ValidString(pw) {
		return &PolicyError{"password_invalid", "Password must be valid UTF-8 text."}
	}
	n := utf8.RuneCountInString(pw)
	if n < MinLength {
		return &PolicyError{"password_too_short", fmt.Sprintf("Password must be at least %d characters.", MinLength)}
	}
	if n > MaxLength {
		return &PolicyError{"password_too_long", fmt.Sprintf("Password must be at most %d characters.", MaxLength)}
	}
	if _, bad := common[strings.ToLower(pw)]; bad || isSingleRepeatedChar(pw) {
		return &PolicyError{"password_too_common", "This password is too common. Choose a different one."}
	}
	return nil
}

func isSingleRepeatedChar(s string) bool {
	first, _ := utf8.DecodeRuneInString(s)
	for _, r := range s {
		if r != first {
			return false
		}
	}
	return true
}

// generateAlphabet leaves out characters that are easy to misread (0/O, 1/l/I).
const generateAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// GeneratedLength gives about 139 bits of entropy with generateAlphabet.
const GeneratedLength = 24

// Generate returns a random password of GeneratedLength characters.
func Generate() (string, error) {
	var b strings.Builder
	b.Grow(GeneratedLength)
	limit := big.NewInt(int64(len(generateAlphabet)))
	for range GeneratedLength {
		i, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("password: generate: %w", err)
		}
		b.WriteByte(generateAlphabet[i.Int64()])
	}
	return b.String(), nil
}
