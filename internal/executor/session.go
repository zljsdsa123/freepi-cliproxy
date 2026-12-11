package executor

import (
	"sync"
	"time"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
)

// Session and turn identifiers.
//
// freepi keys two things to these ids: the ad impression ("this turn had an ad")
// and the CLI session slots (four per account). The plugin therefore keeps one
// session id per credential — like one CLI session — and one turn id per
// attempt, shared by the warm-up and the chat so the gate sees them as one turn.

type sessionState struct {
	id      string
	updated time.Time
}

var (
	sessionMu sync.Mutex
	sessions  = map[string]sessionState{}
)

// SessionFor returns the account's session id, minting one on first use.
func SessionFor(key, preferred string) string {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	st, ok := sessions[key]
	if ok && st.id != "" {
		st.updated = time.Now()
		sessions[key] = st
		return st.id
	}
	id := preferred
	if id == "" {
		id = newID()
	}
	sessions[key] = sessionState{id: id, updated: time.Now()}
	return id
}

// RotateSession replaces the account's session id, used after a
// concurrent_session reset.
func RotateSession(key string) string {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	id := newID()
	sessions[key] = sessionState{id: id, updated: time.Now()}
	return id
}

// NewTurnID returns a fresh turn id for one attempt.
func NewTurnID() string { return newID() }

// ForgetSession drops the cached session (the credential was removed).
func ForgetSession(key string) {
	sessionMu.Lock()
	delete(sessions, key)
	sessionMu.Unlock()
}

func newID() string { return freepi.NewID() }
