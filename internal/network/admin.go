package network

import (
	"embed"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"time"
)

//go:embed admin
var adminFiles embed.FS

// maxBlock is the longest a host can be kept off the lists: its address may be someone else's later.
const maxBlock = 30 * 24 * time.Hour

// Admin is how the operator reaches the admin page and its API.
type Admin struct {
	Token string         // the admin token; empty: no admin pages or API at all
	Allow []netip.Prefix // not empty: only callers from these addresses
}

func (s *Server) adminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /admin/{file...}", s.adminPage)
	mux.HandleFunc("GET /v1/admin/lobbies", s.admin(s.adminLobbies))
	mux.HandleFunc("DELETE /v1/admin/lobbies/{id}", s.admin(s.adminUnlist))
	mux.HandleFunc("POST /v1/admin/blocks", s.admin(s.adminBlock))
	mux.HandleFunc("DELETE /v1/admin/blocks/{id}", s.admin(s.adminUnblock))
}

// adminAllowed says whether the caller may reach the admin pages at all. Everything about them is a 404 otherwise.
func (s *Server) adminAllowed(r *http.Request) bool {
	if s.cfg.Admin.Token == "" {
		return false
	}
	if len(s.cfg.Admin.Allow) == 0 {
		return true
	}
	ip := clientIP(r, s.cfg.TrustedProxies)
	for _, p := range s.cfg.Admin.Allow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// admin checks the admin token. A caller that keeps getting it wrong is made to wait.
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.adminAllowed(r) {
			http.NotFound(w, r)
			return
		}
		who := owner(clientIP(r, s.cfg.TrustedProxies))
		if !same(bearer(r), s.cfg.Admin.Token) {
			if !s.logins.Allow(who) {
				w.Header().Set("Retry-After", "60")
				fail(w, http.StatusTooManyRequests, "rate_limited", "too many wrong tokens")
				return
			}
			fail(w, http.StatusUnauthorized, "wrong_token", "the admin token is needed")
			return
		}
		next(w, r)
	}
}

func (s *Server) adminPage(w http.ResponseWriter, r *http.Request) {
	if !s.adminAllowed(r) {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("file")
	if name == "" {
		name = "index.html"
	}
	b, err := adminFiles.ReadFile("admin/" + name)
	if err != nil || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	switch filepath.Ext(name) {
	case ".html":
		h.Set("Content-Type", "text/html; charset=utf-8")
	case ".js":
		h.Set("Content-Type", "text/javascript; charset=utf-8")
	case ".css":
		h.Set("Content-Type", "text/css; charset=utf-8")
	}
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	w.Write(b)
}

// adminLobbies gives every game's lobbies: the one request that spans games, and only the operator's.
func (s *Server) adminLobbies(w http.ResponseWriter, _ *http.Request) {
	lobbies, blocks := s.store.Overview()
	reply(w, http.StatusOK, map[string]any{"lobbies": lobbies, "blocks": blocks})
}

func (s *Server) adminUnlist(w http.ResponseWriter, r *http.Request) {
	b, _, err := s.store.Block(r.PathValue("id"), false, unlistFor)
	if err != nil {
		s.refuse(w, err)
		return
	}
	s.cfg.Log.Info("unlisted by the operator", "id", r.PathValue("id"), "block", b.ID)
	reply(w, http.StatusOK, map[string]any{"block": b})
}

func (s *Server) adminBlock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Lobby   string `json:"lobby"`
		Minutes int64  `json:"minutes"`
	}
	if !read(w, r, &body) {
		return
	}
	if body.Minutes < 1 || body.Minutes > int64(maxBlock/time.Minute) {
		fail(w, http.StatusBadRequest, "invalid", "minutes: 1 to 43200 (30 days)")
		return
	}
	b, removed, err := s.store.Block(body.Lobby, true, time.Duration(body.Minutes)*time.Minute)
	if err != nil {
		s.refuse(w, err)
		return
	}
	s.cfg.Log.Info("host blocked by the operator", "id", body.Lobby, "block", b.ID, "minutes", body.Minutes, "removed", removed)
	reply(w, http.StatusCreated, map[string]any{"block": b, "removed": removed})
}

func (s *Server) adminUnblock(w http.ResponseWriter, r *http.Request) {
	if !s.store.Unblock(r.PathValue("id")) {
		fail(w, http.StatusNotFound, "not_found", "no such block (it may have ended)")
		return
	}
	s.cfg.Log.Info("block lifted", "block", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
