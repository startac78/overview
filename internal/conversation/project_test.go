package conversation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Overview-Note/overview/internal/core"
)

func TestCleanProjectPath(t *testing.T) {
	ok := map[string]string{
		"":                            "",
		"   ":                         "",
		"/":                           "",
		"AI-Workspace/PROJECTS/scm":   "AI-Workspace/PROJECTS/scm",
		"/AI-Workspace/PROJECTS/scm/": "AI-Workspace/PROJECTS/scm",
		`AI-Workspace\PROJECTS\scm`:   "AI-Workspace/PROJECTS/scm",
		" 프로젝트 / 노후 투자 ":              "프로젝트/노후 투자",
		"a/b/c/d/e/f/g/h":             "a/b/c/d/e/f/g/h",
	}
	for in, want := range ok {
		got, err := CleanProjectPath(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"..", "a/../b", "../etc", "a//b/./c", "a/./b", ".hidden/x", "a/.git",
		"a/b:c", "a/b*", "a/b?", `a/"q"`, "a/<b>", "a/b|c", "a/b\x00c", "a/b\nc",
		"a/b/c/d/e/f/g/h/i", strings.Repeat("x", MaxProjectPathBytes+1), "\xff\xfe",
	}
	for _, in := range bad {
		if got, err := CleanProjectPath(in); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("%q: got %q, %v; want ErrInvalid", in, got, err)
		}
	}
}

func TestRenameKeepsMessagesAndOrder(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	if _, err := s.Append(c.ID, RoleUser, "hello"); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Get(c.ID)

	later := before.Updated.Add(time.Hour)
	s.now = func() time.Time { return later }
	got, err := s.Rename(c.ID, "  노후  투자 \n 설계  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "노후 투자 설계" {
		t.Fatalf("title = %q", got.Title)
	}
	if !got.Updated.Equal(before.Updated) || len(got.Messages) != 1 || got.Messages[0].Content != "hello" {
		t.Fatalf("rename changed more than the title: %+v", got)
	}
	again, _ := s.Get(c.ID)
	if again.Title != "노후 투자 설계" {
		t.Fatalf("not saved: %q", again.Title)
	}

	// A renamed conversation keeps its name when messages are added later.
	if _, err := s.Append(c.ID, RoleAssistant, "answer"); err != nil {
		t.Fatal(err)
	}
	if again, _ = s.Get(c.ID); again.Title != "노후 투자 설계" {
		t.Fatalf("a later message renamed the conversation: %q", again.Title)
	}

	for _, bad := range []string{"", "   ", "\n\t"} {
		if _, err := s.Rename(c.ID, bad); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	long, err := s.Rename(c.ID, strings.Repeat("가", MaxTitleRunes+50))
	if err != nil || len([]rune(long.Title)) != MaxTitleRunes {
		t.Fatalf("long title: %d runes, %v", len([]rune(long.Title)), err)
	}
	if _, err := s.Rename("not-an-id", "x"); !errors.Is(err, core.ErrInvalid) {
		t.Errorf("bad id: %v", err)
	}
	if _, err := s.Rename("01JABCDEFGHJKMNPQRSTVWXYZ0", "x"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestProjectLinkRoundTripAndList(t *testing.T) {
	s := newStore(t)
	a, _ := s.Create("a")
	b, _ := s.Create("b")
	got, err := s.SetProject(a.ID, " /AI-Workspace/PROJECTS/노후 투자/ ")
	if err != nil || got.Project != "AI-Workspace/PROJECTS/노후 투자" {
		t.Fatalf("%+v %v", got, err)
	}
	md, _ := os.ReadFile(filepath.Join(s.Dir(), a.ID+".md"))
	if !strings.Contains(string(md), "\nproject: \"AI-Workspace/PROJECTS/노후 투자\"\n") {
		t.Fatalf("frontmatter:\n%s", md)
	}
	if again, _ := s.Get(a.ID); again.Project != got.Project {
		t.Fatalf("reload: %q", again.Project)
	}
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Summary{}
	for _, x := range list {
		byID[x.ID] = x
	}
	if byID[a.ID].Project != got.Project || byID[b.ID].Project != "" {
		t.Fatalf("list projects: %+v", byID)
	}

	if _, err := s.SetProject(a.ID, "../outside"); !errors.Is(err, core.ErrInvalid) {
		t.Errorf("escape accepted: %v", err)
	}
	if again, _ := s.Get(a.ID); again.Project != got.Project {
		t.Errorf("a refused link changed the stored one: %q", again.Project)
	}
	cleared, err := s.SetProject(a.ID, "")
	if err != nil || cleared.Project != "" {
		t.Fatalf("clear: %+v %v", cleared, err)
	}
	md, _ = os.ReadFile(filepath.Join(s.Dir(), a.ID+".md"))
	if strings.Contains(string(md), "project:") {
		t.Fatalf("link not removed:\n%s", md)
	}
}

func TestLinkSurvivesNewMessagesAndUnknownKeysAreTolerated(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("t")
	_, _ = s.SetProject(c.ID, "P/x")
	if _, err := s.AppendUser(c.ID, "q", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(c.ID); got.Project != "P/x" || len(got.Messages) != 1 {
		t.Fatalf("%+v", got)
	}

	// A project value that cannot be read loses only the link.
	p := filepath.Join(s.Dir(), c.ID+".md")
	b, _ := os.ReadFile(p)
	broken := strings.Replace(string(b), `project: "P/x"`, `project: not-json`, 1)
	if err := os.WriteFile(p, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(c.ID)
	if err != nil || got.Project != "" || len(got.Messages) != 1 {
		t.Fatalf("broken link made the conversation unreadable: %+v %v", got, err)
	}
	// A value that decodes to a dangerous path is dropped too.
	evil := strings.Replace(string(b), `project: "P/x"`, `project: "../../etc"`, 1)
	_ = os.WriteFile(p, []byte(evil), 0o644)
	if got, err := s.Get(c.ID); err != nil || got.Project != "" {
		t.Fatalf("dangerous link kept: %+v %v", got, err)
	}
}
