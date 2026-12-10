// Package conversation persists AI Workspace conversations as Markdown files.
//
// Each conversation is one file, <id>.md, under a dedicated directory that is
// separate from the notes vault. The file is the single source of truth: list
// metadata is read from the frontmatter and the message count is derived from
// the body, so there is no separate index that can drift out of sync.
//
// File layout:
//
//	---
//	id: 01J...
//	title: "..."
//	created: "2026-12-06T01:00:00Z"
//	updated: "2026-12-06T01:10:00Z"
//	type: conversation
//	status: active
//	---
//
//	# Conversation
//
//	<!-- overview:message role=user at=2026-12-06T01:00:00Z -->
//	## User
//
//	message text
//
//	<!-- overview:message role=assistant at=2026-12-06T01:00:05Z -->
//	## Assistant
//
//	reply text
//
// A user message that references Overview documents carries them in the marker
// as refs=<percent-encoded path>,<...>; the document contents are not copied.
// Uploaded text files and images are saved under <id>.files/ and listed as
// files=<percent-encoded file id>,<...>. An assistant message records how long
// the model took as took=<milliseconds>.
//
// Messages are delimited only by the HTML comment marker, so message bodies may
// contain headings, "---" or code fences freely. A body line that itself starts
// with the marker is escaped with a leading backslash on write and unescaped on
// read.
package conversation

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Overview-Note/overview/internal/core"
)

const (
	RoleUser      = "user"
	RoleAssistant = "assistant"

	StatusActive = "active"

	// DefaultTitle is used until the first user message names the conversation.
	DefaultTitle = "New conversation"

	MaxTitleRunes   = 120
	MaxMessageBytes = 256 << 10

	// A user message may reference up to MaxRefsPerMessage Overview documents
	// by path. The paths are stored in the message marker; the documents'
	// contents are never copied into the conversation file.
	MaxRefsPerMessage = 5
	MaxRefPathBytes   = 500

	// A user message may also carry up to MaxFilesPerMessage uploaded text
	// files. They are saved next to the conversation (see files.go), never
	// inside its Markdown file.
	MaxFilesPerMessage = 3
	MaxFileBytes       = 200 << 10

	// Images count toward MaxFilesPerMessage. The browser shrinks pictures
	// before sending, so this limit is a backstop, not the normal case.
	MaxImageBytes = 1 << 20

	trashDirName = ".trash"
	markerPrefix = "<!-- overview:message "
)

// Summary is the metadata of a conversation as stored in its frontmatter.
type Summary struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Status  string    `json:"status"`
	// Project is the Overview folder of the project this conversation belongs
	// to (see project.go). Empty for a conversation that was never linked.
	Project string `json:"project,omitempty"`
}

// Message is a single user or assistant turn. System prompts are never stored.
type Message struct {
	Role    string    `json:"role"`
	Content string    `json:"content"`
	At      time.Time `json:"at"`
	// Model is the provider model that produced an assistant message. It is
	// empty for user messages and for messages saved before it was recorded.
	Model string `json:"model,omitempty"`
	// Refs are the paths of Overview documents the user attached to this
	// message. Empty for assistant messages and for messages without any.
	Refs []string `json:"refs,omitempty"`
	// Files are the text files and images uploaded with this message.
	Files []FileRef `json:"files,omitempty"`
	// TookMs is how long the model took to answer, in milliseconds, measured by
	// the server. Only assistant messages carry it; older ones do not.
	TookMs int64 `json:"tookMs,omitempty"`
}

// Conversation is a Summary together with its messages.
type Conversation struct {
	Summary
	Messages []Message `json:"messages"`
}

