// Package auth signs users in with HTTP-only cookies: short-lived access tokens, and rotating single-use refresh
// tokens whose sessions live in Redis, with per-account token versions that revoke every session at once, password
// reset links, and rate limits.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"

	"golang.org/x/crypto/bcrypt"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/gqlerr"
)

// The cost of the bcrypt hashes.
const hashCost = 10

// Passwords hashes and checks passwords with bcrypt.
type Passwords struct {
	dummyOnce sync.Once
	dummy     []byte
}

// Hash is the bcrypt hash of a password of 8 characters to 72 bytes (bcrypt reads no more).
func (p *Passwords) Hash(password string) (string, error) {
	if len([]rune(password)) < 8 {
		return "", gqlerr.UserInput(gqlerr.PasswordTooShort)
	}

	if len(password) > 72 {
		return "", gqlerr.UserInput(gqlerr.PasswordTooLong)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), hashCost)

	return string(hash), err
}

// Compare is whether a password is the one of a hash.
func (p *Passwords) Compare(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// CompareDummy compares a password against the hash of a random one, made once, when there is no account, so that
// the comparison takes as long as for a real one. It is always false.
func (p *Passwords) CompareDummy(password string) bool {
	p.dummyOnce.Do(func() {
		random := make([]byte, 16)
		_, _ = rand.Read(random)
		p.dummy, _ = bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(random)), hashCost)
	})

	_ = bcrypt.CompareHashAndPassword(p.dummy, []byte(password))

	return false
}
