// Copyright © 2024 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.
package gateway

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/gob"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gorilla/securecookie"
	gsessions "github.com/gorilla/sessions"
)

const (
	// sessions without a token live this long after their last save
	anonymousSessionTTL = 15 * time.Minute
	// sessions holding an auth_token live this long after their last save
	authenticatedSessionTTL = 30 * 24 * time.Hour
	// expired sessions are swept at most this often (during saves)
	sessionSweepInterval = time.Minute
	authTokenSessionKey  = "auth_token"
)

// sessionStore is an in-memory gorilla/sessions store (as used by gin-contrib/sessions) in the
// spirit of quasoft/memstore, with expiry so anonymous sessions cannot grow without bound.
// Sessions do not survive a restart.
type sessionStore struct {
	codecs  []securecookie.Codec
	options *gsessions.Options
	now     func() time.Time

	mu        sync.Mutex
	sessions  map[string]storedSession
	lastSweep time.Time
}

type storedSession struct {
	values  map[any]any
	expires time.Time
}

func newSessionStore(authKey []byte) *sessionStore {
	return &sessionStore{
		codecs:   securecookie.CodecsFromPairs(authKey),
		options:  &gsessions.Options{Path: "/"},
		now:      time.Now,
		sessions: make(map[string]storedSession),
	}
}

// newSessionStoreFromSecret builds the gateway's session store. Without a configured cookie secret a
// random 32-byte key is used: sessions live in memory only, so they would not survive a restart anyway.
func newSessionStoreFromSecret(secret string) *sessionStore {
	key := []byte(secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic(err)
		}
	}
	store := newSessionStore(key)
	// SameSite Lax (not Strict): the OIDC callback is a cross-site redirect
	store.Options(sessions.Options{
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return store
}

// Options implements gin-contrib's Store interface.
func (s *sessionStore) Options(options sessions.Options) {
	s.options = options.ToGorillaOptions()
}

func (s *sessionStore) Get(r *http.Request, name string) (*gsessions.Session, error) {
	return gsessions.GetRegistry(r).Get(s, name)
}

func (s *sessionStore) New(r *http.Request, name string) (*gsessions.Session, error) {
	session := gsessions.NewSession(s, name)
	options := *s.options
	session.Options = &options
	session.IsNew = true

	c, err := r.Cookie(name)
	if err != nil {
		return session, nil
	}

	var id string
	if err := securecookie.DecodeMulti(name, c.Value, &id, s.codecs...); err != nil {
		return session, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.sessions[id]
	if !ok || s.now().After(stored.expires) {
		// unknown or expired id: this is a new session, Save gives it a new id
		delete(s.sessions, id)
		return session, nil
	}

	values, err := copySessionValues(stored.values)
	if err != nil {
		return session, err
	}
	session.ID = id
	session.Values = values
	session.IsNew = false
	return session, nil
}

func (s *sessionStore) Save(r *http.Request, w http.ResponseWriter, session *gsessions.Session) error {
	if session.Options.MaxAge < 0 {
		s.mu.Lock()
		delete(s.sessions, session.ID)
		s.mu.Unlock()
		for k := range session.Values {
			delete(session.Values, k)
		}
		http.SetCookie(w, gsessions.NewCookie(session.Name(), "", session.Options))
		return nil
	}

	if session.ID == "" {
		id, err := newSessionID()
		if err != nil {
			return err
		}
		session.ID = id
	}

	encoded, err := securecookie.EncodeMulti(session.Name(), session.ID, s.codecs...)
	if err != nil {
		return err
	}
	values, err := copySessionValues(session.Values)
	if err != nil {
		return err
	}

	ttl := anonymousSessionTTL
	if _, ok := session.Values[authTokenSessionKey]; ok {
		ttl = authenticatedSessionTTL
	}

	s.mu.Lock()
	now := s.now()
	s.sweep(now)
	s.sessions[session.ID] = storedSession{values: values, expires: now.Add(ttl)}
	s.mu.Unlock()

	http.SetCookie(w, gsessions.NewCookie(session.Name(), encoded, session.Options))
	return nil
}

// sweep removes expired sessions, at most once per sessionSweepInterval. Caller holds s.mu.
func (s *sessionStore) sweep(now time.Time) {
	if now.Sub(s.lastSweep) < sessionSweepInterval {
		return
	}
	s.lastSweep = now
	for id, stored := range s.sessions {
		if now.After(stored.expires) {
			delete(s.sessions, id)
		}
	}
}

func newSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b), "="), nil
}

// copySessionValues deep-copies session values so stored sessions never share state with requests
func copySessionValues(values map[any]any) (map[any]any, error) {
	if values == nil {
		return map[any]any{}, nil
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(values); err != nil {
		return nil, err
	}
	var out map[any]any
	if err := gob.NewDecoder(&buf).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}
