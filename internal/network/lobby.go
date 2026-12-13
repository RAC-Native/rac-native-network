// Package network is the RAC Native Network's lobby directory: hosts list their games, players find one and join it with
// the engine's session code (rac::net, code.h). It carries no game traffic. docs/protocol.md describes the API.
package network

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// A lobby's state, as the host reports it.
const (
	StateLobby   = "lobby"
	StatePlaying = "playing"
)

// Join says how to reach a game: exactly one of the two is set.
type Join struct {
	// Code is a session code of this network's relay, "K7QM-2XA" (never "@relay": the relay is in /v1/info).
	Code string `json:"code,omitempty"`
	// Address is "ip:port" of a host with an open port. The IP is the one the host called from, never one it wrote.
	Address string `json:"address,omitempty"`
}

// Lobby is a listed game, as players see it.
type Lobby struct {
	ID            string            `json:"id"`
	GameID        uint32            `json:"game_id"`
	Sim           string            `json:"sim"`
	ProtocolMajor uint16            `json:"protocol_major"`
	Build         string            `json:"build,omitempty"`
	Name          string            `json:"name"`
	Mode          string            `json:"mode,omitempty"`
	Map           string            `json:"map,omitempty"`
	Players       int               `json:"players"`
	MaxPlayers    int               `json:"max_players"`
	State         string            `json:"state"`
	Password      bool              `json:"password"`
	DropIn        bool              `json:"drop_in"`
	Extra         map[string]string `json:"extra,omitempty"`
	Join          Join              `json:"join"`
	// Key is the host's public key (the engine's host_key.h). Players accept no other host, so the relay cannot pose as it.
	Key        string `json:"key"`
	AgeSeconds int64  `json:"age_s"`
}

// Joinable says whether a new player could get in now.
func (l *Lobby) Joinable() bool {
	return l.Players < l.MaxPlayers && (l.State == StateLobby || l.DropIn)
}

// Update holds the fields a host sends. A nil field is left as it is, so {} is a plain heartbeat.
type Update struct {
	Build      *string            `json:"build"`
	Name       *string            `json:"name"`
	Mode       *string            `json:"mode"`
	Map        *string            `json:"map"`
	Players    *int               `json:"players"`
	MaxPlayers *int               `json:"max_players"`
	State      *string            `json:"state"`
	Password   *bool              `json:"password"`
	DropIn     *bool              `json:"drop_in"`
	Extra      *map[string]string `json:"extra"`
}

// Create is a new lobby: an Update and what never changes for its life.
type Create struct {
	Update
	Sim           string `json:"sim"`
	ProtocolMajor uint16 `json:"protocol_major"`
	Key           string `json:"key"`
	Code          string `json:"code"` // either the relay's session code ...
	Port          int    `json:"port"` // ... or an open UDP port on the calling machine
}

// apply writes the update into l, or changes nothing and says what is wrong.
func (u *Update) apply(l *Lobby) error {
	n := *l
	for _, f := range []struct {
		name string
		from *string
		to   *string
		max  int
	}{
		{"build", u.Build, &n.Build, 64}, {"name", u.Name, &n.Name, 48},
		{"mode", u.Mode, &n.Mode, 32}, {"map", u.Map, &n.Map, 48},
	} {
		if f.from == nil {
			continue
		}
		s, err := text(f.name, *f.from, f.max)
		if err != nil {
			return err
		}
		*f.to = s
	}
	if u.Players != nil {
		n.Players = *u.Players
	}
	if u.MaxPlayers != nil {
		n.MaxPlayers = *u.MaxPlayers
	}
	if u.State != nil {
		n.State = *u.State
	}
	if u.Password != nil {
		n.Password = *u.Password
	}
	if u.DropIn != nil {
		n.DropIn = *u.DropIn
	}
	if u.Extra != nil {
		if len(*u.Extra) > 16 {
			return errors.New("extra: at most 16 entries")
		}
		n.Extra = make(map[string]string, len(*u.Extra))
		for k, v := range *u.Extra {
			k, err := text("extra key", k, 32)
			if err != nil {
				return err
			}
			if n.Extra[k], err = text("extra value", v, 64); err != nil {
				return err
			}
		}
	}
	switch {
	case n.Name == "":
		return errors.New("name: required")
	case n.MaxPlayers < 1 || n.MaxPlayers > 64:
		return errors.New("max_players: 1 to 64")
	case n.Players < 0 || n.Players > n.MaxPlayers:
		return errors.New("players: 0 to max_players")
	case n.State != StateLobby && n.State != StatePlaying:
		return fmt.Errorf("state: %q or %q", StateLobby, StatePlaying)
	}
	*l = n
	return nil
}

// text cleans a short line that other players' games will draw: no controls, line breaks, direction changes or zero-width
// characters. A name is cleaned, not refused, so a player with an odd one can still host.
func text(field, s string, max int) (string, error) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if len(s) > max {
		return "", fmt.Errorf("%s: at most %d bytes", field, max)
	}
	return s, nil
}

// checkKey accepts 32 bytes in base64url without padding, in their one spelling.
func checkKey(s string) error {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != 32 || len(s) != 43 {
		return errors.New("key: the host's public key, 43 characters of base64url, is required")
	}
	return nil
}

const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// normalizeCode reads a session code by the engine's rules (code.cpp) and writes it as "K7QM-2XA".
func normalizeCode(s string) (string, error) {
	if strings.Contains(s, "@") {
		return "", errors.New("code: only codes of this network's relay, without @relay")
	}
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		switch c {
		case '-', ' ':
			continue
		case 'I', 'L':
			c = '1'
		case 'O':
			c = '0'
		}
		if !strings.ContainsRune(codeAlphabet, c) || b.Len() == 8 {
			return "", errors.New("code: not a session code")
		}
		if b.Len() == 4 {
			b.WriteByte('-')
		}
		b.WriteRune(c)
	}
	if b.Len() != 8 {
		return "", errors.New("code: not a session code")
	}
	return b.String(), nil
}
