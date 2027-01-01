package network

// The chat log: a copy of a game's text chat, kept in files for whoever runs the network (docs/protocol.md, "Chat logs").
//
// The chat itself does not go through here: it travels inside the game's session, encrypted between the players. A host that
// chose to keep it sends the lines it numbered (the engine's chat.h) to this server as well, and they are written to a file
// per game played. Only the operator reads them, with the admin token.

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The errors a chat log can give.
var (
	ErrChatNotFound = errors.New("no such chat log (the server may have restarted: open a new one)")
	ErrChatFull     = errors.New("this chat log is full: open a new one")
	ErrChatTooMany  = errors.New("too many chat logs open from this address")
	ErrChatBusy     = errors.New("the server keeps as many chat logs open as it can")
)

const (
	chatSuffix   = ".jsonl"
	maxChatBatch = 50  // lines in one request
	maxChatText  = 512 // bytes; the engine sends at most 160
	maxChatName  = 48
)

// ChatConfig is what the operator chooses for the logs.
type ChatConfig struct {
	Dir          string        // where the files go; one folder per game id
	Key          string        // not empty: a game needs it to open a log
	Days         int           // a log not written to for this long is deleted; 0: never
	MaxBytes     int64         // all logs together; the oldest go first. 0: no limit
	MaxLogs      int           // logs kept, open or not: each has a description in memory; the oldest go first
	MaxLogBytes  int64         // one log
	MaxLogLines  int           // one log
	MaxOpen      int           // logs being written, in all
	MaxPerOwner  int           // logs being written from one address
	Idle         time.Duration // a log not written to for this long is closed (its token forgotten)
	Now          func() time.Time
	OnWriteError func(error)
}

// ChatInfo describes a log, for the operator.
type ChatInfo struct {
	ID      string    `json:"id"`
	GameID  uint32    `json:"game_id"`
	Title   string    `json:"title"`
	Build   string    `json:"build,omitempty"`
	Mode    string    `json:"mode,omitempty"`
	Started time.Time `json:"started"`
	Last    time.Time `json:"last"`
	Lines   int       `json:"lines"`
	Bytes   int64     `json:"bytes"`
	Open    bool      `json:"open"` // a game may still write to it
	File    string    `json:"file"` // its name, for downloads
}

