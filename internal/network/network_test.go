package network

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type rig struct {
	t     *testing.T
	now   time.Time
	store *Store
	h     http.Handler
}

func newRig(t *testing.T, change func(*Config)) *rig {
	r := &rig{t: t, now: time.Unix(1_800_000_000, 0)}
	clock := func() time.Time { return r.now }
	r.store = NewStore(20, 3, 45*time.Second)
	r.store.Now = clock
	cfg := Config{Name: "Test", Relay: "relay.example.org:47110", Heartbeat: 15 * time.Second}
	if change != nil {
		change(&cfg)
	}
	s := NewServer(cfg, r.store)
	s.all.Now, s.creates.Now = clock, clock
	r.h = s.Handler()
	return r
}

type answer struct {
	Status  int
	Token   string
	Lobby   Lobby
	Lobbies []Lobby
	Total   int
	Error   struct{ Code, Message string }
}

func (r *rig) call(method, path, token, body string, from ...string) answer {
	r.t.Helper()
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.RemoteAddr = "203.0.113.5:4000"
	if len(from) > 0 {
		q.RemoteAddr = from[0]
	}
	if len(from) > 1 {
		q.Header.Set("X-Forwarded-For", from[1])
	}
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	a := answer{Status: w.Code}
	if w.Body.Len() > 0 && strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			r.t.Fatalf("%s %s: %v in %s", method, path, err, w.Body)
		}
	}
	return a
}

// the bytes 0 to 31
const key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

func game(code string, more string) string {
	return fmt.Sprintf(`{"sim":"abc","protocol_major":1,"name":"Veldin","players":1,"max_players":4,"key":%q,"code":%q%s}`, key, code, more)
}

func want(t *testing.T, a answer, status int, code string) {
	t.Helper()
	if a.Status != status || a.Error.Code != code {
		t.Fatalf("got %d %q (%s), want %d %q", a.Status, a.Error.Code, a.Error.Message, status, code)
	}
}

