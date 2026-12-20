package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	OpsSessionCookieName = "m3tal_ops_session"
	WSProtocolPrefix     = "m3tal-ticket."
	WSProtocolVersion    = "m3tal-ops.v1"
)

type ticketRecord struct {
	Subject   string
	Role      Role
	ExpiresAt time.Time
}

type sessionRecord struct {
	Token     string
	Principal Principal
	ExpiresAt time.Time
}

type wsNonceRecord struct {
	Nonce     string
	Principal Principal
	ExpiresAt time.Time
}

// AuthManager issues Core-brokered tickets, exchanges them for scoped sessions/WS nonces,
// validates origins, supports revocation, and enforces per-IP rate limits.
type AuthManager struct {
	mu             sync.Mutex
	tickets        map[string]ticketRecord
	sessions       map[string]sessionRecord
	wsNonces       map[string]wsNonceRecord
	revocationHook func(subject string)
	limiter        *RateLimiter
}

// NewAuthManager initializes an AuthManager with default rate limits.
func NewAuthManager() *AuthManager {
	return &AuthManager{
		tickets:  make(map[string]ticketRecord),
		sessions: make(map[string]sessionRecord),
		wsNonces: make(map[string]wsNonceRecord),
		limiter:  NewRateLimiter(30, time.Minute),
	}
}

// SetRevocationHook registers a callback triggered when a principal's sessions are revoked.
func (a *AuthManager) SetRevocationHook(fn func(subject string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revocationHook = fn
}

// IssueTicket mints a short-lived single-use ticket (typically invoked via Core m3tal.action).
func (a *AuthManager) IssueTicket(subject string, role Role, ttl time.Duration) (string, time.Time, error) {
	if strings.TrimSpace(subject) == "" {
		subject = "core-operator"
	}
	if role == "" {
		role = RoleAdmin
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	tok, err := randomToken(32)
	if err != nil {
		return "", time.Time{}, err
	}
	exp := time.Now().UTC().Add(ttl)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneExpiredLocked(time.Now().UTC())
	a.tickets[tok] = ticketRecord{Subject: subject, Role: role, ExpiresAt: exp}
	return tok, exp, nil
}

// ExchangeTicket consumes a single-use ticket and creates a scoped session token + WS nonce.
func (a *AuthManager) ExchangeTicket(ticket string, sessionTTL time.Duration) (sessionToken string, wsNonce string, principal Principal, err error) {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return "", "", Principal{}, errors.New("empty ticket")
	}
	if sessionTTL <= 0 {
		sessionTTL = 2 * time.Hour
	}

	now := time.Now().UTC()
	a.mu.Lock()
	rec, ok := a.tickets[ticket]
	if ok {
		delete(a.tickets, ticket) // single-use
	}
	a.mu.Unlock()

	if !ok || now.After(rec.ExpiresAt) {
		return "", "", Principal{}, errors.New("invalid or expired ticket")
	}

	sessTok, err := randomToken(32)
	if err != nil {
		return "", "", Principal{}, err
	}
	sessID, err := randomToken(12)
	if err != nil {
		return "", "", Principal{}, err
	}
	nonce, err := randomToken(24)
	if err != nil {
		return "", "", Principal{}, err
	}

	principal = Principal{
		Subject:      rec.Subject,
		Role:         rec.Role,
		Capabilities: RoleCapabilities(rec.Role),
		SessionID:    "auth_" + sessID,
	}

	a.mu.Lock()
	a.sessions[hashToken(sessTok)] = sessionRecord{
		Token:     sessTok,
		Principal: principal,
		ExpiresAt: now.Add(sessionTTL),
	}
	a.wsNonces[nonce] = wsNonceRecord{
		Nonce:     nonce,
		Principal: principal,
		ExpiresAt: now.Add(60 * time.Second),
	}
	a.mu.Unlock()

	return sessTok, nonce, principal, nil
}

// IssueWSNonce issues a fresh short-lived single-use WS handshake nonce for an authenticated principal.
func (a *AuthManager) IssueWSNonce(p Principal) (string, error) {
	nonce, err := randomToken(24)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneExpiredLocked(time.Now().UTC())
	a.wsNonces[nonce] = wsNonceRecord{
		Nonce:     nonce,
		Principal: p,
		ExpiresAt: time.Now().UTC().Add(60 * time.Second),
	}
	return nonce, nil
}

// AuthenticateRequest verifies Bearer header or HttpOnly session cookie.
// Credentials in URL query parameters are strictly rejected.
func (a *AuthManager) AuthenticateRequest(r *http.Request) (Principal, error) {
	if hasQueryCredential(r) {
		return Principal{}, errors.New("credentials in URL query parameters are forbidden")
	}

	token := extractHeaderOrCookieToken(r)
	if token == "" {
		return Principal{}, errors.New("missing authentication credential")
	}

	now := time.Now().UTC()
	key := hashToken(token)
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.sessions[key]
	if !ok {
		return Principal{}, errors.New("unauthorized session token")
	}
	if now.After(rec.ExpiresAt) {
		delete(a.sessions, key)
		return Principal{}, errors.New("session expired")
	}
	return rec.Principal, nil
}

// AuthenticateWebSocket verifies WS upgrade via Sec-WebSocket-Protocol single-use nonce OR session cookie.
// URL query credentials are rejected.
func (a *AuthManager) AuthenticateWebSocket(r *http.Request) (Principal, string, error) {
	if hasQueryCredential(r) {
		return Principal{}, "", errors.New("credentials in WebSocket URL are forbidden")
	}

	// Check Sec-WebSocket-Protocol for m3tal-ticket.<nonce>
	for _, proto := range parseSubprotocols(r.Header.Get("Sec-WebSocket-Protocol")) {
		if strings.HasPrefix(proto, WSProtocolPrefix) {
			nonce := strings.TrimPrefix(proto, WSProtocolPrefix)
			now := time.Now().UTC()
			a.mu.Lock()
			rec, ok := a.wsNonces[nonce]
			if ok {
				delete(a.wsNonces, nonce)
			}
			a.mu.Unlock()
			if !ok || now.After(rec.ExpiresAt) {
				return Principal{}, "", errors.New("invalid or expired WebSocket ticket")
			}
			return rec.Principal, WSProtocolVersion, nil
		}
	}

	p, err := a.AuthenticateRequest(r)
	if err != nil {
		return Principal{}, "", err
	}
	selected := ""
	for _, proto := range parseSubprotocols(r.Header.Get("Sec-WebSocket-Protocol")) {
		if proto == WSProtocolVersion {
			selected = WSProtocolVersion
			break
		}
	}
	return p, selected, nil
}

// RevokeSubject invalidates all active tokens/nonces for subject and triggers cleanup callback.
func (a *AuthManager) RevokeSubject(subject string) {
	a.mu.Lock()
	for tok, rec := range a.sessions {
		if rec.Principal.Subject == subject {
			delete(a.sessions, tok)
		}
	}
	for n, rec := range a.wsNonces {
		if rec.Principal.Subject == subject {
			delete(a.wsNonces, n)
		}
	}
	hook := a.revocationHook
	a.mu.Unlock()
	if hook != nil {
		hook(subject)
	}
}

// RevokeToken invalidates a single session token.
func (a *AuthManager) RevokeToken(r *http.Request) {
	tok := extractHeaderOrCookieToken(r)
	if tok == "" {
		return
	}
	a.mu.Lock()
	delete(a.sessions, hashToken(tok))
	a.mu.Unlock()
}

// AllowRateLimit enforces per-IP rate limiting.
func (a *AuthManager) AllowRateLimit(ip string) bool {
	if a.limiter == nil {
		return true
	}
	return a.limiter.Allow(ip)
}

// CheckOrigin enforces strict WebSocket/CORS Origin checks (same-origin + explicit allowlist).
func CheckOrigin(r *http.Request, allowedOrigins []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Non-browser CLI/test clients omit Origin.
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, allowed := range allowedOrigins {
		if strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	return false
}

func isLoopbackHost(h string) bool {
	return strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1"
}

func hasQueryCredential(r *http.Request) bool {
	q := r.URL.Query()
	for _, key := range []string{"token", "ticket", "api_key", "auth", "secret"} {
		if q.Get(key) != "" {
			return true
		}
	}
	return false
}

func extractHeaderOrCookieToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok
		}
	}
	if c, err := r.Cookie(OpsSessionCookieName); err == nil {
		if tok := strings.TrimSpace(c.Value); tok != "" {
			return tok
		}
	}
	return ""
}

