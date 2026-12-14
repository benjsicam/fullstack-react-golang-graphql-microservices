package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestPasswords(t *testing.T) {
	p := &Passwords{}

	hash, err := p.Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}

	if !p.Compare("correct horse battery", hash) || p.Compare("wrong horse battery", hash) {
		t.Fatal("compare")
	}

	if p.CompareDummy("anything") {
		t.Fatal("the dummy hash matched")
	}

	for _, bad := range []string{"short", strings.Repeat("é", 37)} {
		if _, err := p.Hash(bad); err == nil {
			t.Errorf("hashed %q", bad)
		}
	}
}

func TestTokens(t *testing.T) {
	signer := NewSigner("secret", "issuer", "audience")

	token, expires, err := signer.Sign(Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "user-id"}, Version: 3})
	if err != nil {
		t.Fatal(err)
	}

	if time.Until(expires) > TokenTTL || time.Until(expires) < TokenTTL-time.Minute {
		t.Fatalf("expires %v", expires)
	}

	claims, err := signer.Verify(token)
	if err != nil || claims.Subject != "user-id" || claims.Version != 3 {
		t.Fatalf("claims %+v, %v", claims, err)
	}

	for name, other := range map[string]*Signer{
		"secret":   NewSigner("other", "issuer", "audience"),
		"issuer":   NewSigner("secret", "other", "audience"),
		"audience": NewSigner("secret", "issuer", "other"),
	} {
		if _, err := other.Verify(token); err == nil {
			t.Errorf("verified with another %s", name)
		}
	}

	expired := NewSigner("secret", "issuer", "audience")
	expired.now = func() time.Time { return time.Now().Add(TokenTTL + time.Minute) }

	if _, err := expired.Verify(token); err == nil {
		t.Fatal("verified an expired token")
	}
}
