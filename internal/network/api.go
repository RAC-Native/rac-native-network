package network

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const (
	maxBody  = 8 << 10
	maxList  = 200
	ServerID = "rac-native-network"
)

// Config is what the operator chooses.
type Config struct {
	Name           string // shown to players
	Message        string // a line for players (news, rules), optional
	Version        string
	Relay          string // the relay's public "host:port"; empty: none, only hosts with an open port can be listed
	Heartbeat      time.Duration
	TrustedProxies []netip.Prefix
	AllowPrivate   bool       // list hosts with a private address (a network for one LAN)
	Chat           *ChatStore // nil: no chat logs (chat.go)
	Admin          Admin      // who runs the network (admin.go)
	Log            *slog.Logger
}

type invalid struct{ error }

// Server answers the API over a Store.
type Server struct {
	cfg     Config
	store   *Store
	all     *Limiter // every request
	creates *Limiter // new lobbies
	chats   *Limiter // new chat logs
	logins  *Limiter // wrong admin tokens
}

func NewServer(cfg Config, store *Store) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Server{cfg: cfg, store: store, all: NewLimiter(5, 60), creates: NewLimiter(0.1, 10),
		chats: NewLimiter(1.0/300, 6), logins: NewLimiter(1.0/60, 10)}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /v1/info", s.info)
	mux.HandleFunc("GET /v1/games/{game}/lobbies", s.list)
	mux.HandleFunc("POST /v1/games/{game}/lobbies", s.create)
	mux.HandleFunc("GET /v1/games/{game}/lobbies/{id}", s.get)
	mux.HandleFunc("PATCH /v1/games/{game}/lobbies/{id}", s.update)
	mux.HandleFunc("DELETE /v1/games/{game}/lobbies/{id}", s.remove)
	s.chatRoutes(mux)
	s.adminRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { // net/http would log it with the caller's address
			if p := recover(); p != nil {
				s.cfg.Log.Error("panic", "what", p, "stack", string(debug.Stack()))
				fail(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path != "/healthz" {
			ip := clientIP(r, s.cfg.TrustedProxies)
			if !ip.IsValid() {
				fail(w, http.StatusBadRequest, "bad_request", "no client address")
				return
			}
			if !s.all.Allow(owner(ip)) {
				h.Set("Retry-After", "5")
				fail(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
				return
			}
		}
		limit := int64(maxBody)
		if strings.HasSuffix(r.URL.Path, "/lines") {
			limit = maxLinesBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) home(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "%s\nRAC Native Network %s\n%d games listed\n", s.cfg.Name, s.cfg.Version, s.store.Count())
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{
		"service":     ServerID,
		"api":         []int{1},
		"version":     s.cfg.Version,
		"name":        s.cfg.Name,
		"message":     s.cfg.Message,
		"relay":       s.cfg.Relay,
		"heartbeat_s": int(s.cfg.Heartbeat / time.Second),
		"expiry_s":    int(s.store.Expiry / time.Second),
		"chat_log":    s.chatInfo(),
	})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	number := func(key string, bits int) (uint64, bool, error) {
		if !q.Has(key) {
			return 0, false, nil
		}
		n, err := strconv.ParseUint(q.Get(key), 10, bits)
		if err != nil {
			err = fmt.Errorf("%s: not a number", key)
		}
		return n, true, err
	}
	major, byMajor, err1 := number("protocol_major", 16)
	limit, limited, err2 := number("limit", 16)
	if err := errors.Join(err1, err2); err != nil {
		fail(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if !limited || limit > maxList {
		limit = maxList
	}
	joinable := q.Get("joinable") == "1"
	lobbies, total := s.store.List(func(l *Lobby) bool {
		return l.GameID == game && (!byMajor || l.ProtocolMajor == uint16(major)) && (!q.Has("sim") || l.Sim == q.Get("sim")) &&
			(!q.Has("mode") || l.Mode == q.Get("mode")) && (!joinable || l.Joinable())
	}, int(limit))
	reply(w, http.StatusOK, map[string]any{"lobbies": lobbies, "total": total})
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	var c Create
	if !read(w, r, &c) {
		return
	}
	ip := clientIP(r, s.cfg.TrustedProxies)
	l, err := s.lobby(game, &c, ip)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if !s.creates.Allow(owner(ip)) {
		w.Header().Set("Retry-After", "10")
		fail(w, http.StatusTooManyRequests, "rate_limited", "too many new lobbies")
		return
	}
	l, token, err := s.store.Add(l, owner(ip))
	if err != nil {
		s.refuse(w, err)
		return
	}
	s.cfg.Log.Info("listed", "id", l.ID, "game_id", l.GameID, "players", l.Players, "max", l.MaxPlayers)
	reply(w, http.StatusCreated, map[string]any{"token": token, "lobby": l})
}

// lobby checks a new lobby's fields.
func (s *Server) lobby(game uint32, c *Create, ip netip.Addr) (Lobby, error) {
	l := Lobby{GameID: game, ProtocolMajor: c.ProtocolMajor, State: StateLobby}
	var err error
	if c.ProtocolMajor == 0 {
		return l, errors.New("protocol_major: required")
	}
	if l.Sim, err = text("sim", c.Sim, 64); err != nil {
		return l, err
	}
	if l.Sim == "" {
		return l, errors.New("sim: required")
	}
	if err = checkKey(c.Key); err != nil {
		return l, err
	}
	l.Key = c.Key
	switch {
	case (c.Code == "") == (c.Port == 0):
		return l, errors.New("one of code and port: required")
	case c.Code != "":
		if s.cfg.Relay == "" {
			return l, errors.New("code: this network has no relay")
		}
		if l.Join.Code, err = normalizeCode(c.Code); err != nil {
			return l, err
		}
	default:
		if c.Port < 1024 || c.Port > 65535 {
			return l, errors.New("port: 1024 to 65535")
		}
		// the caller's own address, so nobody can point players at someone else's machine
		if !s.cfg.AllowPrivate && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
			return l, errors.New("port: your address is private, use the relay's code")
		}
		l.Join.Address = netip.AddrPortFrom(ip, uint16(c.Port)).String()
	}
	return l, c.apply(&l)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	l, err := s.store.Get(game, r.PathValue("id"))
	if err != nil {
		s.refuse(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"lobby": l})
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	var u Update
	if !read(w, r, &u) {
		return
	}
	l, err := s.store.Update(game, r.PathValue("id"), bearer(r), &u)
	if err != nil {
		s.refuse(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"lobby": l})
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	if err := s.store.Remove(game, r.PathValue("id"), bearer(r)); err != nil {
		s.refuse(w, err)
		return
	}
	s.cfg.Log.Info("removed", "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) refuse(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.As(err, &invalid{}):
		status, code = http.StatusBadRequest, "invalid"
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrToken):
		status, code = http.StatusForbidden, "wrong_token"
	case errors.Is(err, ErrBlocked):
		status, code = http.StatusForbidden, "blocked"
	case errors.Is(err, ErrListed):
		status, code = http.StatusConflict, "already_listed"
	case errors.Is(err, ErrTooMany):
		status, code = http.StatusTooManyRequests, "too_many_lobbies"
	case errors.Is(err, ErrFull):
		status, code = http.StatusServiceUnavailable, "full"
	}
	fail(w, status, code, err.Error())
}

// gameOf reads the game in the path. Every game has its own list, and no request spans two.
func gameOf(w http.ResponseWriter, r *http.Request) (uint32, bool) {
	n, err := strconv.ParseUint(r.PathValue("game"), 10, 32)
	if err != nil || n == 0 {
		fail(w, http.StatusBadRequest, "invalid", "game: a number from 1")
		return 0, false
	}
	return uint32(n), true
}

func bearer(r *http.Request) string {
	t, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return t
}

// read takes a JSON body. Unknown fields are ignored: a newer game can send more than this server knows.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			fail(w, http.StatusRequestEntityTooLarge, "too_large", "the request is too large")
		} else {
			fail(w, http.StatusBadRequest, "invalid", "not the JSON expected")
		}
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	reply(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
