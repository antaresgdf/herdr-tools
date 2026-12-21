// Package tokens counts the tokens Claude Code and Codex used, from the
// transcripts they keep on disk, by day, model and project folder. A cache
// remembers how far each transcript was read, so a scan reads only what the
// agents appended since the last one.
package tokens

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// cacheVersion changes whenever what the cache keeps changes.
const cacheVersion = 2

// Counts are tokens of one kind of work.
type Counts struct {
	Input      int64 `json:"input"`       // not read from a cache
	Output     int64 `json:"output"`      // reasoning included
	CacheRead  int64 `json:"cache_read"`  // read from the prompt cache
	CacheWrite int64 `json:"cache_write"` // written to the prompt cache, every lifetime
	// CacheWrite1h is the part of CacheWrite kept for an hour, which costs more.
	CacheWrite1h int64 `json:"cache_write_1h"`
	Reasoning    int64 `json:"reasoning"` // part of Output, where the agent tells
	Turns        int64 `json:"turns"`     // model answers counted
}

func (c *Counts) add(o Counts) {
	c.Input += o.Input
	c.Output += o.Output
	c.CacheRead += o.CacheRead
	c.CacheWrite += o.CacheWrite
	c.CacheWrite1h += o.CacheWrite1h
	c.Reasoning += o.Reasoning
	c.Turns += o.Turns
}

// Key is what a row adds up.
type Key struct {
	Day      string `json:"day"`      // local date, 2006-01-02
	Provider string `json:"provider"` // "claude" or "codex"
	Model    string `json:"model"`
	Project  string `json:"project"` // the folder the agent ran in
}

// Row is the tokens of one key, and what they cost: nil when any of them
// can't be priced.
type Row struct {
	Key
	Counts
	Cost *float64 `json:"cost"`
}

// Record is one answer of a model.
type Record struct {
	// ID makes an answer copied into another transcript (a resumed session) count once.
	ID string
	Key
	Counts
	Prompt int64 // the request's prompt size, for prices that depend on it
}

// CostFunc prices a record; false when it can't.
type CostFunc func(Record) (float64, bool)

// fileState is how far a transcript was read and what it held.
type fileState struct {
	Size    int64
	ModTime int64
	Offset  int64 // after the last complete line read
	// Head is a hash of the first HeadLen bytes read: an append never changes
	// them, so a different hash means the transcript was written anew.
	Head    [sha256.Size]byte
	HeadLen int64
	Records []Record
	// Codex keeps running totals: a new total minus the last one is new work.
	CodexTotal Counts
	CodexModel string
	CodexCwd   string
}

type cacheFile struct {
	Version int
	Zone    string // days are local dates: another zone reads everything again
	Files   map[string]*fileState
}

// Source is a folder of transcripts of one agent.
type Source struct {
	Provider string // "claude" or "codex"
	Dir      string
}

// Scanner reads transcripts into rows.
type Scanner struct {
	Sources []Source
	Cache   string // the cache file; "" keeps nothing between scans
}

// Result is a scan's rows and how much it read.
type Result struct {
	Rows      []Row `json:"rows"`
	Files     int   `json:"files"`
	ReadBytes int64 `json:"read_bytes"`
}

// Homes are the folders where Claude Code and Codex keep their settings and transcripts.
func Homes() (claude, codex string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	claude = os.Getenv("CLAUDE_CONFIG_DIR")
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	codex = os.Getenv("CODEX_HOME")
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	}
	return claude, codex, nil
}

// DefaultSources are Claude Code's projects and Codex's sessions, archived ones too.
func DefaultSources() ([]Source, error) {
	claude, codex, err := Homes()
	if err != nil {
		return nil, err
	}
	return []Source{
		{"claude", filepath.Join(claude, "projects")},
		{"codex", filepath.Join(codex, "sessions")},
		{"codex", filepath.Join(codex, "archived_sessions")},
	}, nil
}

// Scan reads what changed since the last scan and returns rows for days on
// or after since ("" for all days), priced by cost when it is not nil.
func (s *Scanner) Scan(ctx context.Context, since string, cost CostFunc) (Result, error) {
	zone := time.Now().Location().String()
	cache := s.load(zone)
	next := &cacheFile{Version: cacheVersion, Zone: zone, Files: map[string]*fileState{}}
	var res Result
	for _, src := range s.Sources {
		err := filepath.WalkDir(src.Dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return nil // gone while walking
			}
			st, read, err := update(path, src.Provider, info, cache.Files[path])
			if err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
			next.Files[path] = st
			res.Files++
			res.ReadBytes += read
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}
	if err := s.save(next); err != nil {
		return Result{}, err
	}
	res.Rows = Sum(next.Files, since, cost)
	return res, nil
}

