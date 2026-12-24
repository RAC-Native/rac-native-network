package network

import (
	"net/netip"
	"sort"
	"time"
)

// unlistFor is how long one game taken off the list stays off. Without it the host's next heartbeat, answered 404, would
// list the game again at once.
const unlistFor = 12 * time.Hour

// block keeps a game, or everything a host lists, off the lists for a while. In memory only, like the lobbies: it holds the
// host's address, which this server never writes down.
type block struct {
	info  Block
	join  Join
	host  bool // also the host's address and key, not this one game alone
	owner netip.Prefix
	key   string
	until time.Time
}

// Block is what the operator sees of a block: the lobby it was made from, never the address.
type Block struct {
	ID          string    `json:"id"`
	Host        bool      `json:"host"` // false: that one game only
	GameID      uint32    `json:"game_id"`
	Name        string    `json:"name"`
	Until       time.Time `json:"until"`
	LeftSeconds int64     `json:"left_s"`
}

// AdminLobby is a lobby as the operator sees it.
type AdminLobby struct {
	Lobby
	SeenSeconds int64 `json:"seen_s"` // since the last heartbeat
}

func (b *block) covers(l *Lobby, owner netip.Prefix) bool {
	return b.join == l.Join || b.host && (b.owner == owner || b.key == l.Key)
}

func (s *Store) blocked(l *Lobby, owner netip.Prefix) bool {
	for _, b := range s.blocks {
		if b.covers(l, owner) {
			return true
		}
	}
	return false
}

// Block takes a lobby off the list and keeps it off; with host, everything else from its address or with its key too. It
// returns how many lobbies went. A session already running is not touched: this server is no part of it.
func (s *Store) Block(id string, host bool, d time.Duration) (Block, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	e := s.entries[id]
	if e == nil {
		return Block{}, 0, ErrNotFound
	}
	b := &block{join: e.lobby.Join, host: host, owner: e.owner, key: e.lobby.Key, until: now.Add(d)}
	b.info = Block{ID: randomHex(8), Host: host, GameID: e.lobby.GameID, Name: e.lobby.Name, Until: b.until.UTC()}
	s.blocks[b.info.ID] = b
	removed := 0
	for id, e := range s.entries {
		if b.covers(&e.lobby, e.owner) {
			delete(s.entries, id)
			removed++
		}
	}
	return b.view(now), removed, nil
}

func (s *Store) Unblock(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.Now())
	_, ok := s.blocks[id]
	delete(s.blocks, id)
	return ok
}

// Overview returns every game's lobbies, newest first, and the blocks, the first to end first.
func (s *Store) Overview() ([]AdminLobby, []Block) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	s.sweep(now)
	lobbies := make([]AdminLobby, 0, len(s.entries))
	for _, e := range s.entries {
		lobbies = append(lobbies, AdminLobby{Lobby: e.view(now), SeenSeconds: int64(now.Sub(e.seen) / time.Second)})
	}
	sort.Slice(lobbies, func(i, j int) bool {
		if a, b := lobbies[i].AgeSeconds, lobbies[j].AgeSeconds; a != b {
			return a < b
		}
		return lobbies[i].ID < lobbies[j].ID
	})
	blocks := make([]Block, 0, len(s.blocks))
	for _, b := range s.blocks {
		blocks = append(blocks, b.view(now))
	}
	sort.Slice(blocks, func(i, j int) bool {
		if !blocks[i].Until.Equal(blocks[j].Until) {
			return blocks[i].Until.Before(blocks[j].Until)
		}
		return blocks[i].ID < blocks[j].ID
	})
	return lobbies, blocks
}

func (b *block) view(now time.Time) Block {
	v := b.info
	v.LeftSeconds = int64(b.until.Sub(now) / time.Second)
	return v
}
