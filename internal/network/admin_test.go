package network

import (
	"strings"
	"testing"
	"time"
)

type overview struct {
	Lobbies []AdminLobby
	Blocks  []Block
}

func adminRig(t *testing.T) *rig {
	return newRig(t, func(s *Config) { s.Admin = Admin{Token: adminToken} })
}

func (r *rig) overview() overview {
	r.t.Helper()
	var o overview
	if s := r.json("GET", "/v1/admin/lobbies", adminToken, "", &o); s != 200 {
		r.t.Fatalf("overview: %d", s)
	}
	return o
}

func otherKey(body string) string { return strings.Replace(body, key, "B"+key[1:], 1) }

func TestAdminNeedsTheToken(t *testing.T) {
	r := adminRig(t)
	a := r.call("POST", "/v1/games/1/lobbies", "", game("AAAA-AAA", ""))
	want(t, a, 201, "")
	for _, q := range [][3]string{
		{"GET", "/v1/admin/lobbies", ""},
		{"DELETE", "/v1/admin/lobbies/" + a.Lobby.ID, ""},
		{"POST", "/v1/admin/blocks", `{"lobby":"` + a.Lobby.ID + `","minutes":60}`},
		{"DELETE", "/v1/admin/blocks/x", ""},
	} {
		for _, token := range []string{"", a.Token} { // the host's own token is not the operator's
			if s := r.raw(q[0], q[1], token, q[2], "198.51.100.9:1").Code; s != 401 {
				t.Fatalf("%s %s: %d", q[0], q[1], s)
			}
		}
	}
	if o := r.overview(); len(o.Lobbies) != 1 || len(o.Blocks) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestOverviewSpansGames(t *testing.T) {
	r := adminRig(t)
	want(t, r.call("POST", "/v1/games/1/lobbies", "", game("AAAA-AAA", "")), 201, "")
	r.now = r.now.Add(10 * time.Second)
	want(t, r.call("POST", "/v1/games/3/lobbies", "", game("BBBB-BBB", ""), "198.51.100.1:1"), 201, "")
	o := r.overview()
	if len(o.Lobbies) != 2 || o.Lobbies[0].GameID != 3 || o.Lobbies[1].GameID != 1 || o.Lobbies[1].SeenSeconds != 10 {
		t.Fatalf("%+v", o)
	}
	body := r.raw("GET", "/v1/admin/lobbies", adminToken, "").Body.String()
	if strings.Contains(body, "203.0.113.5") || strings.Contains(body, "198.51.100.1") {
		t.Fatalf("a host's address is shown: %s", body)
	}
}

func TestUnlist(t *testing.T) {
	r := adminRig(t)
	a := r.call("POST", "/v1/games/1/lobbies", "", game("AAAA-AAA", ""))
	want(t, a, 201, "")
	path := "/v1/games/1/lobbies"
	if s := r.raw("DELETE", "/v1/admin/lobbies/"+a.Lobby.ID, adminToken, "").Code; s != 200 {
		t.Fatalf("%d", s)
	}
	if s := r.raw("DELETE", "/v1/admin/lobbies/"+a.Lobby.ID, adminToken, "").Code; s != 404 {
		t.Fatalf("twice: %d", s)
	}
	// what a game does then: a heartbeat, 404, and it lists itself again
	want(t, r.call("PATCH", path+"/"+a.Lobby.ID, a.Token, `{}`), 404, "not_found")
	want(t, r.call("POST", path, "", game("AAAA-AAA", "")), 403, "blocked")
	if n := r.call("GET", path, "", "").Total; n != 0 {
		t.Fatalf("still listed: %d", n)
	}
	// only that game: the same host may list another
	want(t, r.call("POST", path, "", game("BBBB-BBB", "")), 201, "")
	// and it may come back when the time is over
	r.now = r.now.Add(unlistFor)
	want(t, r.call("POST", path, "", game("AAAA-AAA", "")), 201, "")
	if o := r.overview(); len(o.Blocks) != 0 {
		t.Fatalf("%+v", o.Blocks)
	}
}

func TestBlockAHost(t *testing.T) {
	r := adminRig(t)
	path := "/v1/games/1/lobbies"
	a := r.call("POST", path, "", game("AAAA-AAA", ""))
	want(t, a, 201, "")
	want(t, r.call("POST", "/v1/games/2/lobbies", "", otherKey(game("BBBB-BBB", ""))), 201, "")  // same address
	want(t, r.call("POST", path, "", otherKey(game("CCCC-CCC", "")), "198.51.100.1:1"), 201, "") // someone else
	block := func(minutes string) (int, struct {
		Block   Block
		Removed int
	}) {
		var b struct {
			Block   Block
			Removed int
		}
		s := r.json("POST", "/v1/admin/blocks", adminToken, `{"lobby":"`+a.Lobby.ID+`","minutes":`+minutes+`}`, &b)
		return s, b
	}
	for _, m := range []string{"0", "-5", "43201", "9223372036854775807"} {
		if s, _ := block(m); s != 400 {
			t.Fatalf("minutes %s: %d", m, s)
		}
	}
	s, b := block("60")
	if s != 201 || b.Removed != 2 || !b.Block.Host || b.Block.Name != "Veldin" || b.Block.LeftSeconds != 3600 {
		t.Fatalf("%d %+v", s, b)
	}
	if o := r.overview(); len(o.Lobbies) != 1 || len(o.Blocks) != 1 {
		t.Fatalf("%+v", o)
	}
	want(t, r.call("POST", path, "", otherKey(game("DDDD-DDD", ""))), 403, "blocked")            // the address
	want(t, r.call("POST", path, "", game("DDDD-DDD", ""), "198.51.100.2:1"), 403, "blocked")    // the key
	want(t, r.call("POST", path, "", otherKey(game("EEEE-EEE", "")), "198.51.100.3:1"), 201, "") // neither
	if s := r.raw("DELETE", "/v1/admin/blocks/"+b.Block.ID, adminToken, "").Code; s != 204 {
		t.Fatalf("unblock: %d", s)
	}
	if s := r.raw("DELETE", "/v1/admin/blocks/"+b.Block.ID, adminToken, "").Code; s != 404 {
		t.Fatalf("unblock twice: %d", s)
	}
	want(t, r.call("POST", path, "", game("DDDD-DDD", "")), 201, "")
}