func TestLifeOfALobby(t *testing.T) {
	r := newRig(t, nil)
	a := r.call("POST", "/v1/games/1/lobbies", "", game("k7qm 2xa", `,"a_future_field":{"x":1},"extra":{"bolts":"on"}`))
	want(t, a, 201, "")
	if a.Lobby.Join.Code != "K7QM-2XA" || a.Lobby.State != StateLobby || a.Lobby.Extra["bolts"] != "on" || a.Lobby.Key != key || len(a.Token) != 64 {
		t.Fatalf("%+v", a)
	}
	path := "/v1/games/1/lobbies/" + a.Lobby.ID
	want(t, r.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", "")), 409, "already_listed")
	want(t, r.call("PATCH", path, "wrong", `{}`), 403, "wrong_token")
	want(t, r.call("PATCH", path, "", `{}`), 403, "wrong_token")
	want(t, r.call("DELETE", path, "wrong", ""), 403, "wrong_token")

	r.now = r.now.Add(30 * time.Second)
	u := r.call("PATCH", path, a.Token, `{"players":3,"state":"playing"}`)
	want(t, u, 200, "")
	if u.Lobby.Players != 3 || u.Lobby.Name != "Veldin" || u.Lobby.AgeSeconds != 30 {
		t.Fatalf("%+v", u.Lobby)
	}
	// a refused update changes nothing
	want(t, r.call("PATCH", path, a.Token, `{"name":"New","players":9}`), 400, "invalid")
	if g := r.call("GET", path, "", ""); g.Lobby.Name != "Veldin" || g.Lobby.Players != 3 {
		t.Fatalf("%+v", g.Lobby)
	}
	// the heartbeat kept it past the first expiry; without another it goes
	r.now = r.now.Add(44 * time.Second)
	want(t, r.call("GET", path, "", ""), 200, "")
	r.now = r.now.Add(time.Second)
	want(t, r.call("GET", path, "", ""), 404, "not_found")
	want(t, r.call("PATCH", path, a.Token, `{}`), 404, "not_found")

	a = r.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", ""))
	want(t, a, 201, "")
	want(t, r.call("DELETE", "/v1/games/1/lobbies/"+a.Lobby.ID, a.Token, ""), 204, "")
	if l := r.call("GET", "/v1/games/1/lobbies", "", ""); l.Total != 0 || l.Lobbies == nil {
		t.Fatalf("%+v", l)
	}
}

func TestFilters(t *testing.T) {
	r := newRig(t, nil)
	add := func(code, more string, from ...string) {
		want(t, r.call("POST", "/v1/games/1/lobbies", "", game(code, more), from...), 201, "")
	}
	add("0000-001", "")
	add("0000-002", `,"state":"playing"`)
	add("0000-003", `,"state":"playing","drop_in":true`)
	add("0000-004", `,"mode":"arena"`, "203.0.113.9:1")
	for q, n := range map[string]int{
		"": 4, "?joinable=1": 3, "?sim=abc": 4, "?sim=ab": 0, "?protocol_major=2": 0, "?mode=arena": 1, "?mode=": 3,
		"?sim=abc&protocol_major=1&mode=arena&joinable=1": 1,
	} {
		if a := r.call("GET", "/v1/games/1/lobbies"+q, "", ""); a.Status != 200 || a.Total != n || len(a.Lobbies) != n {
			t.Errorf("%q: %d of %d, want %d", q, len(a.Lobbies), a.Total, n)
		}
	}
	if a := r.call("GET", "/v1/games/1/lobbies?limit=1", "", ""); len(a.Lobbies) != 1 || a.Total != 4 {
		t.Errorf("limit: %+v", a)
	}
	want(t, r.call("GET", "/v1/games/1/lobbies?limit=x", "", ""), 400, "invalid")
}

// Nothing done for one game can see or touch another's lobbies.
func TestGamesAreApart(t *testing.T) {
	r := newRig(t, nil)
	// a game_id in the body does not count: the path's does
	a := r.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", `,"game_id":2`))
	want(t, a, 201, "")
	if a.Lobby.GameID != 1 {
		t.Fatalf("%+v", a.Lobby)
	}
	if l := r.call("GET", "/v1/games/2/lobbies", "", ""); l.Status != 200 || l.Total != 0 || len(l.Lobbies) != 0 {
		t.Fatalf("game 2 sees game 1's: %+v", l)
	}
	other := "/v1/games/2/lobbies/" + a.Lobby.ID
	want(t, r.call("GET", other, "", ""), 404, "not_found")
	want(t, r.call("PATCH", other, a.Token, `{}`), 404, "not_found")
	want(t, r.call("DELETE", other, a.Token, ""), 404, "not_found")
	if l := r.call("GET", "/v1/games/1/lobbies", "", ""); l.Total != 1 {
		t.Fatalf("%+v", l)
	}
	for _, g := range []string{"0", "-1", "x", "4294967296"} {
		want(t, r.call("GET", "/v1/games/"+g+"/lobbies", "", ""), 400, "invalid")
	}
	if l := r.call("GET", "/v1/lobbies", "", ""); l.Status != 404 {
		t.Fatal("there is a list of every game")
	}
}

func TestRefused(t *testing.T) {
	r := newRig(t, nil)
	without := func(field string) string { return strings.Replace(game("K7QM-2XA", ""), field, "", 1) }
	for what, body := range map[string]string{
		"not json":      `nope`,
		"relay in code": game("K7QM-2XA@evil.example", ""),
		"short code":    game("K7QM", ""),
		"long code":     game("K7QM-2XAA", ""),
		"alphabet":      game("K7QM-2XU", ""),
		"no code":       game("", ""),
		"both":          game("K7QM-2XA", `,"port":47100`),
		"low port":      game("", `,"port":53`),
		"state":         game("K7QM-2XA", `,"state":"ended"`),
		"blank name":    strings.Replace(game("K7QM-2XA", ""), "Veldin", `\n\u200b `, 1),
		"long mode":     game("K7QM-2XA", `,"mode":"`+strings.Repeat("x", 33)+`"`),
		"key in code":   game("K7QM-2XA#"+key, ""),
		"no name":       without(`"name":"Veldin",`),
		"no sim":        without(`"sim":"abc",`),
		"no players":    without(`"max_players":4,`),
		"no protocol":   without(`"protocol_major":1,`),
		"no key":        without(`"key":"` + key + `",`),
		"short key":     strings.Replace(game("K7QM-2XA", ""), key, key[1:], 1),
		"key alphabet":  strings.Replace(game("K7QM-2XA", ""), key, "+"+key[1:], 1),
		"key spelling":  strings.Replace(game("K7QM-2XA", ""), key, key[:42]+"9", 1), // bits past the key's
		"key and more":  strings.Replace(game("K7QM-2XA", ""), key, key+`\n`, 1),
	} {
		if a := r.call("POST", "/v1/games/1/lobbies", "", body); a.Status != 400 || a.Error.Code != "invalid" {
			t.Errorf("%s: %d %+v", what, a.Status, a.Error)
		}
	}
	want(t, r.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", `,"mode":"`+strings.Repeat("x", maxBody)+`"`)), 413, "too_large")
	if r.store.Count() != 0 {
		t.Fatal("a refused lobby was listed")
	}
	none := newRig(t, func(c *Config) { c.Relay = "" })
	want(t, none.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", "")), 400, "invalid")
}

func TestTextsAreCleaned(t *testing.T) {
	r := newRig(t, nil)
	a := r.call("POST", "/v1/games/1/lobbies", "", game("K7QM-2XA", `,"mode":" a\n\u202eb\u0000\u200b\u00e8 ","map":"日本","build":"x\ud800"`))
	want(t, a, 201, "")
	if a.Lobby.Mode != "abè" || a.Lobby.Map != "日本" {
		t.Fatalf("%+v", a.Lobby)
	}
}

func TestLimits(t *testing.T) {
	r := newRig(t, nil)
	for i := range 3 {
		want(t, r.call("POST", "/v1/games/1/lobbies", "", game(fmt.Sprintf("0000-00%d", i), "")), 201, "")
	}
	want(t, r.call("POST", "/v1/games/1/lobbies", "", game("0000-009", "")), 429, "too_many_lobbies")
	for i := range 17 { // other addresses fill the network
		want(t, r.call("POST", "/v1/games/1/lobbies", "", game(fmt.Sprintf("0000-1%02d", i), ""), fmt.Sprintf("198.51.100.%d:1", i)), 201, "")
	}
	want(t, r.call("POST", "/v1/games/1/lobbies", "", game("0000-200", ""), "198.51.100.200:1"), 503, "full")

	r = newRig(t, nil)
	for range 60 {
		want(t, r.call("GET", "/v1/games/1/lobbies", "", "", "[2001:db8::1]:1"), 200, "")
	}
	want(t, r.call("GET", "/v1/games/1/lobbies", "", "", "[2001:db8::2]:1"), 429, "rate_limited") // the same /64
	want(t, r.call("GET", "/v1/games/1/lobbies", "", "", "[2001:db8:1::1]:1"), 200, "")
	r.now = r.now.Add(time.Second)
	want(t, r.call("GET", "/v1/games/1/lobbies", "", "", "[2001:db8::1]:1"), 200, "")
	if a := r.call("GET", "/healthz", "", ""); a.Status != 200 {
		t.Fatal(a.Status)
	}
}

func TestAddressIsTheCallers(t *testing.T) {
	body := game("", `,"port":47100,"address":"192.0.2.1:53"`)
	r := newRig(t, nil)
	// not from a trusted proxy: the header is ignored
	if a := r.call("POST", "/v1/games/1/lobbies", "", body, "203.0.113.5:1", "192.0.2.1"); a.Lobby.Join.Address != "203.0.113.5:47100" {
		t.Fatalf("%+v", a)
	}
	want(t, r.call("POST", "/v1/games/1/lobbies", "", body, "192.168.1.2:1"), 400, "invalid")

	proxied := func(c *Config) { c.TrustedProxies, _ = ParseProxies("private") }
	r = newRig(t, proxied)
	for xff, addr := range map[string]string{
		"203.0.113.7":               "203.0.113.7:47100",
		"192.0.2.1, 203.0.113.8":    "203.0.113.8:47100", // the first is what the caller wrote
		"2001:db8::7":               "[2001:db8::7]:47100",
		"203.0.113.9, 172.18.0.1":   "203.0.113.9:47100",
		"junk, 203.0.113.10":        "203.0.113.10:47100",
		"::ffff:203.0.113.11":       "203.0.113.11:47100",
		"192.0.2.1,junk,172.18.0.1": "", // ends at a private address
	} {
		a := r.call("POST", "/v1/games/1/lobbies", "", body, "127.0.0.1:1", xff)
		if a.Lobby.Join.Address != addr {
			t.Errorf("%q: %q (%d), want %q", xff, a.Lobby.Join.Address, a.Status, addr)
		}
	}
	r = newRig(t, func(c *Config) { c.AllowPrivate = true })
	if a := r.call("POST", "/v1/games/1/lobbies", "", body, "192.168.1.2:1"); a.Lobby.Join.Address != "192.168.1.2:47100" {
		t.Fatalf("%+v", a)
	}
}

func TestParseProxies(t *testing.T) {
	p, err := ParseProxies("10.1.2.3, 172.18.0.0/16")
	if err != nil || len(p) != 2 || p[0] != netip.MustParsePrefix("10.1.2.3/32") {
		t.Fatal(p, err)
	}
	if _, err := ParseProxies("caddy"); err == nil {
		t.Fatal("a name was accepted")
	}
}

func TestSelfSigned(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	a, err := SelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	pa, _ := Pin(a)
	pb, _ := Pin(b)
	if pa != pb || len(pa) != 43 {
		t.Fatal("the pin changed", pa, pb)
	}
	if st, _ := os.Stat(filepath.Join(dir, "key.pem")); st.Mode().Perm() != 0o600 {
		t.Fatal("the key is readable by others")
	}
	// damaged or half missing: an error, never a new identity
	os.Remove(filepath.Join(dir, "cert.pem"))
	if _, err := SelfSigned(dir); err == nil {
		t.Fatal("a new identity replaced the old one")
	}
}

func TestLimiterStaysBounded(t *testing.T) {
	l := NewLimiter(1, 2)
	now := time.Unix(1_800_000_000, 0)
	l.Now = func() time.Time { return now }
	for i := range 3 * maxBuckets {
		l.Allow(netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}), 32))
		if len(l.buckets) > maxBuckets {
			t.Fatal(len(l.buckets))
		}
	}
}
