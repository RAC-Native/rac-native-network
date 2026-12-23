package network

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/netip"
	"sort"
	"sync"
	"time"
)

// The errors a host can get.
var (
	ErrNotFound = errors.New("no such lobby (it may have expired: create it again)")
	ErrToken    = errors.New("wrong token")
	ErrFull     = errors.New("the network is full")
	ErrTooMany  = errors.New("too many lobbies from this address")
	ErrListed   = errors.New("this game is already listed")
	ErrBlocked  = errors.New("this network's operator took this game off the list")
)

type entry struct {
	lobby   Lobby
	token   [sha256.Size]byte // the token's hash
	owner   netip.Prefix
	created time.Time
	seen    time.Time
}

// Store holds the lobbies in memory. Nothing is written to disk: after a restart the hosts' next heartbeat gets
// ErrNotFound and they list their games again.
type Store struct {
	MaxLobbies  int
	MaxPerOwner int
	Expiry      time.Duration
	Now         func() time.Time

	mu      sync.Mutex
	entries map[string]*entry
	blocks  map[string]*block // blocks.go
}

func NewStore(maxLobbies, maxPerOwner int, expiry time.Duration) *Store {
	return &Store{MaxLobbies: maxLobbies, MaxPerOwner: maxPerOwner, Expiry: expiry, Now: time.Now, entries: map[string]*entry{}, blocks: map[string]*block{}}
}

func (s *Store) sweep(now time.Time) {
	for id, e := range s.entries {
		if now.Sub(e.seen) >= s.Expiry {
			delete(s.entries, id)
		}
	}
	for id, b := range s.blocks {
		if !now.Before(b.until) {
			delete(s.blocks, id)
		}
	}
}

// Add lists a lobby and returns it with its id, and the token that changes it.
func (s *Store) Add(l Lobby, owner netip.Prefix) (Lobby, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	if s.blocked(&l, owner) {
		return Lobby{}, "", ErrBlocked
	}
	if len(s.entries) >= s.MaxLobbies {
		return Lobby{}, "", ErrFull
	}
	mine := 0
	for _, e := range s.entries {
		if e.lobby.Join == l.Join {
			return Lobby{}, "", ErrListed
		}
		if e.owner == owner {
			mine++
		}
	}
	if mine >= s.MaxPerOwner {
		return Lobby{}, "", ErrTooMany
	}
	l.ID = randomHex(8)
	token := randomHex(32)
	s.entries[l.ID] = &entry{lobby: l, token: sha256.Sum256([]byte(token)), owner: owner, created: now, seen: now}
	return l, token, nil
}

func (s *Store) owned(game uint32, id, token string) (*entry, error) {
	e := s.entries[id]
	if e == nil || e.lobby.GameID != game {
		return nil, ErrNotFound
	}
	h := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(h[:], e.token[:]) != 1 {
		return nil, ErrToken
	}
	return e, nil
}

// Update changes a lobby and keeps it listed for another Expiry. A refused update does not count as a heartbeat.
func (s *Store) Update(game uint32, id, token string, u *Update) (Lobby, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	e, err := s.owned(game, id, token)
	if err != nil {
		return Lobby{}, err
	}
	if err := u.apply(&e.lobby); err != nil {
		return Lobby{}, invalid{err}
	}
	e.seen = now
	return e.view(now), nil
}

func (s *Store) Remove(game uint32, id, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.Now())
	if _, err := s.owned(game, id, token); err != nil {
		return err
	}
	delete(s.entries, id)
	return nil
}

func (s *Store) Get(game uint32, id string) (Lobby, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	if e := s.entries[id]; e != nil && e.lobby.GameID == game {
		return e.view(now), nil
	}
	return Lobby{}, ErrNotFound
}

// List returns the lobbies keep accepts, newest first, at most limit of them, and how many there were.
func (s *Store) List(keep func(*Lobby) bool, limit int) ([]Lobby, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	found := []*entry{}
	for _, e := range s.entries {
		if keep(&e.lobby) {
			found = append(found, e)
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if !found[i].created.Equal(found[j].created) {
			return found[i].created.After(found[j].created)
		}
		return found[i].lobby.ID < found[j].lobby.ID
	})
	out := make([]Lobby, 0, min(limit, len(found)))
	for _, e := range found[:min(limit, len(found))] {
		out = append(out, e.view(now))
	}
	return out, len(found)
}

func (s *Store) Count() int {
	_, n := s.List(func(*Lobby) bool { return true }, 0)
	return n
}

func (e *entry) view(now time.Time) Lobby {
	l := e.lobby // Extra is replaced whole by an update, never edited, so sharing it is safe
	l.AgeSeconds = int64(now.Sub(e.created) / time.Second)
	return l
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return hex.EncodeToString(b)
}
