package webui

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	pairingTTL      = 2 * time.Minute
	idleTTL         = 15 * time.Minute
	absoluteTTL     = 8 * time.Hour
	maxPairFailures = 5
	maxSessions     = 8
)

var (
	errUnauthorized = errors.New("authorization required")
	errRate         = errors.New("too many requests")
)

type sessionID [sha256.Size]byte

type session struct {
	created, lastActivity time.Time
	rateWindow            time.Time
	requests              int
	handles               map[string]handleEntry
	byLocalID             map[string]string
	cursors               map[string]int64
}

type handleEntry struct {
	localID string
	tag     string
	expires time.Time
}

type authStore struct {
	mu             sync.Mutex
	now            func() time.Time
	pairing        sessionID
	pairingExpires time.Time
	failures       []time.Time
	closed         bool
	sessions       map[sessionID]*session
}

func newAuth(now func() time.Time) *authStore {
	return &authStore{now: now, sessions: make(map[sessionID]*session)}
}

func randomToken() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func tokenID(token string) (sessionID, bool) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return sessionID{}, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(raw) != 32 {
		return sessionID{}, false
	}
	defer clear(raw)
	return sha256.Sum256(raw), true
}

// issuePairing rotates the old code; only the hash is retained.
func (a *authStore) issuePairing() (string, error) {
	code, err := randomToken()
	if err != nil {
		return "", err
	}
	id, _ := tokenID(code)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return "", errUnauthorized
	}
	a.pairing = id
	a.pairingExpires = a.now().Add(pairingTTL)
	return code, nil
}

func (a *authStore) pair(code string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.closed {
		return "", errUnauthorized
	}
	a.failures = slices.DeleteFunc(a.failures, func(failure time.Time) bool { return now.Sub(failure) >= time.Minute })
	if len(a.failures) >= maxPairFailures {
		return "", errRate
	}
	id, valid := tokenID(code)
	if !valid || !now.Before(a.pairingExpires) || subtle.ConstantTimeCompare(id[:], a.pairing[:]) != 1 {
		a.failures = append(a.failures, now)
		return "", errUnauthorized
	}
	a.prune(now)
	if len(a.sessions) >= maxSessions {
		return "", errRate
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	key, _ := tokenID(token)
	a.pairing = sessionID{}
	a.pairingExpires = time.Time{}
	a.sessions[key] = &session{created: now, lastActivity: now, handles: map[string]handleEntry{}, byLocalID: map[string]string{}, cursors: map[string]int64{}}
	return token, nil
}

func (a *authStore) prune(now time.Time) {
	for id, s := range a.sessions {
		if expired(s, now) {
			delete(a.sessions, id)
		}
	}
}

func expired(s *session, now time.Time) bool {
	return !now.Before(s.lastActivity.Add(idleTTL)) || !now.Before(s.created.Add(absoluteTTL))
}

func (a *authStore) authenticate(token string, active bool) (sessionID, error) {
	key, valid := tokenID(token)
	if !valid {
		return sessionID{}, errUnauthorized
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[key]
	if s == nil {
		return sessionID{}, errUnauthorized
	}
	if s.rateWindow.IsZero() || now.Sub(s.rateWindow) >= time.Minute {
		s.rateWindow = now
		s.requests = 0
	}
	if s.requests >= 240 {
		return sessionID{}, errRate
	}
	s.requests++
	if active {
		s.lastActivity = now
	}
	return key, nil
}

func (a *authStore) revoke(id sessionID) { a.mu.Lock(); defer a.mu.Unlock(); delete(a.sessions, id) }

func (a *authStore) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	clear(a.sessions)
	a.pairing = sessionID{}
	a.pairingExpires = time.Time{}
}
