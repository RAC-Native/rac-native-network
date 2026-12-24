package network

// Whatever a stranger can send, and whatever a chat log's file can hold. `go test` runs the seeds here; for longer:
//
//	go test -fuzz FuzzRequests ./internal/network

import (
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// no request gets a 5xx (a panic is one), and the list that players read stays readable
func FuzzRequests(f *testing.F) {
	lobby := game("K7QM-2XA", `,"region":"eu","mode":"coop"`)
	f.Add("POST", "/v1/games/1/lobbies", "", lobby)
	f.Add("GET", "/v1/games/1/lobbies?sim=abc&protocol_major=1&full=0&limit=5&offset=1", "", "")
	f.Add("PUT", "/v1/games/1/lobbies/ID", "TOKEN", `{"players":2,"max_players":4}`)
	f.Add("DELETE", "/v1/games/1/lobbies/ID", "TOKEN", "")
	f.Add("POST", "/v1/games/1/chats", "", `{"title":"Veldin together","build":"rac1 dev","mode":"coop"}`)
	f.Add("POST", "/v1/games/1/chats/CHAT/lines", "SAY", `{"lines":[{"n":1,"member":2,"name":"Ania","text":"ciao"}]}`)
	f.Add("GET", "/v1/admin/chats/CHAT?after=1", adminToken, "")
	f.Add("GET", "/v1/admin/chats.zip?game=1&ids=CHAT", adminToken, "")
	f.Add("GET", "/v1/admin/overview", adminToken, "")
	f.Add("GET", "/admin/", "", "")
	f.Fuzz(func(t *testing.T, method, path, token, body string) {
		if !strings.HasPrefix(path, "/") || method == "" || strings.Trim(method, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			return
		}
		c := newChatRig(t, nil)
		made := c.call("POST", "/v1/games/1/lobbies", "", lobby)
		log := c.open("1")
		at := strings.NewReplacer("ID", made.Lobby.ID, "CHAT", log.ID).Replace(path)
		q := httptest.NewRequest(method, "/", strings.NewReader(body))
		u, err := q.URL.Parse(at)
		if err != nil || u.Host != "" {
			return
		}
		q.URL, q.RequestURI = u, at
		q.RemoteAddr = "203.0.113.9:4000"
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+strings.NewReplacer("TOKEN", made.Token, "SAY", log.Token).Replace(token))
		}
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, q)
		if w.Code >= 500 {
			t.Fatalf("%s %q: %d %s", method, at, w.Code, w.Body)
		}
		l := c.call("GET", "/v1/games/1/lobbies", "", "")
		if l.Status != 200 {
			t.Fatalf("the list after it: %d", l.Status)
		}
		for _, x := range l.Lobbies {
			if len(x.Name) > 48 || strings.ContainsAny(x.Name, "\r\n\x1b") || x.Players > x.MaxPlayers {
				t.Fatalf("listed: %+v", x)
			}
		}
	})
}

func FuzzTexts(f *testing.F) {
	for _, s := range []string{"K7QM-2XA", "k7qm 2xa", "K7QM-2XA@relay", " Ratchet\n", "a\xc3", "\u202eabc", "203.0.113.5, 10.0.0.1", "::1"} {
		f.Add(s)
	}
	trusted, err := ParseProxies("10.0.0.0/8")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if out, err := text("name", s, 48); err == nil {
			again, err := text("name", out, 48)
			if err != nil || again != out || len(out) > 48 || !utf8.ValidString(out) || strings.ContainsAny(out, "\r\n\x1b\u202e") {
				t.Fatalf("%q -> %q -> %q, %v", s, out, again, err)
			}
		}
		if code, err := normalizeCode(s); err == nil {
			if again, err := normalizeCode(code); err != nil || again != code || len(code) != 8 {
				t.Fatalf("%q -> %q -> %q, %v", s, code, again, err)
			}
		}
		ParseProxies(s)
		q := httptest.NewRequest("GET", "/", nil)
		q.RemoteAddr = "203.0.113.5:4000"
		q.Header.Set("X-Forwarded-For", s)
		if a := clientIP(q, trusted); a != netip.MustParseAddr("203.0.113.5") {
			t.Fatalf("a caller names its own address: %q -> %v", s, a)
		}
		q.RemoteAddr = "10.0.0.1:4000"
		if a := clientIP(q, trusted); !a.IsValid() {
			t.Fatalf("no address: %q", s)
		}
	})
}

// a log's file with anything in it (a disk that filled, a hand that edited it) never stops the server
func FuzzChatFile(f *testing.F) {
	start := `{"type":"start","id":"0123456789abcdef","game_id":1,"title":"t","at":"2026-12-20T16:40:00Z"}` + "\n"
	f.Add([]byte(start + `{"type":"line","seq":1,"n":1,"name":"Ania","text":"ciao","at":"2026-12-20T16:41:00Z"}` + "\n"))
	f.Add([]byte(start + `{"type":"line","seq":1,"n":1,"na{"type":"end","at":"2026-12-20T16:41:00Z"}` + "\n"))
	f.Add([]byte(start + strings.Repeat("x", 70<<10) + "\n"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a"+chatSuffix), b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := OpenChatStore(ChatConfig{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range s.List() {
			if _, _, err := s.Lines(l.ID, 0); err != nil {
				t.Fatal(err)
			}
		}
	})
}
