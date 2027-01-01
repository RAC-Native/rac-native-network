package network

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const adminToken = "0123456789abcdef0123456789abcdef"

type chatRig struct {
	*rig
	dir  string
	chat *ChatStore
}

func newChatRig(t *testing.T, change func(*ChatConfig), admin ...Admin) *chatRig {
	c := &chatRig{dir: t.TempDir()}
	var now *time.Time
	cfg := ChatConfig{Dir: c.dir, Now: func() time.Time {
		if now == nil {
			return time.Unix(1_800_000_000, 0)
		}
		return *now
	}}
	if change != nil {
		change(&cfg)
	}
	var err error
	c.rig = newRig(t, func(s *Config) {
		s.Admin = Admin{Token: adminToken}
		if len(admin) > 0 {
			s.Admin = admin[0]
		}
		if c.chat, err = OpenChatStore(cfg); err != nil {
			t.Fatal(err)
		}
		s.Chat = c.chat
	})
	now = &c.rig.now
	return c
}

// raw makes a request and gives the status, the body and the headers.
func (r *rig) raw(method, path, token, body string, from ...string) *httptest.ResponseRecorder {
	r.t.Helper()
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.RemoteAddr = "203.0.113.5:4000"
	if len(from) > 0 {
		q.RemoteAddr = from[0]
	}
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	return w
}

func (r *rig) json(method, path, token, body string, into any, from ...string) int {
	r.t.Helper()
	w := r.raw(method, path, token, body, from...)
	if into != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			r.t.Fatalf("%s %s: %v in %s", method, path, err, w.Body)
		}
	}
	return w.Code
}

type opened struct {
	ID, Token string
	Error     struct{ Code string }
}

func (c *chatRig) open(game string) opened {
	c.t.Helper()
	var o opened
	if s := c.json("POST", "/v1/games/"+game+"/chats", "", `{"title":"Veldin together","build":"rac1 dev","mode":"coop"}`, &o); s != 201 {
		c.t.Fatalf("open: %d %+v", s, o)
	}
	return o
}

type adminLines struct {
	Chat  ChatInfo
	Lines []ChatLine
}

func TestChatLog(t *testing.T) {
	c := newChatRig(t, nil)
	o := c.open("1")
	if len(o.ID) != 16 || len(o.Token) != 64 {
		t.Fatalf("%+v", o)
	}
	path := "/v1/games/1/chats/" + o.ID
	var kept struct{ Kept int }
	if s := c.json("POST", path+"/lines", o.Token, `{"lines":[{"n":1,"member":0,"name":"Daino","text":"ciao"},{"n":2,"member":1,"name":"Ania","text":"  the wrench\u0007 glitch  "}]}`, &kept); s != 200 || kept.Kept != 2 {
		t.Fatalf("%d %+v", s, kept)
	}
	// sent again after a lost answer: kept once; an empty text is not kept
	c.now = c.now.Add(time.Minute)
	if s := c.json("POST", path+"/lines", o.Token, `{"lines":[{"n":2,"name":"Ania","text":"the wrench glitch"},{"n":3,"name":"Daino","text":"  "},{"n":4,"name":"Daino","text":"<b>x</b>"}]}`, &kept); s != 200 || kept.Kept != 1 {
		t.Fatalf("%d %+v", s, kept)
	}
	if s := c.raw("POST", path+"/lines", "wrong", `{"lines":[]}`).Code; s != 403 {
		t.Fatalf("wrong token: %d", s)
	}
	if s := c.raw("POST", "/v1/games/2/chats/"+o.ID+"/lines", o.Token, `{"lines":[]}`).Code; s != 404 {
		t.Fatalf("another game's: %d", s)
	}
	if s := c.raw("POST", path+"/lines", o.Token, `{"lines":[{"n":0,"text":"x"}]}`).Code; s != 400 {
		t.Fatalf("number 0: %d", s)
	}

	var a adminLines
	if s := c.json("GET", "/v1/admin/chats/"+o.ID, adminToken, "", &a); s != 200 || len(a.Lines) != 3 || !a.Chat.Open || a.Chat.Lines != 3 {
		t.Fatalf("%d %+v", s, a)
	}
	if l := a.Lines; l[1].Text != "the wrench glitch" || l[1].Name != "Ania" || l[1].Member != 1 || l[2].Text != "<b>x</b>" || l[2].Seq != 3 {
		t.Fatalf("%+v", l)
	}
	if s := c.json("GET", "/v1/admin/chats/"+o.ID+"?after=2", adminToken, "", &a); s != 200 || len(a.Lines) != 1 || a.Lines[0].Number != 4 {
		t.Fatalf("after: %+v", a)
	}

	if s := c.raw("DELETE", path, o.Token, "").Code; s != 204 {
		t.Fatalf("close: %d", s)
	}
	if s := c.raw("POST", path+"/lines", o.Token, `{"lines":[{"n":9,"text":"late"}]}`).Code; s != 404 {
		t.Fatalf("closed: %d", s)
	}

	w := c.raw("GET", "/v1/admin/chats/"+o.ID+"/file?format=txt&offset=60", adminToken, "")
	txt := w.Body.String()
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), ".txt") ||
		!strings.Contains(txt, "Veldin together - game 1, coop, rac1 dev") || !strings.Contains(txt, "] Ania: the wrench glitch\n") ||
		!strings.Contains(txt, "UTC+01:00") {
		t.Fatalf("%d %s", w.Code, txt)
	}
	w = c.raw("GET", "/v1/admin/chats/"+o.ID+"/file?format=jsonl", adminToken, "")
	if n := strings.Count(w.Body.String(), "\n"); w.Code != 200 || n != 5 { // start, 3 lines, end
		t.Fatalf("%d %d %s", w.Code, n, w.Body)
	}

	// what is on disk comes back after a restart
	again, err := OpenChatStore(ChatConfig{Dir: c.dir, Now: func() time.Time { return c.now }})
	if err != nil {
		t.Fatal(err)
	}
	list := again.List()
	if len(list) != 1 || list[0].Lines != 3 || list[0].Open || list[0].Title != "Veldin together" || list[0].Bytes <= a.Chat.Bytes {
		t.Fatalf("%+v", list)
	}
}

