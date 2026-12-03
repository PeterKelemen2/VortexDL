package password

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// fastParams keep tests quick. DefaultParams are exercised once in TestHashDefault.
var fastParams = Params{MemoryKiB: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}

func TestHashDefault(t *testing.T) {
	h, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("hash %q doesn't use DefaultParams", h)
	}
	ok, rehash, err := Verify(h, "correct horse battery")
	if err != nil || !ok || rehash {
		t.Fatalf("Verify = %v, %v, %v; want true, false, nil", ok, rehash, err)
	}
}

func TestVerifyArgon2id(t *testing.T) {
	h, err := HashWith("s3cret-password", fastParams)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, err := Verify(h, "wrong-password!"); ok || err != nil {
		t.Fatalf("wrong password: ok=%v err=%v", ok, err)
	}
	ok, rehash, err := Verify(h, "s3cret-password")
	if !ok || err != nil {
		t.Fatalf("right password: ok=%v err=%v", ok, err)
	}
	if !rehash {
		t.Fatal("non-default parameters should ask for a rehash")
	}
	h2, _ := HashWith("s3cret-password", fastParams)
	if h == h2 {
		t.Fatal("two hashes of the same password are equal; salt is not random")
	}
}

// legacyHash reproduces the Python backend:
// bcrypt.hashpw(base64.b64encode(sha256(pw).digest()), gensalt()) -> "$2b$...".
func legacyHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword(legacyPrehash(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(h), "$2a$", "$2b$", 1)
}

func TestVerifyLegacyBcrypt(t *testing.T) {
	// Longer than bcrypt's 72-byte limit: the prehash must make it work.
	pw := strings.Repeat("Long-legacy-password-", 5)
	h := legacyHash(t, pw)
	ok, rehash, err := Verify(h, pw)
	if !ok || !rehash || err != nil {
		t.Fatalf("legacy hash: ok=%v rehash=%v err=%v; want true, true, nil", ok, rehash, err)
	}
	if ok, _, err := Verify(h, pw+"x"); ok || err != nil {
		t.Fatalf("legacy hash, wrong password: ok=%v err=%v", ok, err)
	}
	if got := len(legacyPrehash("x")); got != 44 {
		t.Fatalf("prehash length %d, want 44 like the Python backend", got)
	}
}

func TestVerifyRejectsGarbage(t *testing.T) {
	for _, h := range []string{
		"",
		"plaintext",
		"$argon2id$v=19$m=65536,t=3,p=2$onlyfour",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdHNhbHRzYWx0$a2V5a2V5a2V5a2V5a2V5a2V5",
		"$argon2id$v=19$m=99999999,t=3,p=2$c2FsdHNhbHRzYWx0$a2V5a2V5a2V5a2V5a2V5a2V5",
	} {
		if ok, _, err := Verify(h, "whatever"); ok || !errors.Is(err, ErrUnknownFormat) {
			t.Errorf("Verify(%q) = %v, %v; want false, ErrUnknownFormat", h, ok, err)
		}
	}
}

func TestPolicy(t *testing.T) {
	cases := []struct {
		pw   string
		code string
	}{
		{"short", "password_too_short"},
		{"elevenchars", "password_too_short"},
		{"twelve chars", ""},
		{"ÁrvíztűrőTük", ""}, // 12 code points, more bytes
		{strings.Repeat("a", 129), "password_too_long"},
		{"Password1234", "password_too_common"},
		{"zzzzzzzzzzzzzz", "password_too_common"},
		{string([]byte{0xff, 0xfe, 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j'}), "password_invalid"},
	}
	for _, c := range cases {
		err := CheckPolicy(c.pw)
		var pe *PolicyError
		switch {
		case c.code == "" && err != nil:
			t.Errorf("CheckPolicy(%q) = %v, want nil", c.pw, err)
		case c.code != "" && (!errors.As(err, &pe) || pe.Code != c.code):
			t.Errorf("CheckPolicy(%q) = %v, want code %s", c.pw, err, c.code)
		}
	}
}

func TestGenerate(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		pw, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		if len(pw) != GeneratedLength || CheckPolicy(pw) != nil || strings.ContainsAny(pw, "0O1lI") {
			t.Fatalf("bad generated password %q", pw)
		}
		if seen[pw] {
			t.Fatal("duplicate generated password")
		}
		seen[pw] = true
	}
}