// Sum adds up the records of every file, in a stable file order so that the
// first transcript holding an answer is the one that counts it.
func Sum(files map[string]*fileState, since string, cost CostFunc) []Row {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	seen := map[string]bool{}
	type sum struct {
		Counts
		cost   float64
		priced bool
	}
	sums := map[Key]*sum{}
	for _, p := range paths {
		for _, r := range files[p].Records {
			if r.ID != "" {
				if seen[r.ID] {
					continue
				}
				seen[r.ID] = true
			}
			if since != "" && r.Day < since {
				continue
			}
			c := sums[r.Key]
			if c == nil {
				c = &sum{priced: cost != nil}
				sums[r.Key] = c
			}
			c.add(r.Counts)
			if c.priced {
				v, ok := cost(r)
				c.cost += v
				c.priced = ok
			}
		}
	}
	rows := make([]Row, 0, len(sums))
	for k, c := range sums {
		row := Row{Key: k, Counts: c.Counts}
		if c.priced {
			v := c.cost
			row.Cost = &v
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b Row) int {
		return strings.Compare(a.Day+a.Provider+a.Model+a.Project, b.Day+b.Provider+b.Model+b.Project)
	})
	return rows
}

// update reads the part of a transcript that the cached state has not seen.
func update(path, provider string, info fs.FileInfo, prev *fileState) (*fileState, int64, error) {
	size, mod := info.Size(), info.ModTime().UnixNano()
	if prev != nil && prev.Size == size && prev.ModTime == mod {
		return prev, 0, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	st := &fileState{}
	// Transcripts only grow; one that shrank, or whose start changed, was
	// written anew and is read again.
	if prev != nil && size >= prev.Offset {
		same, err := sameHead(f, prev)
		if err != nil {
			return nil, 0, err
		}
		if same {
			cp := *prev
			cp.Records = slices.Clone(prev.Records)
			st = &cp
		}
	}
	st.Size, st.ModTime = size, mod
	if _, err := f.Seek(st.Offset, io.SeekStart); err != nil {
		return nil, 0, err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	var read int64
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break // a line without its newline is still being written
		}
		if err != nil {
			return nil, 0, err
		}
		read += int64(len(line))
		if provider == "claude" {
			st.claudeLine(line)
		} else {
			st.codexLine(line)
		}
	}
	st.Offset += read
	if st.HeadLen < headLen && st.Offset > st.HeadLen {
		if err := st.hashHead(f); err != nil {
			return nil, 0, err
		}
	}
	return st, read, nil
}

// headLen is how much of a transcript's start identifies it.
const headLen = 4096

func readHead(f *os.File, n int64) ([sha256.Size]byte, error) {
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, 0); err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(buf), nil
}

// sameHead reports whether the transcript still starts as it did.
func sameHead(f *os.File, prev *fileState) (bool, error) {
	if prev.HeadLen == 0 {
		return true, nil
	}
	h, err := readHead(f, prev.HeadLen)
	if err != nil {
		return false, err
	}
	return h == prev.Head, nil
}

func (st *fileState) hashHead(f *os.File) error {
	n := min(st.Offset, headLen)
	h, err := readHead(f, n)
	if err != nil {
		return err
	}
	st.Head, st.HeadLen = h, n
	return nil
}

// day is the local date of an RFC 3339 time, or "" when it has none.
func day(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	return t.Local().Format(time.DateOnly)
}