func TestAdmin(t *testing.T) {
	c := newChatRig(t, nil)
	o := c.open("3")
	c.json("POST", "/v1/games/3/chats/"+o.ID+"/lines", o.Token, `{"lines":[{"n":1,"name":"P1","text":"hello"}]}`, nil)

	if s := c.raw("GET", "/v1/admin/chats", "", "").Code; s != 401 {
		t.Fatalf("no token: %d", s)
	}
	var l struct{ Chats []ChatInfo }
	if s := c.json("GET", "/v1/admin/chats", adminToken, "", &l); s != 200 || len(l.Chats) != 1 || l.Chats[0].GameID != 3 || !l.Chats[0].Open {
		t.Fatalf("%d %+v", s, l)
	}
	page := c.raw("GET", "/admin/", "", "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "app.js") || !strings.Contains(page.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("%d %v", page.Code, page.Header())
	}
	for _, p := range []string{"/admin/app.js", "/admin/admin.css"} {
		if s := c.raw("GET", p, "", "").Code; s != 200 {
			t.Fatalf("%s: %d", p, s)
		}
	}
	for _, p := range []string{"/admin/../chat.go", "/admin/nope.js", "/admin/admin/app.js"} {
		if s := c.raw("GET", p, "", "").Code; s == 200 {
			t.Fatalf("%s served", p)
		}
	}

	w := c.raw("GET", "/v1/admin/chats.zip?offset=60", adminToken, "")
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(z.File) != 2 || !strings.HasPrefix(z.File[0].Name, "3/") {
		t.Fatalf("%v %d", err, w.Code)
	}
	f, _ := z.File[0].Open()
	b, _ := io.ReadAll(f)
	if !strings.Contains(string(b), "] P1: hello") {
		t.Fatalf("%s", b)
	}

	if s := c.raw("DELETE", "/v1/admin/chats/"+o.ID, adminToken, "").Code; s != 204 {
		t.Fatalf("delete: %d", s)
	}
	if files, _ := filepath.Glob(filepath.Join(c.dir, "3", "*")); len(files) != 0 {
		t.Fatalf("left: %v", files)
	}
	if s := c.raw("POST", "/v1/games/3/chats/"+o.ID+"/lines", o.Token, `{"lines":[{"n":2,"text":"x"}]}`).Code; s != 404 {
		t.Fatalf("deleted, still written: %d", s)
	}

	// wrong tokens: a few, then a wait
	codes := map[int]int{}
	for range 12 {
		codes[c.raw("GET", "/v1/admin/chats", "wrong", "", "198.51.100.7:1").Code]++
	}
	if codes[401] != 10 || codes[429] != 2 {
		t.Fatalf("%v", codes)
	}
	if s := c.raw("GET", "/v1/admin/chats", adminToken, "", "198.51.100.7:1").Code; s != 200 {
		t.Fatalf("the right token, after: %d", s)
	}
}