func parseSubprotocols(hdr string) []string {
	if hdr == "" {
		return nil
	}
	parts := strings.Split(hdr, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (a *AuthManager) pruneExpiredLocked(now time.Time) {
	for k, v := range a.tickets {
		if now.After(v.ExpiresAt) {
			delete(a.tickets, k)
		}
	}
	for k, v := range a.sessions {
		if now.After(v.ExpiresAt) {
			delete(a.sessions, k)
		}
	}
	for k, v := range a.wsNonces {
		if now.After(v.ExpiresAt) {
			delete(a.wsNonces, k)
		}
	}
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func randomToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RateLimiter implements a simple per-key sliding-window rate limiter.
type RateLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Duration
	buckets    map[string][]time.Time
	lastPruned time.Time
	pruneAt    int
}

// NewRateLimiter creates a rate limiter permitting `limit` requests per `window`.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:      limit,
		window:     window,
		buckets:    make(map[string][]time.Time),
		lastPruned: time.Now(),
		pruneAt:    1024,
	}
}

// Allow reports whether key is within the rate budget.
func (rl *RateLimiter) Allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if now.Sub(rl.lastPruned) > rl.window || len(rl.buckets) > rl.pruneAt {
		rl.pruneLocked(now, cutoff)
	}
	kept := filterAfter(rl.buckets[key], cutoff)
	if len(kept) >= rl.limit {
		rl.buckets[key] = kept
		return false
	}
	kept = append(kept, now)
	rl.buckets[key] = kept
	return true
}

func (rl *RateLimiter) pruneLocked(now, cutoff time.Time) {
	for k, hits := range rl.buckets {
		kept := filterAfter(hits, cutoff)
		if len(kept) == 0 {
			delete(rl.buckets, k)
			continue
		}
		if cap(kept) > len(kept)*2 {
			shrunk := make([]time.Time, len(kept))
			copy(shrunk, kept)
			kept = shrunk
		}
		rl.buckets[k] = kept
	}
	rl.lastPruned = now
	rl.pruneAt = max(1024, len(rl.buckets)*2)
}

func filterAfter(hits []time.Time, cutoff time.Time) []time.Time {
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	return kept
}

// ClientIP extracts the remote IP without port.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
