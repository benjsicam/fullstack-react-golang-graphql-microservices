package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// TokenTTL is how long tokens last.
const TokenTTL = 30 * time.Minute

// Claims are what a token says: its account (sub), the account's token version it was issued under (ver), and for a
// refresh token its session (fam) and itself (jti).
type Claims struct {
	jwt.RegisteredClaims
	User    string `json:"user,omitempty"`
	Version int    `json:"ver"`
	Family  string `json:"fam,omitempty"`
}

// Signer signs and verifies one kind of token (access or refresh) with HS256.
type Signer struct {
	secret   []byte
	issuer   string
	audience string
	now      func() time.Time
}

// NewSigner is a signer of tokens with a secret, an issuer and an audience.
func NewSigner(secret, issuer, audience string) *Signer {
	return &Signer{secret: []byte(secret), issuer: issuer, audience: audience, now: time.Now}
}

// Sign signs claims, adding the issuer, the audience, the issue time and the expiry.
func (s *Signer) Sign(claims Claims) (string, time.Time, error) {
	now := s.now()
	expires := now.Add(TokenTTL)

	claims.Issuer = s.issuer
	if s.audience != "" {
		claims.Audience = jwt.ClaimStrings{s.audience}
	}

	claims.IssuedAt = jwt.NewNumericDate(now)
	claims.ExpiresAt = jwt.NewNumericDate(expires)

	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)

	return token, expires, err
}

// Verify is the claims of a token that is signed with the secret, not expired, and of the issuer and audience.
func (s *Signer) Verify(token string) (*Claims, error) {
	if token == "" {
		return nil, errors.New("no token")
	}

	options := []jwt.ParserOption{jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(s.now)}
	if s.issuer != "" {
		options = append(options, jwt.WithIssuer(s.issuer))
	}

	if s.audience != "" {
		options = append(options, jwt.WithAudience(s.audience))
	}

	claims := &Claims{}

	if _, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return s.secret, nil }, options...); err != nil {
		return nil, err
	}

	if claims.Subject == "" {
		return nil, errors.New("no subject")
	}

	return claims, nil
}

func newID() string {
	return uuid.NewString()
}