func TestAdminOff(t *testing.T) {
	// no admin token: the pages are not there at all
	c := newChatRig(t, nil, Admin{})
	for _, p := range []string{"/admin/", "/v1/admin/chats", "/admin/app.js"} {
		if s := c.raw("GET", p, adminToken, "").Code; s != 404 {
			t.Fatalf("%s: %d", p, s)
		}
	}
	// only from some addresses
	c = newChatRig(t, nil, Admin{Token: adminToken, Allow: mustPrefixes(t, "192.168.1.0/24")})
	if s := c.raw("GET", "/v1/admin/chats", adminToken, "").Code; s != 404 {
		t.Fatalf("outside: %d", s)
	}
	if s := c.raw("GET", "/v1/admin/chats", adminToken, "", "192.168.1.20:5").Code; s != 200 {
		t.Fatalf("inside: %d", s)
	}
	// no chat logs: the operator still has the lobbies, and games are told
	r := newRig(t, func(s *Config) { s.Admin = Admin{Token: adminToken} })
	if w := r.raw("GET", "/v1/admin/chats", adminToken, ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"chats":[]}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, p := range []string{"/v1/admin/chats.zip", "/v1/admin/chats/x", "/v1/admin/chats/x/file"} {
		if s := r.raw("GET", p, adminToken, "").Code; s != 404 {
			t.Fatalf("%s: %d", p, s)
		}
	}
	if s := r.raw("GET", "/v1/admin/lobbies", adminToken, "").Code; s != 200 {
		t.Fatalf("%d", s)
	}
	var info struct {
		ChatLog struct{ On bool } `json:"chat_log"`
	}
	r.json("GET", "/v1/info", "", "", &info)
	if info.ChatLog.On {
		t.Fatal("on")
	}
	if s := r.raw("POST", "/v1/games/1/chats", "", `{}`).Code; s != 404 {
		t.Fatalf("%d", s)
	}
}

