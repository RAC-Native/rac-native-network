package network

import (
	"archive/zip"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed admin
var adminFiles embed.FS

const maxLinesBody = 64 << 10

// ChatAdmin is how the operator reaches the logs.
type ChatAdmin struct {
	Token string         // the admin token; empty: no admin pages or API at all
	Allow []netip.Prefix // not empty: only callers from these addresses
}

func (s *Server) chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/games/{game}/chats", s.chatOpen)
	mux.HandleFunc("POST /v1/games/{game}/chats/{id}/lines", s.chatLines)
	mux.HandleFunc("DELETE /v1/games/{game}/chats/{id}", s.chatClose)

	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /admin/{file...}", s.adminPage)
	mux.HandleFunc("GET /v1/admin/chats", s.admin(s.adminList))
	mux.HandleFunc("GET /v1/admin/chats.zip", s.admin(s.adminZip))
	mux.HandleFunc("GET /v1/admin/chats/{id}", s.admin(s.adminLines))
	mux.HandleFunc("GET /v1/admin/chats/{id}/file", s.admin(s.adminFile))
	mux.HandleFunc("DELETE /v1/admin/chats/{id}", s.admin(s.adminRemove))
}

func (s *Server) chatInfo() map[string]any {
	if s.cfg.Chat == nil {
		return map[string]any{"on": false}
	}
	return map[string]any{"on": true, "key": s.cfg.Chat.cfg.Key != "", "days": s.cfg.Chat.cfg.Days}
}

func (s *Server) chatOpen(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Chat == nil {
		fail(w, http.StatusNotFound, "not_found", "this network keeps no chat logs")
		return
	}
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	if k := s.cfg.Chat.cfg.Key; k != "" && !same(bearer(r), k) {
		fail(w, http.StatusForbidden, "wrong_token", "this network keeps chat logs only for games that have its key")
		return
	}
	var o ChatOpen
	if !read(w, r, &o) {
		return
	}
	ip := clientIP(r, s.cfg.TrustedProxies)
	if !s.chats.Allow(owner(ip)) {
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusTooManyRequests, "rate_limited", "too many new chat logs")
		return
	}
	info, token, err := s.cfg.Chat.Open(game, o, owner(ip))
	if err != nil {
		s.chatRefuse(w, err)
		return
	}
	s.cfg.Log.Info("chat log opened", "id", info.ID, "game_id", game)
	reply(w, http.StatusCreated, map[string]any{"id": info.ID, "token": token,
		"max_lines": s.cfg.Chat.cfg.MaxLogLines, "batch": maxChatBatch})
}

func (s *Server) chatLines(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Chat == nil {
		fail(w, http.StatusNotFound, "not_found", "this network keeps no chat logs")
		return
	}
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	var body struct {
		Lines []ChatSay `json:"lines"`
	}
	if !read(w, r, &body) {
		return
	}
	kept, err := s.cfg.Chat.Add(game, r.PathValue("id"), bearer(r), body.Lines)
	if err != nil {
		s.chatRefuse(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"kept": kept})
}

func (s *Server) chatClose(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Chat == nil {
		fail(w, http.StatusNotFound, "not_found", "this network keeps no chat logs")
		return
	}
	game, ok := gameOf(w, r)
	if !ok {
		return
	}
	if err := s.cfg.Chat.Close(game, r.PathValue("id"), bearer(r)); err != nil {
		s.chatRefuse(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) chatRefuse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrChatNotFound):
		fail(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrChatFull):
		fail(w, http.StatusRequestEntityTooLarge, "chat_full", err.Error())
	case errors.Is(err, ErrChatTooMany):
		fail(w, http.StatusTooManyRequests, "too_many_chats", err.Error())
	case errors.Is(err, ErrChatBusy):
		fail(w, http.StatusServiceUnavailable, "full", err.Error())
	case errors.As(err, &invalid{}), errors.Is(err, ErrToken):
		s.refuse(w, err)
	default:
		s.cfg.Log.Error("chat log", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "the log could not be written")
	}
}

// same compares two secrets in constant time.
func same(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// adminAllowed says whether the caller may reach the admin pages at all. Everything about them is a 404 otherwise.
func (s *Server) adminAllowed(r *http.Request) bool {
	if s.cfg.Admin.Token == "" || s.cfg.Chat == nil {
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

func (s *Server) adminList(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{"chats": s.cfg.Chat.List()})
}

func (s *Server) adminLines(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	info, lines, err := s.cfg.Chat.Lines(r.PathValue("id"), max(after, 0))
	if err != nil {
		s.chatRefuse(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"chat": info, "lines": lines})
}

// zoneOf reads ?offset=, the caller's minutes east of UTC (Rome in winter: 60), for the times in a text download.
func zoneOf(r *http.Request) *time.Location {
	m, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if err != nil || m < -14*60 || m > 14*60 {
		return time.UTC
	}
	sign := "+"
	if m < 0 {
		sign = "-"
	}
	a := max(m, -m)
	return time.FixedZone(fmt.Sprintf("UTC%s%02d:%02d", sign, a/60, a%60), m*60)
}

func (s *Server) adminFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch r.URL.Query().Get("format") {
	case "jsonl":
		info, path, err := s.cfg.Chat.Path(id)
		if err != nil {
			s.chatRefuse(w, err)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			s.chatRefuse(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="`+info.File+`"`)
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		io.Copy(w, f)
	case "", "txt":
		info, lines, err := s.cfg.Chat.Lines(id, 0)
		if err != nil {
			s.chatRefuse(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.TrimSuffix(info.File, chatSuffix)+`.txt"`)
		io.WriteString(w, ChatText(info, lines, zoneOf(r)))
	default:
		fail(w, http.StatusBadRequest, "invalid", "format: txt or jsonl")
	}
}

// adminZip gives every log, as text and as its file, in one archive.
func (s *Server) adminZip(w http.ResponseWriter, r *http.Request) {
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="chat-`+time.Now().UTC().Format("2006-01-02_150405")+`.zip"`)
	z := zip.NewWriter(w)
	defer z.Close()
	zone := zoneOf(r)
	for _, c := range s.cfg.Chat.List() {
		info, lines, err := s.cfg.Chat.Lines(c.ID, 0)
		if err != nil {
			continue
		}
		dir := strconv.FormatUint(uint64(info.GameID), 10) + "/"
		if f, err := z.CreateHeader(&zip.FileHeader{Name: dir + strings.TrimSuffix(info.File, chatSuffix) + ".txt", Method: zip.Deflate, Modified: info.Last}); err == nil {
			io.WriteString(f, ChatText(info, lines, zone))
		}
		_, path, err := s.cfg.Chat.Path(c.ID)
		if err != nil {
			continue
		}
		src, err := os.Open(path)
		if err != nil {
			continue
		}
		if f, err := z.CreateHeader(&zip.FileHeader{Name: dir + info.File, Method: zip.Deflate, Modified: info.Last}); err == nil {
			io.Copy(f, src)
		}
		src.Close()
	}
}

func (s *Server) adminRemove(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Chat.Remove(r.PathValue("id")); err != nil {
		s.chatRefuse(w, err)
		return
	}
	s.cfg.Log.Info("chat log deleted", "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
