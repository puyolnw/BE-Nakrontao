// Package auth implements admin login, sessions and role checks.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// OWASP-recommended argon2id parameters (m=19 MiB, t=2, p=1).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
)

var (
	ErrPasswordPolicy = errors.New("password must be 10-128 characters")
	ErrPasswordEasy   = errors.New("password is too easy to guess")
)

// Each hash takes 19 MiB; a burst of logins must wait in line instead of exhausting memory.
var hashing = make(chan struct{}, 4)

func oneAtATime() func() {
	hashing <- struct{}{}
	return func() { <-hashing }
}

// tooEasy rejects digits only, very few different characters and the usual first guesses.
func tooEasy(pw string) bool {
	seen := map[rune]bool{}
	digits := true
	for _, r := range pw {
		seen[r] = true
		digits = digits && r >= '0' && r <= '9'
	}
	low := strings.ToLower(pw)
	return digits || len(seen) < 5 || strings.HasPrefix(low, "password") || strings.HasPrefix(low, "qwertyuiop") || strings.HasPrefix(low, "sinakhontao")
}

func HashPassword(pw string) (string, error) {
	if n := utf8.RuneCountInString(pw); n < 10 || n > 128 {
		return "", ErrPasswordPolicy
	}
	if tooEasy(pw) {
		return "", ErrPasswordEasy
	}
	defer oneAtATime()()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

func VerifyPassword(encoded, pw string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	defer oneAtATime()()
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
