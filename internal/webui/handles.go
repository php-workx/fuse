package webui

import (
	"errors"
	"time"

	"github.com/php-workx/fuse/internal/monitor"
)

const (
	maxHandles = 512
	maxCursors = 256
)

var errHandle = errors.New("pending request handle unavailable")

// Handles and continuations are random, bounded, and owned by one bearer session.
func (a *authStore) pendingHandle(id sessionID, item monitor.PendingSummary) (string, error) {
	expires, err := time.Parse(time.RFC3339Nano, item.ExpiresAt)
	if err != nil {
		return "", errHandle
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil || !now.Before(expires) {
		return "", errHandle
	}
	for key, entry := range s.handles {
		if !now.Before(entry.expires) {
			delete(s.handles, key)
			delete(s.byLocalID, entry.localID+"\x00"+entry.tag)
		}
	}
	local := item.LocalID() + "\x00" + item.LocalTag()
	if handle := s.byLocalID[local]; handle != "" {
		return handle, nil
	}
	if len(s.handles) >= maxHandles {
		return "", errRate
	}
	handle, err := randomToken()
	if err != nil {
		return "", err
	}
	s.handles[handle] = handleEntry{localID: item.LocalID(), tag: item.LocalTag(), expires: expires}
	s.byLocalID[local] = handle
	return handle, nil
}

func (a *authStore) resolveHandle(id sessionID, handle string) (handleEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return handleEntry{}, errHandle
	}
	entry, ok := s.handles[handle]
	if !ok || !now.Before(entry.expires) {
		return handleEntry{}, errHandle
	}
	return entry, nil
}

func (a *authStore) pendingCursor(id sessionID, position int64) (string, error) {
	if position == 0 {
		return "", nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prune(a.now())
	s := a.sessions[id]
	if s == nil {
		return "", errUnauthorized
	}
	for k, v := range s.cursors {
		if v == position {
			return k, nil
		}
	}
	if len(s.cursors) >= maxCursors {
		clear(s.cursors)
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	s.cursors[token] = position
	return token, nil
}

func (a *authStore) resolveCursor(id sessionID, token string) (int64, error) {
	if token == "" {
		return 0, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prune(a.now())
	s := a.sessions[id]
	if s == nil {
		return 0, errUnauthorized
	}
	position, ok := s.cursors[token]
	if !ok {
		return 0, errHandle
	}
	return position, nil
}