var (
	idPattern     = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	escapePattern = regexp.MustCompile(`^\\*` + regexp.QuoteMeta(strings.TrimSpace(markerPrefix)))
	markerPattern = regexp.MustCompile(`^<!-- overview:message role=(user|assistant) at=(\S+)(?: model=(\S+))?(?: refs=(\S+))?(?: files=(\S+))?(?: took=(\d{1,12}))? -->$`)
	modelUnsafe   = regexp.MustCompile(`[^A-Za-z0-9._:/@+\-]`)
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ValidID reports whether id is a well-formed conversation ID (a ULID). Only
// valid IDs are ever turned into file paths.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Store reads and writes conversation files in a single directory.
type Store struct {
	dir string
	mu  sync.RWMutex
	now func() time.Time

	writeErr error // tests set it to make saving a conversation fail
}

// New returns a Store rooted at dir. Call EnsureDir to create the directory.
func New(dir string) *Store {
	return &Store{dir: dir, now: func() time.Time { return time.Now().UTC() }}
}

// Dir returns the directory holding the conversation files.
func (s *Store) Dir() string { return s.dir }

// EnsureDir creates the conversation directory if it does not exist.
func (s *Store) EnsureDir() error { return os.MkdirAll(s.dir, 0o755) }

// Create starts a new, empty conversation. An empty title becomes DefaultTitle
// and is replaced by the first user message.
func (s *Store) Create(title string) (Conversation, error) {
	title = cleanTitle(title)
	if title == "" {
		title = DefaultTitle
	}
	id, err := newID(s.now())
	if err != nil {
		return Conversation{}, err
	}
	now := s.now().Truncate(time.Second)
	c := Conversation{
		Summary:  Summary{ID: id, Title: title, Created: now, Updated: now, Status: StatusActive},
		Messages: []Message{},
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write(c); err != nil {
		return Conversation{}, err
	}
	return c, nil
}

// Get loads a conversation with all of its messages.
func (s *Store) Get(id string) (Conversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.read(id)
}

// List returns conversation summaries, most recently updated first. Files that
// are not valid conversations are skipped rather than failing the listing.
func (s *Store) List() ([]Summary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Summary{}, nil
		}
		return nil, err
	}
	out := make([]Summary, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".md") {
			continue
		}
		id := strings.TrimSuffix(name, ".md")
		if !ValidID(id) {
			continue
		}
		sum, err := readSummary(filepath.Join(s.dir, name), id)
		if err != nil {
			continue
		}
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Append adds a message to a conversation and returns the updated conversation.
// The first user message also names a conversation that still has the default
// title.
func (s *Store) Append(id, role, content string) (Conversation, error) {
	return s.AppendWithModel(id, role, content, "")
}

// AppendWithModel is Append that also records the model that produced an
// assistant message. The model name is reduced to marker-safe characters.
func (s *Store) AppendWithModel(id, role, content, model string) (Conversation, error) {
	return s.appendMessage(id, role, content, model, nil, nil)
}

// AppendReply adds an assistant message and records which model wrote it and
// how long it took. A zero or negative duration records nothing.
func (s *Store) AppendReply(id, content, model string, took time.Duration) (Conversation, error) {
	return s.appendFull(id, RoleAssistant, content, model, nil, nil, took)
}

// AppendUser adds a user message that references Overview documents by path.
// The paths are cleaned (blank and duplicate entries dropped); more than
// MaxRefsPerMessage, or a path that is too long or has control characters, is
// rejected. Whether the documents exist is the caller's business.
func (s *Store) AppendUser(id, content string, refs []string) (Conversation, error) {
	return s.AppendUserWith(id, content, refs, nil)
}

// AppendUserWith is AppendUser that also saves uploaded text files with the
// message. See CleanFiles for what is accepted.
func (s *Store) AppendUserWith(id, content string, refs []string, files []NewFile) (Conversation, error) {
	cleanRefs, err := CleanRefs(refs)
	if err != nil {
		return Conversation{}, err
	}
	cleanFiles, err := CleanFiles(files)
	if err != nil {
		return Conversation{}, err
	}
	return s.appendMessage(id, RoleUser, content, "", cleanRefs, cleanFiles)
}

// CleanRefs trims, de-duplicates and validates document reference paths. Only
// Markdown documents (.md, .markdown) can be referenced.
func CleanRefs(refs []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, r := range refs {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		if len(r) > MaxRefPathBytes {
			return nil, core.Invalidf("document path exceeds %d bytes", MaxRefPathBytes)
		}
		if ext := strings.ToLower(path.Ext(r)); ext != ".md" && ext != ".markdown" {
			return nil, core.Invalidf("only Markdown documents can be referenced")
		}
		for _, c := range r {
			if unicode.IsControl(c) {
				return nil, core.Invalidf("document path has control characters")
			}
		}
		seen[r] = true
		out = append(out, r)
	}
	if len(out) > MaxRefsPerMessage {
		return nil, core.Invalidf("a message can reference at most %d documents", MaxRefsPerMessage)
	}
	return out, nil
}

func (s *Store) appendMessage(id, role, content, model string, refs []string, files []NewFile) (Conversation, error) {
	return s.appendFull(id, role, content, model, refs, files, 0)
}

func (s *Store) appendFull(id, role, content, model string, refs []string, files []NewFile, took time.Duration) (Conversation, error) {
	if role != RoleUser && role != RoleAssistant {
		return Conversation{}, core.Invalidf("role must be %q or %q", RoleUser, RoleAssistant)
	}
	content = normalizeContent(content)
	if content == "" {
		return Conversation{}, core.Invalidf("content is required")
	}
	if len(content) > MaxMessageBytes {
		return Conversation{}, core.Invalidf("content exceeds %d bytes", MaxMessageBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.read(id)
	if err != nil {
		return Conversation{}, err
	}
	now := s.now().Truncate(time.Second)
	if role == RoleUser && c.Title == DefaultTitle && len(c.Messages) == 0 {
		if t := titleFrom(content); t != "" {
			c.Title = t
		}
	}
	if role != RoleAssistant {
		model = ""
	}
	if role != RoleUser {
		refs, files = nil, nil
	}
	var tookMs int64
	if role == RoleAssistant && took > 0 {
		tookMs = took.Milliseconds()
		if tookMs < 1 {
			tookMs = 1
		}
	}
	saved, err := s.saveFiles(c, files)
	if err != nil {
		return Conversation{}, err
	}
	c.Messages = append(c.Messages, Message{Role: role, Content: content, At: now, Model: cleanModel(model), Refs: refs, Files: saved, TookMs: tookMs})
	c.Updated = now
	if err := s.write(c); err != nil {
		s.removeFiles(id, saved) // do not leave uploads of a message that was not stored
		return Conversation{}, err
	}
	return c, nil
}

// Delete removes a conversation from the active set. It is a soft delete: the
// file moves to a .trash subdirectory so it can be recovered manually.
func (s *Store) Delete(id string) error {
	src, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return core.ErrNotFound
		}
		return err
	}
	trash := filepath.Join(s.dir, trashDirName)
	if err := os.MkdirAll(trash, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(trash, id+".md")
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(trash, fmt.Sprintf("%s.%d.md", id, s.now().UnixNano()))
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	s.trashFiles(id, trash) // best effort: the conversation itself is already gone
	return nil
}

// --- internals -------------------------------------------------------------

func (s *Store) path(id string) (string, error) {
	if !ValidID(id) {
		return "", core.Invalidf("invalid conversation id")
	}
	return filepath.Join(s.dir, id+".md"), nil
}

func (s *Store) read(id string) (Conversation, error) {
	p, err := s.path(id)
	if err != nil {
		return Conversation{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Conversation{}, core.ErrNotFound
		}
		return Conversation{}, err
	}
	return parse(id, data)
}

func (s *Store) write(c Conversation) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	p, err := s.path(c.ID)
	if err != nil {
		return err
	}
	return atomicWrite(p, render(c))
}

func atomicWrite(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil { // best-effort durability of the rename
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func render(c Conversation) []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", c.ID)
	fmt.Fprintf(&b, "title: %s\n", quote(c.Title))
	fmt.Fprintf(&b, "created: %s\n", quote(c.Created.UTC().Format(time.RFC3339)))
	fmt.Fprintf(&b, "updated: %s\n", quote(c.Updated.UTC().Format(time.RFC3339)))
	b.WriteString("type: conversation\n")
	fmt.Fprintf(&b, "status: %s\n", c.Status)
	if c.Project != "" {
		fmt.Fprintf(&b, "project: %s\n", quote(c.Project))
	}
	b.WriteString("---\n\n# Conversation\n")
	for _, m := range c.Messages {
		heading := "User"
		if m.Role == RoleAssistant {
			heading = "Assistant"
		}
		modelAttr := ""
		if m.Model != "" {
			modelAttr = " model=" + m.Model
		}
		refsAttr := ""
		if len(m.Refs) > 0 {
			esc := make([]string, len(m.Refs))
			for i, r := range m.Refs {
				esc[i] = url.PathEscape(r)
			}
			refsAttr = " refs=" + strings.Join(esc, ",")
		}
		filesAttr := ""
		if len(m.Files) > 0 {
			esc := make([]string, len(m.Files))
			for i, f := range m.Files {
				esc[i] = url.PathEscape(f.ID)
			}
			filesAttr = " files=" + strings.Join(esc, ",")
		}
		tookAttr := ""
		if m.TookMs > 0 {
			tookAttr = fmt.Sprintf(" took=%d", m.TookMs)
		}
		fmt.Fprintf(&b, "\n%srole=%s at=%s%s%s%s%s -->\n## %s\n\n", markerPrefix, m.Role, m.At.UTC().Format(time.RFC3339), modelAttr, refsAttr, filesAttr, tookAttr, heading)
		for _, line := range strings.Split(m.Content, "\n") {
			if escapePattern.MatchString(line) {
				line = `\` + line
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

// quote renders a YAML-compatible double-quoted scalar without HTML escaping.
func quote(v string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimRight(b.String(), "\n")
}

func parseHeader(lines []string, id string) (Summary, int, error) {
	corrupt := func(msg string) (Summary, int, error) {
		return Summary{}, 0, fmt.Errorf("conversation %s: %s", id, msg)
	}
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r") != "---" {
		return corrupt("missing frontmatter")
	}
	var sum Summary
	var kind string
	end := -1
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if line == "---" {
			end = i
			break
		}
		key, val, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch key {
		case "id":
			sum.ID = val
		case "title":
			if err := json.Unmarshal([]byte(val), &sum.Title); err != nil {
				return corrupt("bad title")
			}
		case "created", "updated":
			var raw string
			if err := json.Unmarshal([]byte(val), &raw); err != nil {
				return corrupt("bad " + key)
			}
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return corrupt("bad " + key)
			}
			if key == "created" {
				sum.Created = t.UTC()
			} else {
				sum.Updated = t.UTC()
			}
		case "type":
			kind = val
		case "status":
			sum.Status = val
		case "project":
			// A value that does not decode only loses the link; it must never
			// make the conversation unreadable.
			var p string
			if json.Unmarshal([]byte(val), &p) == nil {
				sum.Project, _ = CleanProjectPath(p)
			}
		}
	}
	if end < 0 {
		return corrupt("unterminated frontmatter")
	}
	if sum.ID != id || kind != "conversation" {
		return corrupt("frontmatter does not match file")
	}
	return sum, end, nil
}

func readSummary(path, id string) (Summary, error) {
	f, err := os.Open(path)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		lines = append(lines, line)
		if len(lines) > 1 && strings.TrimRight(line, "\r") == "---" {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return Summary{}, err
	}
	sum, _, err := parseHeader(lines, id)
	return sum, err
}

func parse(id string, data []byte) (Conversation, error) {
	lines := strings.Split(string(data), "\n")
	sum, end, err := parseHeader(lines, id)
	if err != nil {
		return Conversation{}, err
	}
	c := Conversation{Summary: sum, Messages: []Message{}}

	var cur *Message
	var body []string
	flush := func() {
		if cur == nil {
			return
		}
		cur.Content = strings.Trim(strings.Join(body, "\n"), "\r\n")
		c.Messages = append(c.Messages, *cur)
		cur, body = nil, nil
	}
	i := end + 1
	for ; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if m := markerPattern.FindStringSubmatch(line); m != nil {
			flush()
			at, err := time.Parse(time.RFC3339, m[2])
			if err != nil {
				return Conversation{}, fmt.Errorf("conversation %s: bad message time", id)
			}
			cur = &Message{Role: m[1], At: at.UTC(), Model: m[3], Refs: parseRefs(m[4]), Files: parseFiles(m[5])}
			if m[6] != "" {
				cur.TookMs, _ = strconv.ParseInt(m[6], 10, 64)
			}
			i++ // skip the "## Role" heading that follows the marker
			continue
		}
		if cur == nil {
			continue
		}
		if escapePattern.MatchString(line) {
			line = line[1:]
		}
		body = append(body, line)
	}
	flush()
	return c, nil
}

// parseRefs reads the refs= marker attribute: comma-separated, each path
// percent-encoded. An entry that does not decode is skipped.
func parseRefs(attr string) []string {
	if attr == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(attr, ",") {
		if r, err := url.PathUnescape(part); err == nil && r != "" {
			out = append(out, r)
		}
	}
	return out
}

func normalizeContent(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimLeft(s, "\n")
	return strings.TrimRight(s, " \t\n")
}

// cleanModel makes a model name safe to store in a message marker: only
// letters, digits and . _ : / @ + - survive, and it is capped at 100 bytes.
func cleanModel(s string) string {
	s = modelUnsafe.ReplaceAllString(strings.TrimSpace(s), "_")
	if len(s) > 100 {
		s = s[:100]
	}
	return s
}

func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > MaxTitleRunes {
		s = string([]rune(s)[:MaxTitleRunes])
	}
	return s
}

func titleFrom(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if t := cleanTitle(strings.TrimLeft(line, "# \t")); t != "" {
			return t
		}
	}
	return ""
}

// newID returns a ULID: 48 bits of millisecond time followed by 80 random bits,
// Crockford base32 encoded, so IDs sort by creation time and rarely collide.
func newID(t time.Time) (string, error) {
	var raw [16]byte
	ms := uint64(t.UnixMilli())
	for i := 5; i >= 0; i-- {
		raw[i] = byte(ms)
		ms >>= 8
	}
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", err
	}
	n := new(big.Int).SetBytes(raw[:])
	out := make([]byte, 26)
	mask := big.NewInt(31)
	var digit big.Int
	for i := 25; i >= 0; i-- {
		digit.And(n, mask)
		out[i] = crockford[digit.Int64()]
		n.Rsh(n, 5)
	}
	return string(out), nil
}
