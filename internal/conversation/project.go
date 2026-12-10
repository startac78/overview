package conversation

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Overview-Note/overview/internal/core"
)

// A conversation can belong to a project: a folder in the Overview vault that
// holds PROJECT.md, CURRENT-STATE.md, HANDOFF.md and work-history/. The link is
// only the folder path, kept in the conversation's frontmatter as project:. The
// project itself is ordinary Markdown in the vault, so nothing here can get out
// of step with it; a link whose folder was deleted simply stops resolving.

const (
	MaxProjectPathBytes    = 500
	MaxProjectPathSegments = 8
)

// CleanProjectPath normalises a project folder path: slashes only, no leading
// or trailing slash, no empty, "." or ".." segment, no control characters and
// none of the characters file systems refuse. An empty path stays empty, which
// means "no project".
func CleanProjectPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	if len(p) > MaxProjectPathBytes || !utf8.ValidString(p) {
		return "", core.Invalidf("project path is too long or not valid text")
	}
	segs := strings.Split(p, "/")
	if len(segs) > MaxProjectPathSegments {
		return "", core.Invalidf("project path is nested too deeply")
	}
	for i, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") ||
			strings.ContainsFunc(seg, func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune(`:*?"<>|`, r) }) {
			return "", core.Invalidf("invalid project path")
		}
		segs[i] = seg
	}
	return strings.Join(segs, "/"), nil
}

// Rename changes a conversation's title. The title is trimmed and shortened to
// MaxTitleRunes; an empty one is refused. The message list and the update time
// stay as they were, so renaming does not reorder the list of conversations.
func (s *Store) Rename(id, title string) (Conversation, error) {
	title = cleanTitle(title)
	if title == "" {
		return Conversation{}, core.Invalidf("title is required")
	}
	return s.edit(id, func(c *Conversation) { c.Title = title })
}

// SetProject links a conversation to a project folder, or removes the link when
// project is empty. Whether the folder exists is the caller's business.
func (s *Store) SetProject(id, project string) (Conversation, error) {
	project, err := CleanProjectPath(project)
	if err != nil {
		return Conversation{}, err
	}
	return s.edit(id, func(c *Conversation) { c.Project = project })
}

// Attach links a conversation to a project and, when it still has the default
// title and newTitle is given, names it after the project. Both happen in one
// write.
func (s *Store) Attach(id, project, newTitle string) (Conversation, error) {
	project, err := CleanProjectPath(project)
	if err != nil {
		return Conversation{}, err
	}
	newTitle = cleanTitle(newTitle)
	return s.edit(id, func(c *Conversation) {
		c.Project = project
		if newTitle != "" && c.Title == DefaultTitle {
			c.Title = newTitle
		}
	})
}

func (s *Store) edit(id string, apply func(*Conversation)) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.read(id)
	if err != nil {
		return Conversation{}, err
	}
	apply(&c)
	if err := s.write(c); err != nil {
		return Conversation{}, err
	}
	return c, nil
}
