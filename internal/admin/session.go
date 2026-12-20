// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dusansimic/unibridge/internal/store"
)

const (
	cookieName    = "ub_session"
	touchInterval = time.Minute
	sessionIDLen  = 16 // hex chars of the public session id
)

var errNoSession = errors.New("admin: no valid session")

type sessionManager struct {
	store store.Store
	now   func() time.Time
	ttl   time.Duration
	idle  time.Duration
}

// identity is the authenticated caller stored in the request context.
type identity struct {
	User    store.User
	Session store.Session
}

type identityKey struct{}

func withIdentity(ctx context.Context, id identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

func identityFrom(ctx context.Context) (identity, bool) {
	id, ok := ctx.Value(identityKey{}).(identity)
	return id, ok
}

func hashID(cookieValue string) string {
	sum := sha256.Sum256([]byte(cookieValue))
	return hex.EncodeToString(sum[:])
}

func publicID(idHash string) string {
	if len(idHash) > sessionIDLen {
		return idHash[:sessionIDLen]
	}
	return idHash
}

// create stores a new session and returns the cookie value.
func (m *sessionManager) create(ctx context.Context, userID int64, ua, ip string) (string, store.Session, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", store.Session{}, fmt.Errorf("admin: random session id: %w", err)
	}
	value := base64.RawURLEncoding.EncodeToString(raw)
	now := m.now()
	s := store.Session{
		IDHash: hashID(value), UserID: userID, CreatedAt: now, LastSeenAt: now,
		ExpiresAt: now.Add(m.ttl), UserAgent: ua, IP: ip,
	}
	if err := m.store.CreateSession(ctx, s); err != nil {
		return "", store.Session{}, fmt.Errorf("admin: create session: %w", err)
	}
	return value, s, nil
}

// authenticate resolves a cookie header to an identity, enforcing expiry.
func (m *sessionManager) authenticate(ctx context.Context, header http.Header) (identity, error) {
	req := http.Request{Header: header}
	c, err := req.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return identity{}, errNoSession
	}
	h := hashID(c.Value)
	s, err := m.store.GetSession(ctx, h)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return identity{}, errNoSession
		}
		return identity{}, err
	}
	now := m.now()
	if !now.Before(s.ExpiresAt) || !now.Before(s.LastSeenAt.Add(m.idle)) {
		_ = m.store.DeleteSession(ctx, h)
		return identity{}, errNoSession
	}
	u, err := m.store.GetUserByID(ctx, s.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_ = m.store.DeleteSession(ctx, h)
			return identity{}, errNoSession
		}
		return identity{}, err
	}
	if now.Sub(s.LastSeenAt) >= touchInterval {
		if err := m.store.TouchSession(ctx, h, now); err == nil {
			s.LastSeenAt = now
		}
	}
	return identity{User: u, Session: s}, nil
}

func (s *Server) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure is configurable (plain HTTP in development)
		Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	}
}