type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"`
	RequestID string `json:"requestId"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheWrite    int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation *struct {
				OneHour int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	claudeAssistant = []byte(`"type":"assistant"`)
	claudeUsage     = []byte(`"usage"`)
)

func (st *fileState) claudeLine(line []byte) {
	if !bytes.Contains(line, claudeAssistant) || !bytes.Contains(line, claudeUsage) {
		return
	}
	var l claudeLine
	if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message == nil || l.Message.Usage == nil {
		return
	}
	m := l.Message
	if m.Model == "" || m.Model == "<synthetic>" {
		return
	}
	d := day(l.Timestamp)
	if d == "" {
		return
	}
	id := ""
	if m.ID != "" || l.RequestID != "" {
		id = m.ID + ":" + l.RequestID
	}
	u := m.Usage
	c := Counts{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Turns: 1}
	if u.CacheCreation != nil {
		c.CacheWrite1h = min(u.CacheCreation.OneHour, u.CacheWrite)
	}
	st.Records = append(st.Records, Record{
		ID:     id,
		Key:    Key{Day: d, Provider: "claude", Model: m.Model, Project: l.Cwd},
		Counts: c,
		Prompt: u.Input + u.CacheRead + u.CacheWrite,
	})
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexUsage struct {
	Input      int64 `json:"input_tokens"` // cached included
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Reasoning  int64 `json:"reasoning_output_tokens"`
}

func (u codexUsage) counts() Counts {
	return Counts{Input: u.Input - u.Cached - u.CacheWrite, CacheRead: u.Cached, CacheWrite: u.CacheWrite, Output: u.Output, Reasoning: u.Reasoning}
}

var codexKinds = [][]byte{[]byte(`"session_meta"`), []byte(`"turn_context"`), []byte(`"token_count"`)}

func (st *fileState) codexLine(line []byte) {
	if !slices.ContainsFunc(codexKinds, func(k []byte) bool { return bytes.Contains(line, k) }) {
		return
	}
	var l codexLine
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch l.Type {
	case "session_meta", "turn_context":
		var p struct {
			Cwd   string `json:"cwd"`
			Model string `json:"model"`
		}
		if json.Unmarshal(l.Payload, &p) != nil {
			return
		}
		if p.Cwd != "" {
			st.CodexCwd = p.Cwd
		}
		if p.Model != "" {
			st.CodexModel = p.Model
		}
	case "event_msg":
		var p struct {
			Type string `json:"type"`
			Info *struct {
				Total *codexUsage `json:"total_token_usage"`
				Last  *codexUsage `json:"last_token_usage"`
			} `json:"info"`
		}
		if json.Unmarshal(l.Payload, &p) != nil || p.Type != "token_count" || p.Info == nil || p.Info.Total == nil {
			return
		}
		total := p.Info.Total.counts()
		delta := minus(total, st.CodexTotal)
		if delta.Input < 0 || delta.Output < 0 || delta.CacheRead < 0 || delta.CacheWrite < 0 || delta.Reasoning < 0 {
			// The running total started over (a new context): the last answer is the new work.
			if p.Info.Last == nil {
				st.CodexTotal = total
				return
			}
			delta = p.Info.Last.counts()
		}
		st.CodexTotal = total
		if delta == (Counts{}) {
			return // the same total again
		}
		d := day(l.Timestamp)
		if d == "" {
			return
		}
		delta.Turns = 1
		prompt := delta.Input + delta.CacheRead + delta.CacheWrite
		if p.Info.Last != nil {
			prompt = p.Info.Last.Input // the last request's prompt, cached tokens included
		}
		// The time and the running total name the answer: a resumed session
		// that copies it into another transcript doesn't count it again.
		id := fmt.Sprintf("codex|%s|%d|%d|%d", l.Timestamp, total.Input+total.CacheRead+total.CacheWrite, total.Output, total.Reasoning)
		st.Records = append(st.Records, Record{
			ID:     id,
			Key:    Key{Day: d, Provider: "codex", Model: st.codexModel(), Project: st.CodexCwd},
			Counts: delta,
			Prompt: prompt,
		})
	}
}

func (st *fileState) codexModel() string {
	if st.CodexModel == "" {
		return "unknown"
	}
	return st.CodexModel
}

func minus(a, b Counts) Counts {
	return Counts{Input: a.Input - b.Input, Output: a.Output - b.Output, CacheRead: a.CacheRead - b.CacheRead,
		CacheWrite: a.CacheWrite - b.CacheWrite, CacheWrite1h: a.CacheWrite1h - b.CacheWrite1h, Reasoning: a.Reasoning - b.Reasoning}
}

// load reads the cache; any problem with it means reading everything again.
func (s *Scanner) load(zone string) *cacheFile {
	empty := &cacheFile{Version: cacheVersion, Zone: zone, Files: map[string]*fileState{}}
	if s.Cache == "" {
		return empty
	}
	f, err := os.Open(s.Cache)
	if err != nil {
		return empty
	}
	defer func() { _ = f.Close() }()
	var c cacheFile
	if gob.NewDecoder(bufio.NewReader(f)).Decode(&c) != nil || c.Version != cacheVersion || c.Zone != zone || c.Files == nil {
		return empty
	}
	return &c
}

// save replaces the cache atomically.
func (s *Scanner) save(c *cacheFile) error {
	if s.Cache == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Cache), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Cache), ".tokens-*")
	if err != nil {
		return err
	}
	w := bufio.NewWriter(tmp)
	err = gob.NewEncoder(w).Encode(c)
	if err == nil {
		err = w.Flush()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.Cache)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save the token cache: %w", err)
	}
	return nil
}
