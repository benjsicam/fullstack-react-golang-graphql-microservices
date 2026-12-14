package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/gqlerr"
)

// KeyPrefix prefixes every key the gateway keeps in Redis.
const KeyPrefix = "gateway:"

// The prefixes of the Redis keys of the auth state.
const (
	tokenVersionPrefix   = KeyPrefix + "token-version:"
	refreshSessionPrefix = KeyPrefix + "refresh:"
	passwordResetPrefix  = KeyPrefix + "password-reset:"
	rateLimitPrefix      = KeyPrefix + "ratelimit:"
)

// TokenVersions is a version per account, carried by its access and refresh tokens (the ver claim). Raising it makes
// every token issued before invalid at once, on every replica: all sessions are revoked. Accounts start at version 0,
// so only accounts whose tokens were revoked have a key. The key does not expire: if it did, the version would go back
// to 0 while tokens with the higher one were still in use.
type TokenVersions struct {
	redis redis.UniversalClient
}

// Current is the account's token version.
func (t *TokenVersions) Current(ctx context.Context, userID string) (int, error) {
	value, err := t.redis.Get(ctx, tokenVersionPrefix+userID).Int()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}

	return value, err
}

// RevokeAll revokes every token of the account, and returns the version of the tokens issued from now on.
func (t *TokenVersions) RevokeAll(ctx context.Context, userID string) (int, error) {
	value, err := t.redis.Incr(ctx, tokenVersionPrefix+userID).Result()

	return int(value), err
}

// Moves a session to its next token, only if the token presented is its current one. Any other token of the session
// is one that was already used: a copy, possibly stolen, so the whole session is revoked.
var rotateScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if current == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
  return 1
end
if current then redis.call('DEL', KEYS[1]) end
return 0
`)

// RefreshSessions is the server-side state of refresh tokens. A login starts a session (the token's fam claim), which
// holds the id (jti) of its one valid refresh token. Refreshing replaces that token with a new one; logging out
// deletes the session. A key expires with its token.
type RefreshSessions struct {
	redis redis.UniversalClient
}

// Start starts a session with its first token.
func (r *RefreshSessions) Start(ctx context.Context, session, tokenID string, ttl time.Duration) error {
	return r.redis.Set(ctx, refreshSessionPrefix+session, tokenID, ttl).Err()
}

// Rotate is whether tokenID was the session's current token, now replaced by nextTokenID. If not, the session is
// revoked.
func (r *RefreshSessions) Rotate(ctx context.Context, session, tokenID, nextTokenID string, ttl time.Duration) (bool, error) {
	result, err := rotateScript.Run(ctx, r.redis, []string{refreshSessionPrefix + session}, tokenID, nextTokenID, ttl.Milliseconds()).Int()

	return result == 1, err
}

// Revoke ends a session.
func (r *RefreshSessions) Revoke(ctx context.Context, session string) error {
	return r.redis.Del(ctx, refreshSessionPrefix+session).Err()
}

// PasswordResetTTL is how long a password reset link works.
const PasswordResetTTL = 30 * time.Minute

// Uses up a token: deletes the account's reset key if it holds the token's hash, and says whether it did.
var consumeScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  local ttl = redis.call('PTTL', KEYS[1])
  redis.call('DEL', KEYS[1])
  if ttl < 1 then ttl = 1 end
  return ttl
end
return 0
`)

// PasswordResets are password reset tokens, in Redis so that every gateway replica knows them. A token is the
// account's id and 256 random bits, sent only in the mail: Redis keeps its SHA-256, so that a copy of Redis does not
// give working links. Each account has one key, which holds its one valid token: a new request replaces the previous
// link. A token works once, for PasswordResetTTL.
type PasswordResets struct {
	redis redis.UniversalClient
	url   *url.URL
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Create creates the account's reset token, replacing any earlier one, and returns the link to send it in.
func (p *PasswordResets) Create(ctx context.Context, userID string) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}

	token := userID + "." + base64.RawURLEncoding.EncodeToString(random)

	if err := p.redis.Set(ctx, passwordResetPrefix+userID, hashToken(token), PasswordResetTTL).Err(); err != nil {
		return "", err
	}

	link := *p.url
	query := link.Query()
	query.Set("token", token)
	link.RawQuery = query.Encode()

	return link.String(), nil
}

