package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"
)

const (
	sessionFor  = 8 * time.Hour
	maxSessions = 10 // of one engineer; the oldest ends
)

// Sessions are kept in memory only, as hashes: a restart signs everyone out.
type Sessions struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[[32]byte]session
}

type session struct {
	engineer string
	expires  time.Time
}

func newSessions(now func() time.Time) *Sessions {
	return &Sessions{now: now, m: map[[32]byte]session{}}
}

func (s *Sessions) New(engineer string) (string, time.Time) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	handle := base64.RawURLEncoding.EncodeToString(b)
	expires := s.now().Add(sessionFor).UTC().Truncate(time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	var oldest [32]byte
	for k, v := range s.m {
		if !v.expires.After(s.now()) {
			delete(s.m, k)
		} else if v.engineer == engineer {
			if count == 0 || v.expires.Before(s.m[oldest].expires) {
				oldest = k
			}
			count++
		}
	}
	if count >= maxSessions {
		delete(s.m, oldest)
	}
	s.m[sha256.Sum256([]byte(handle))] = session{engineer, expires}
	return handle, expires
}

// Get returns the engineer of a handle that has not expired.
func (s *Sessions) Get(handle string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[sha256.Sum256([]byte(handle))]
	if !ok || !v.expires.After(s.now()) {
		return "", false
	}
	return v.engineer, true
}

func (s *Sessions) End(handle string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, sha256.Sum256([]byte(handle)))
}

func (s *Sessions) EndAll(engineer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.m {
		if v.engineer == engineer {
			delete(s.m, k)
		}
	}
}

// Count is how many sessions an engineer has.
func (s *Sessions) Count(engineer string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.m {
		if v.engineer == engineer && v.expires.After(s.now()) {
			n++
		}
	}
	return n
}
