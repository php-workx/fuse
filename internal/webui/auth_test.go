package webui

import (
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPairingOneUseAndSessionExpiry(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	auth := newAuth(func() time.Time { return now })
	code, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(decoded) != 32 {
		t.Fatal("pairing entropy shape")
	}
	token, err := auth.pair(code)
	if err != nil || token == code {
		t.Fatalf("pair: %v", err)
	}
	if _, err = auth.pair(code); !errors.Is(err, errUnauthorized) {
		t.Fatalf("replay: %v", err)
	}
	id, err := auth.authenticate(token, false)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(14 * time.Minute)
	if _, err = auth.authenticate(token, false); err != nil {
		t.Fatal("heartbeat expired early")
	}
	now = now.Add(2 * time.Minute)
	if _, err = auth.authenticate(token, false); !errors.Is(err, errUnauthorized) {
		t.Fatalf("heartbeat extended idle: %v", err)
	}
	code, err = auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	token, err = auth.pair(code)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		now = now.Add(14 * time.Minute)
		if _, err = auth.authenticate(token, true); err != nil {
			t.Fatalf("active session expired early: %v", err)
		}
	}
	now = now.Add(14 * time.Minute)
	// Repeated interaction may renew idle but cannot renew the absolute deadline.
	if _, err = auth.authenticate(token, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(14 * time.Minute)
	if _, err = auth.authenticate(token, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	if _, err = auth.authenticate(token, true); !errors.Is(err, errUnauthorized) {
		t.Fatalf("absolute expiry: %v", err)
	}
	auth.revoke(id)
}

func TestPairingRaceRateAndRotation(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	auth := newAuth(func() time.Time { return now })
	code, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err = auth.pair("bad"); !errors.Is(err, errUnauthorized) {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	if _, err = auth.pair(code); !errors.Is(err, errRate) {
		t.Fatalf("rate: %v", err)
	}
	now = now.Add(time.Minute)
	var successes atomic.Int32
	var token string
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, e := auth.pair(code); e == nil {
				successes.Add(1)
				mu.Lock()
				token = v
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("pair race successes %d", successes.Load())
	}
	id, err := auth.authenticate(token, false)
	if err != nil {
		t.Fatal(err)
	}
	auth.revoke(id)
	if _, err = auth.authenticate(token, false); !errors.Is(err, errUnauthorized) {
		t.Fatalf("revoked: %v", err)
	}
	now = now.Add(time.Minute)
	old, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = auth.pair(old); !errors.Is(err, errUnauthorized) {
		t.Fatalf("old code: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if _, err = auth.pair(fresh); !errors.Is(err, errUnauthorized) {
		t.Fatalf("expired: %v", err)
	}
}

func TestPairingSlidingWindowAndClosedStore(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	auth := newAuth(func() time.Time { return now })
	code, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = auth.pair("bad"); !errors.Is(err, errUnauthorized) {
		t.Fatal(err)
	}
	now = now.Add(59 * time.Second)
	for i := 0; i < 4; i++ {
		if _, err = auth.pair("bad"); !errors.Is(err, errUnauthorized) {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Second)
	if _, err = auth.pair("bad"); !errors.Is(err, errUnauthorized) {
		t.Fatal(err)
	}
	if _, err = auth.pair(code); !errors.Is(err, errRate) {
		t.Fatalf("fixed-window burst accepted: %v", err)
	}
	auth.close()
	if _, err = auth.issuePairing(); !errors.Is(err, errUnauthorized) {
		t.Fatalf("closed store issued code: %v", err)
	}
}

func TestExpiredIdleSessionClosesStreams(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	auth := newAuth(func() time.Time { return now })
	code, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.pair(code)
	if err != nil {
		t.Fatal(err)
	}
	id, err := auth.authenticate(token, false)
	if err != nil {
		t.Fatal(err)
	}
	done, err := auth.sessionDone(id)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(15 * time.Minute)
	if auth.activeCount() != 0 {
		t.Fatal("idle session not retired")
	}
	select {
	case <-done:
	default:
		t.Fatal("idle session signal not closed")
	}
}

func TestOpaqueCursorCapacityAndRevokedSession(t *testing.T) {
	auth := newAuth(time.Now)
	defer auth.close()
	code, err := auth.issuePairing()
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.pair(code)
	if err != nil {
		t.Fatal(err)
	}
	id, err := auth.authenticate(token, false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := auth.pendingCursor(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if token, err := auth.pendingCursor(id, 1); err != nil || token != first {
		t.Fatal("existing cursor changed")
	}
	for position := 2; position <= maxCursors; position++ {
		if _, err := auth.pendingCursor(id, int64(position)); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := auth.pendingCursor(id, maxCursors+1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.resolveCursor(id, first); !errors.Is(err, errHandle) {
		t.Fatalf("cursor cap %v", err)
	}
	if position, err := auth.resolveCursor(id, latest); err != nil || position != maxCursors+1 {
		t.Fatalf("latest cursor %d %v", position, err)
	}
	auth.revoke(id)
	if _, err := auth.pendingCursor(id, 1); !errors.Is(err, errUnauthorized) {
		t.Fatalf("revoked cursor creation %v", err)
	}
	if _, err := auth.resolveCursor(id, latest); !errors.Is(err, errUnauthorized) {
		t.Fatalf("revoked cursor resolution %v", err)
	}
}