func mustPrefixes(t *testing.T, s string) []netip.Prefix {
	p, err := ParseProxies(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestChatKeyAndLimits(t *testing.T) {
	c := newChatRig(t, func(cfg *ChatConfig) { cfg.Key = "tester-key"; cfg.MaxPerOwner = 2; cfg.MaxLogLines = 3 })
	var info struct {
		ChatLog struct {
			On, Key bool
			Days    int
		} `json:"chat_log"`
	}
	c.json("GET", "/v1/info", "", "", &info)
	if !info.ChatLog.On || !info.ChatLog.Key {
		t.Fatalf("%+v", info)
	}
	if s := c.raw("POST", "/v1/games/1/chats", "", `{}`).Code; s != 403 {
		t.Fatalf("no key: %d", s)
	}
	var o opened
	if s := c.json("POST", "/v1/games/1/chats", "tester-key", `{"title":"a"}`, &o); s != 201 {
		t.Fatalf("%d", s)
	}
	if s := c.raw("POST", "/v1/games/1/chats", "tester-key", `{}`).Code; s != 201 {
		t.Fatalf("%d", s)
	}
	var e struct{ Error struct{ Code string } }
	if s := c.json("POST", "/v1/games/1/chats", "tester-key", `{}`, &e); s != 429 || e.Error.Code != "too_many_chats" {
		t.Fatalf("%d %+v", s, e)
	}
	if s := c.raw("POST", "/v1/games/1/chats", "tester-key", `{"title":"`+strings.Repeat("x", 49)+`"}`, "203.0.113.99:1").Code; s != 400 {
		t.Fatalf("long title: %d", s)
	}
	path := "/v1/games/1/chats/" + o.ID + "/lines"
	c.json("POST", path, o.Token, `{"lines":[{"n":1,"text":"a"},{"n":2,"text":"b"},{"n":3,"text":"c"}]}`, nil)
	if s := c.json("POST", path, o.Token, `{"lines":[{"n":4,"text":"d"}]}`, &e); s != 413 || e.Error.Code != "chat_full" {
		t.Fatalf("%d %+v", s, e)
	}
	many := `{"lines":[` + strings.Repeat(`{"n":9,"text":"x"},`, 50) + `{"n":9,"text":"x"}]}`
	if s := c.raw("POST", path, o.Token, many).Code; s != 400 {
		t.Fatalf("51 lines: %d", s)
	}

	// an idle log is closed, and a log not written to for Days goes, file and all
	c.now = c.now.Add(31 * time.Minute)
	if s := c.raw("POST", path, o.Token, `{"lines":[]}`).Code; s != 404 {
		t.Fatalf("idle: %d", s)
	}
	c.chat.cfg.Days = 1
	c.now = c.now.Add(25 * time.Hour)
	if l := c.chat.List(); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	if files, _ := filepath.Glob(filepath.Join(c.dir, "1", "*")); len(files) != 0 {
		t.Fatalf("left: %v", files)
	}
}

func TestChatNumber(t *testing.T) {
	c := newChatRig(t, func(cfg *ChatConfig) { cfg.MaxLogs = 3; cfg.MaxPerOwner = 10 })
	var ids []string
	for range 6 {
		o := c.open("1")
		c.raw("DELETE", "/v1/games/1/chats/"+o.ID, o.Token, "")
		ids = append(ids, o.ID)
		c.now = c.now.Add(time.Second) // (within the minute between two sweeps)
	}
	l := c.chat.List()
	if len(l) != 3 || l[0].ID != ids[5] || l[2].ID != ids[3] {
		t.Fatalf("%+v", l)
	}
	if entries, _ := os.ReadDir(filepath.Join(c.dir, "1")); len(entries) != 3 {
		t.Fatalf("%d files", len(entries))
	}
}

func TestChatSpace(t *testing.T) {
	c := newChatRig(t, func(cfg *ChatConfig) { cfg.MaxBytes = 1200; cfg.MaxPerOwner = 10 })
	var ids []string
	for i := range 4 {
		o := c.open("1")
		c.json("POST", "/v1/games/1/chats/"+o.ID+"/lines", o.Token, `{"lines":[{"n":1,"text":"`+strings.Repeat("y", 150)+`"}]}`, nil)
		c.raw("DELETE", "/v1/games/1/chats/"+o.ID, o.Token, "")
		ids = append(ids, o.ID)
		c.now = c.now.Add(time.Duration(i+1) * time.Minute)
	}
	l := c.chat.List()
	if len(l) == 4 || len(l) == 0 || l[0].ID != ids[3] {
		t.Fatalf("%d kept", len(l))
	}
	var total int64
	for _, x := range l {
		total += x.Bytes
	}
	if total > 1200 {
		t.Fatalf("%d bytes", total)
	}
	entries, _ := os.ReadDir(filepath.Join(c.dir, "1"))
	if len(entries) != len(l) {
		t.Fatalf("%d files, %d logs", len(entries), len(l))
	}
}

// a disk that fills in the middle of a line: nothing of that try stays, and the game's next one is read back whole
func TestChatDiskFull(t *testing.T) {
	c := newChatRig(t, nil)
	o := c.open("1")
	say := func(first int) int {
		b := fmt.Sprintf(`{"lines":[{"n":%d,"name":"Ania","text":"one"},{"n":%d,"name":"Daino","text":"two"},{"n":%d,"text":"three"}]}`,
			first, first+1, first+2)
		return c.raw("POST", "/v1/games/1/chats/"+o.ID+"/lines", o.Token, b).Code
	}
	n := 1
	for _, quarters := range []int{0, 1, 2, 3} {
		c.chat.put = func(f *os.File, b []byte) (int, error) {
			n, _ := f.Write(b[:len(b)*quarters/4])
			return n, errors.New("no space left on device")
		}
		if s := say(n); s < 500 {
			t.Fatalf("on a full disk: %d", s)
		}
		c.chat.put = (*os.File).Write
		if s := say(n); s != 200 {
			t.Fatalf("again: %d", s)
		}
		n += 3
	}
	info, lines, err := c.chat.Lines(o.ID, 0)
	if err != nil || len(lines) != n-1 {
		t.Fatalf("%d lines of %d, %v", len(lines), n-1, err)
	}
	for i, l := range lines {
		if l.Number != uint32(i+1) || l.Seq != i+1 {
			t.Fatalf("line %d: %+v", i+1, l)
		}
	}
	if st, err := os.Stat(filepath.Join(c.dir, "1", info.File)); err != nil || st.Size() != info.Bytes {
		t.Fatalf("%v bytes on the disk, %d counted, %v", st.Size(), info.Bytes, err)
	}
}

// a log that cannot be started leaves no file: nothing would ever delete it
func TestChatOpenOnAFullDisk(t *testing.T) {
	c := newChatRig(t, nil)
	c.chat.put = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, errors.New("no space left on device")
	}
	if w := c.raw("POST", "/v1/games/1/chats", "", `{"title":"Veldin together"}`); w.Code < 500 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if files, _ := os.ReadDir(filepath.Join(c.dir, "1")); len(files) != 0 {
		t.Fatalf("%d files left", len(files))
	}
	c.chat.put = (*os.File).Write
	c.open("1")
}