// ChatLine is a line as kept: the host's number and sender's name, and when this server got it.
type ChatLine struct {
	Seq    int       `json:"seq"`              // its place in the log, from 1
	Number uint32    `json:"n"`                // the host's number (chat.h); a number already kept is not kept twice
	Member int       `json:"member,omitempty"` // the sender's place in the session
	Name   string    `json:"name"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// a record in a log's file: "start", then "line"s, maybe "end"
type chatRecord struct {
	Type string `json:"type"`
	// start
	ID     string `json:"id,omitempty"`
	GameID uint32 `json:"game_id,omitempty"`
	Title  string `json:"title,omitempty"`
	Build  string `json:"build,omitempty"`
	Mode   string `json:"mode,omitempty"`
	// line
	Seq    int       `json:"seq,omitempty"`
	Number uint32    `json:"n,omitempty"`
	Member int       `json:"member,omitempty"`
	Name   string    `json:"name,omitempty"`
	Text   string    `json:"text,omitempty"`
	At     time.Time `json:"at"`
}

type chatLog struct {
	info  ChatInfo
	path  string
	token [sha256.Size]byte // while open
	owner netip.Prefix
	top   uint32 // the highest host number kept
}

// ChatStore keeps the logs: their files, and in memory only what describes them.
type ChatStore struct {
	cfg ChatConfig

	mu    sync.Mutex
	logs  map[string]*chatLog
	total int64
	swept time.Time
	put   func(*os.File, []byte) (int, error) // (tests: a full disk)
}

// OpenChatStore reads what Dir already holds.
func OpenChatStore(cfg ChatConfig) (*ChatStore, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MaxLogs == 0 {
		cfg.MaxLogs = 20_000
	}
	if cfg.MaxLogBytes == 0 {
		cfg.MaxLogBytes = 2 << 20
	}
	if cfg.MaxLogLines == 0 {
		cfg.MaxLogLines = 10_000
	}
	if cfg.MaxOpen == 0 {
		cfg.MaxOpen = 200
	}
	if cfg.MaxPerOwner == 0 {
		cfg.MaxPerOwner = 4
	}
	if cfg.Idle == 0 {
		cfg.Idle = 30 * time.Minute
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &ChatStore{cfg: cfg, logs: map[string]*chatLog{}, put: (*os.File).Write}
	err := filepath.WalkDir(cfg.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, chatSuffix) {
			return err
		}
		l, err := readChatHead(path)
		if err != nil { // not one of ours, or cut short: left alone
			return nil
		}
		s.logs[l.info.ID] = l
		s.total += l.info.Bytes
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.sweep(cfg.Now())
	s.mu.Unlock()
	return s, nil
}

// readChatHead reads a file's description without keeping its lines.
func readChatHead(path string) (*chatLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	l := &chatLog{path: path}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	first := true
	for sc.Scan() {
		var r chatRecord
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if first {
			if r.Type != "start" || !validID(r.ID) {
				return nil, errors.New("not a chat log")
			}
			l.info = ChatInfo{ID: r.ID, GameID: r.GameID, Title: r.Title, Build: r.Build, Mode: r.Mode, Started: r.At, Last: r.At}
			first = false
			continue
		}
		if r.Type == "line" {
			l.info.Lines++
			l.top = max(l.top, r.Number)
		}
		if r.At.After(l.info.Last) {
			l.info.Last = r.At
		}
	}
	if first {
		return nil, errors.New("empty")
	}
	l.info.Bytes = st.Size()
	l.info.File = filepath.Base(path)
	return l, nil
}

func validID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// ChatOpen is what a game sends to open a log.
type ChatOpen struct {
	Title string `json:"title"`
	Build string `json:"build"`
	Mode  string `json:"mode"`
}

// Open starts a log and returns it with the token that writes to it.
func (s *ChatStore) Open(game uint32, o ChatOpen, owner netip.Prefix) (ChatInfo, string, error) {
	title, err := text("title", o.Title, 48)
	if err != nil {
		return ChatInfo{}, "", invalid{err}
	}
	build, err := text("build", o.Build, 64)
	if err != nil {
		return ChatInfo{}, "", invalid{err}
	}
	mode, err := text("mode", o.Mode, 32)
	if err != nil {
		return ChatInfo{}, "", invalid{err}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now().UTC()
	s.sweep(now)
	open, mine := 0, 0
	for _, l := range s.logs {
		if l.info.Open {
			open++
			if l.owner == owner {
				mine++
			}
		}
	}
	if mine >= s.cfg.MaxPerOwner {
		return ChatInfo{}, "", ErrChatTooMany
	}
	if open >= s.cfg.MaxOpen {
		return ChatInfo{}, "", ErrChatBusy
	}
	id := randomHex(8)
	for s.logs[id] != nil {
		id = randomHex(8)
	}
	dir := filepath.Join(s.cfg.Dir, strconv.FormatUint(uint64(game), 10))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ChatInfo{}, "", err
	}
	name := now.Format("2006-01-02_150405") + "_" + id + chatSuffix
	l := &chatLog{path: filepath.Join(dir, name), owner: owner, info: ChatInfo{
		ID: id, GameID: game, Title: title, Build: build, Mode: mode, Started: now, Last: now, Open: true, File: name,
	}}
	if err := s.write(l, []chatRecord{{Type: "start", ID: id, GameID: game, Title: title, Build: build, Mode: mode, At: now}}, os.O_EXCL); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			os.Remove(l.path) // (no log of ours would point to it: never deleted)
		}
		return ChatInfo{}, "", err
	}
	token := randomHex(32)
	l.token = sha256.Sum256([]byte(token))
	s.logs[id] = l
	return l.info, token, nil
}

// ChatSay is a line a host sends.
type ChatSay struct {
	Number uint32 `json:"n"`
	Member int    `json:"member"`
	Name   string `json:"name"`
	Text   string `json:"text"`
}

// Add keeps the lines that are new, and says how many it kept.
func (s *ChatStore) Add(game uint32, id, token string, lines []ChatSay) (int, error) {
	if len(lines) > maxChatBatch {
		return 0, invalid{fmt.Errorf("lines: at most %d at once", maxChatBatch)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now().UTC()
	l, err := s.writable(game, id, token, now)
	if err != nil {
		return 0, err
	}
	var add []chatRecord
	top := l.top
	for _, c := range lines {
		if c.Number == 0 {
			return 0, invalid{errors.New("n: the host's number, from 1")}
		}
		if c.Member < 0 || c.Member > 255 {
			return 0, invalid{errors.New("member: 0 to 255")}
		}
		name, err := text("name", c.Name, maxChatName)
		if err != nil {
			return 0, invalid{err}
		}
		t, err := text("text", c.Text, maxChatText)
		if err != nil {
			return 0, invalid{err}
		}
		if c.Number <= top || t == "" { // sent again after a lost answer, or nothing to keep
			continue
		}
		top = c.Number
		add = append(add, chatRecord{Type: "line", Seq: l.info.Lines + len(add) + 1, Number: c.Number, Member: c.Member, Name: name, Text: t, At: now})
	}
	if len(add) == 0 {
		l.info.Last = now
		return 0, nil
	}
	if l.info.Lines+len(add) > s.cfg.MaxLogLines {
		return 0, ErrChatFull
	}
	if err := s.write(l, add, 0); err != nil {
		return 0, err
	}
	l.top = top
	l.info.Lines += len(add)
	l.info.Last = now
	return len(add), nil
}

// Close ends a log: nothing more can be written to it.
func (s *ChatStore) Close(game uint32, id, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now().UTC()
	l, err := s.writable(game, id, token, now)
	if err != nil {
		return err
	}
	s.end(l, now)
	return nil
}

func (s *ChatStore) writable(game uint32, id, token string, now time.Time) (*chatLog, error) {
	s.sweep(now)
	l := s.logs[id]
	if l == nil || l.info.GameID != game || !l.info.Open {
		return nil, ErrChatNotFound
	}
	h := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(h[:], l.token[:]) != 1 {
		return nil, ErrToken
	}
	return l, nil
}

func (s *ChatStore) end(l *chatLog, now time.Time) {
	l.info.Open = false
	l.token = [sha256.Size]byte{}
	s.write(l, []chatRecord{{Type: "end", At: now}}, 0) // a log whose end could not be written is still a log
}

// write adds records at the end of a log's file, whole lines only: what a full disk cut short is taken off again.
func (s *ChatStore) write(l *chatLog, records []chatRecord, flag int) error {
	var b []byte
	for _, r := range records {
		j, _ := json.Marshal(r)
		b = append(append(b, j...), '\n')
	}
	n := int64(len(b))
	if l.info.Bytes+n > s.cfg.MaxLogBytes && records[0].Type != "end" {
		return ErrChatFull
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|flag, 0o600)
	if err == nil {
		_, err = s.put(f, b)
		if err2 := f.Close(); err == nil {
			err = err2
		}
		if err != nil {
			os.Truncate(l.path, l.info.Bytes)
		}
	}
	if err != nil {
		if s.cfg.OnWriteError != nil {
			s.cfg.OnWriteError(err)
		}
		return err
	}
	l.info.Bytes += n
	s.total += n
	return nil
}

// sweep closes idle logs and deletes old ones, and the oldest while all of them are over MaxBytes or more than MaxLogs.
func (s *ChatStore) sweep(now time.Time) {
	over := func() bool {
		return len(s.logs) > s.cfg.MaxLogs || (s.cfg.MaxBytes > 0 && s.total > s.cfg.MaxBytes)
	}
	if now.Sub(s.swept) < time.Minute && !over() {
		return
	}
	s.swept = now
	for _, l := range s.logs {
		if l.info.Open && now.Sub(l.info.Last) >= s.cfg.Idle {
			s.end(l, now)
		}
	}
	old := func(l *chatLog) bool {
		return s.cfg.Days > 0 && now.Sub(l.info.Last) >= time.Duration(s.cfg.Days)*24*time.Hour
	}
	var byAge []*chatLog
	for _, l := range s.logs {
		if old(l) {
			s.delete(l)
		} else if !l.info.Open {
			byAge = append(byAge, l)
		}
	}
	if over() {
		sort.Slice(byAge, func(i, j int) bool { return byAge[i].info.Last.Before(byAge[j].info.Last) })
		for _, l := range byAge {
			if !over() {
				break
			}
			s.delete(l)
		}
	}
}

func (s *ChatStore) delete(l *chatLog) {
	if err := os.Remove(l.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if s.cfg.OnWriteError != nil {
			s.cfg.OnWriteError(err)
		}
		return
	}
	s.total -= l.info.Bytes
	delete(s.logs, l.info.ID)
}

// List describes every log, the newest first.
func (s *ChatStore) List() []ChatInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.cfg.Now().UTC())
	out := make([]ChatInfo, 0, len(s.logs))
	for _, l := range s.logs {
		out = append(out, l.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	return out
}

// Lines reads a log's lines after the seq given (0: all of them).
func (s *ChatStore) Lines(id string, after int) (ChatInfo, []ChatLine, error) {
	s.mu.Lock()
	l := s.logs[id]
	if l == nil {
		s.mu.Unlock()
		return ChatInfo{}, nil, ErrChatNotFound
	}
	info, path := l.info, l.path
	s.mu.Unlock()
	lines := []ChatLine{}
	if after >= info.Lines {
		return info, lines, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return info, nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		var r chatRecord
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Type != "line" || r.Seq <= after {
			continue
		}
		lines = append(lines, ChatLine{Seq: r.Seq, Number: r.Number, Member: r.Member, Name: r.Name, Text: r.Text, At: r.At})
	}
	return info, lines, sc.Err()
}

// Path is a log's file, for a download.
func (s *ChatStore) Path(id string) (ChatInfo, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.logs[id]
	if l == nil {
		return ChatInfo{}, "", ErrChatNotFound
	}
	return l.info, l.path, nil
}

// Remove deletes a log, for the operator.
func (s *ChatStore) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.logs[id]
	if l == nil {
		return ErrChatNotFound
	}
	n := len(s.logs)
	s.delete(l)
	if len(s.logs) == n {
		return errors.New("the file could not be deleted")
	}
	return nil
}

// ChatText writes a log as people read it: "[2026-12-20 15:43:27] Daino: text", in the zone given.
func ChatText(info ChatInfo, lines []ChatLine, zone *time.Location) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s - game %d", orDash(info.Title), info.GameID)
	if info.Mode != "" {
		fmt.Fprintf(&b, ", %s", info.Mode)
	}
	if info.Build != "" {
		fmt.Fprintf(&b, ", %s", info.Build)
	}
	fmt.Fprintf(&b, "\nstarted %s (%s)\n\n", info.Started.In(zone).Format("2006-01-02 15:04:05"), zone)
	for _, l := range lines {
		fmt.Fprintf(&b, "[%s] %s: %s\n", l.At.In(zone).Format("2006-01-02 15:04:05"), orDash(l.Name), l.Text)
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