// Consume uses up a token: it returns its account and how long the token had left, or "" if the token is unknown,
// expired, replaced or already used. Atomic, so that two requests cannot both use one token.
func (p *PasswordResets) Consume(ctx context.Context, token string) (string, time.Duration, error) {
	separator := strings.LastIndex(token, ".")
	if separator <= 0 {
		return "", 0, nil
	}

	userID := token[:separator]

	ttl, err := consumeScript.Run(ctx, p.redis, []string{passwordResetPrefix + userID}, hashToken(token)).Int64()
	if err != nil || ttl <= 0 {
		return "", 0, err
	}

	return userID, time.Duration(ttl) * time.Millisecond, nil
}

// Restore gives back a token that Consume used up, for what it had left, when the reset it was for failed: the user
// can try again with the same link. A newer link requested meanwhile wins.
func (p *PasswordResets) Restore(ctx context.Context, token string, ttl time.Duration) error {
	separator := strings.LastIndex(token, ".")
	if separator <= 0 {
		return nil
	}

	return p.redis.SetNX(ctx, passwordResetPrefix+token[:separator], hashToken(token), ttl).Err()
}

// Revoke revokes the account's reset link, if it has one: after its password or email changes, an older link must
// not work.
func (p *PasswordResets) Revoke(ctx context.Context, userID string) error {
	return p.redis.Del(ctx, passwordResetPrefix+userID).Err()
}

// RateLimit is a number of requests allowed in a window.
type RateLimit struct {
	Limit  int
	Window time.Duration
}

// The limits of the auth mutations, counted in Redis so that they hold across every gateway replica.
//   - login: per client address, against password spraying, and per account (the email as typed, known or not),
//     against guessing one account's password from many addresses. A successful login clears its account's count.
//   - signup: per client address, against mass account creation and probing for taken emails.
//   - refreshToken: per client address.
//   - updateEmail and updatePassword: per account, together, since both check the current password. A successful
//     update clears the count.
//   - forgotPassword: per client address, and per account, so that nobody can flood an inbox with reset mails.
//   - resetPassword: per client address.
var RateLimits = map[string]RateLimit{
	"loginPerIp":               {50, 15 * time.Minute},
	"loginPerAccount":          {10, 15 * time.Minute},
	"signupPerIp":              {10, time.Hour},
	"refreshPerIp":             {120, 15 * time.Minute},
	"passwordCheckPerAccount":  {10, 15 * time.Minute},
	"forgotPasswordPerIp":      {10, time.Hour},
	"forgotPasswordPerAccount": {3, time.Hour},
	"resetPasswordPerIp":       {20, 15 * time.Minute},
}

// A fixed window: the first hit of a window starts its expiry. Returns the count and the time left in the window.
var hitScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
return { count, redis.call('PTTL', KEYS[1]) }
`)

// AccountKey is a key for an account that does not keep the email itself in Redis. Emails differing only in case
// share it.
func AccountKey(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Hit is a request to count against a limit: the limit's name and the key it is counted for.
type Hit struct {
	Name string
	Key  string
}

// RateLimiter counts requests against the limits.
type RateLimiter struct {
	redis  redis.UniversalClient
	logger *slog.Logger
}

// Consume counts a request against each of the limits, and fails with TOO_MANY_REQUESTS if any of them is exceeded.
func (r *RateLimiter) Consume(ctx context.Context, hits ...Hit) error {
	retryAfter := 0

	for _, hit := range hits {
		limit := RateLimits[hit.Name]

		result, err := hitScript.Run(ctx, r.redis, []string{rateLimitPrefix + hit.Name + ":" + hit.Key}, limit.Window.Milliseconds()).Int64Slice()
		if err != nil {
			return err
		}

		if int(result[0]) <= limit.Limit {
			continue
		}

		// The key is a client address or a hashed email or an account id, which tells nothing more than the name
		r.logger.WarnContext(ctx, "Rate limit exceeded", "rateLimit", hit.Name, "limit", limit.Limit, "windowMs", limit.Window.Milliseconds())

		retryAfter = max(retryAfter, int(math.Ceil(float64(result[1])/1000)))
	}

	if retryAfter > 0 {
		return gqlerr.RateLimited(retryAfter)
	}

	return nil
}

// Reset clears a count, such as an account's failed logins once it logs in.
func (r *RateLimiter) Reset(ctx context.Context, name, key string) error {
	return r.redis.Del(ctx, rateLimitPrefix+name+":"+key).Err()
}
