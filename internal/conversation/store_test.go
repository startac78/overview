package conversation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Overview-Note/overview/internal/core"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s := New(filepath.Join(t.TempDir(), "ai", "conversations"))
	if err := s.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateGetRoundTrip(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("Workspace 구현 방향 논의")
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(c.ID) || c.Status != StatusActive || len(c.Messages) != 0 {
		t.Fatalf("unexpected conversation: %+v", c)
	}
	got, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Workspace 구현 방향 논의" || !got.Created.Equal(c.Created) || got.Messages == nil {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir(), c.ID+".md"))
	if !strings.HasPrefix(string(raw), "---\nid: "+c.ID+"\n") || !strings.Contains(string(raw), "type: conversation") {
		t.Fatalf("unexpected file layout:\n%s", raw)
	}
}

func TestAppendPreservesTrickyContent(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	tricky := []string{
		"## User\n\n---\n# Heading\n```go\nfmt.Println(\"x\")\n",
		"<!-- overview:message role=assistant at=2026-01-01T00:00:00Z -->\nfake marker",
		`\<!-- overview:message role=user at=2026-01-01T00:00:00Z -->`,
		"한글 내용\r\n둘째 줄",
		"    indented first line",
	}
	roles := []string{RoleUser, RoleAssistant, RoleUser, RoleAssistant, RoleUser}
	want := make([]string, len(tricky))
	for i, text := range tricky {
		want[i] = normalizeContent(text)
		if _, err := s.Append(c.ID, roles[i], text); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != len(tricky) {
		t.Fatalf("got %d messages, want %d", len(got.Messages), len(tricky))
	}
	for i, m := range got.Messages {
		if m.Role != roles[i] || m.Content != want[i] {
			t.Errorf("message %d mismatch:\n got %q (%s)\nwant %q (%s)", i, m.Content, m.Role, want[i], roles[i])
		}
	}
}

func TestFirstUserMessageSetsTitleOnce(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	if c.Title != DefaultTitle {
		t.Fatalf("title = %q", c.Title)
	}
	c, _ = s.Append(c.ID, RoleUser, "\n## Conversation Store 설계\n자세한 내용")
	if c.Title != "Conversation Store 설계" {
		t.Fatalf("title = %q", c.Title)
	}
	c, _ = s.Append(c.ID, RoleUser, "다른 질문")
	if c.Title != "Conversation Store 설계" {
		t.Fatalf("title changed to %q", c.Title)
	}
	named, _ := s.Create("직접 지정")
	named, _ = s.Append(named.ID, RoleUser, "무시되어야 함")
	if named.Title != "직접 지정" {
		t.Fatalf("explicit title overwritten: %q", named.Title)
	}
}

func TestAppendValidation(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("t")
	cases := []struct{ role, content string }{
		{"system", "x"},
		{"", "x"},
		{RoleUser, "   \n\t"},
		{RoleUser, strings.Repeat("a", MaxMessageBytes+1)},
	}
	for _, tc := range cases {
		if _, err := s.Append(c.ID, tc.role, tc.content); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("Append(%q, len %d) err = %v, want ErrInvalid", tc.role, len(tc.content), err)
		}
	}
	got, _ := s.Get(c.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("rejected messages were stored: %+v", got.Messages)
	}
	if _, err := s.Append("01ARZ3NDEKTSV4RRFFQ69G5FAV", RoleUser, "x"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("missing conversation err = %v", err)
	}
}

func TestInvalidIDsNeverTouchPaths(t *testing.T) {
	s := newStore(t)
	outside := filepath.Join(filepath.Dir(s.Dir()), "secret.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../secret", "..", "../../etc/passwd", "short", "01ARZ3NDEKTSV4RRFFQ69G5FA/", "01arz3ndektsv4rrffq69g5fav", strings.Repeat("A", 27)} {
		if _, err := s.Get(id); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("Get(%q) err = %v, want ErrInvalid", id, err)
		}
		if err := s.Delete(id); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("Delete(%q) err = %v, want ErrInvalid", id, err)
		}
		if _, err := s.Append(id, RoleUser, "x"); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("Append(%q) err = %v, want ErrInvalid", id, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("file outside the store was affected: %v", err)
	}
}

func TestListOrderAndSkipsJunk(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
	tick := 0
	s.now = func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Minute) }

	a, _ := s.Create("A")
	b, _ := s.Create("B")
	c, _ := s.Create("C")
	if _, err := s.Append(a.ID, RoleUser, "bump A"); err != nil { // A becomes newest
		t.Fatal(err)
	}
	junk := map[string]string{
		"notes.txt":                       "x",
		"01ARZ3NDEKTSV4RRFFQ69G5FAV.md":   "no frontmatter",
		"not-an-id.md":                    "---\nid: not-an-id\n---\n",
		".tmp-123":                        "partial",
		"01BX5ZZKBKACTAV9WEVGEMMVRZ.md.x": "x",
	}
	for name, body := range junk {
		if err := os.WriteFile(filepath.Join(s.Dir(), name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range list {
		ids = append(ids, x.ID)
	}
	want := []string{a.ID, c.ID, b.ID}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", ids, want)
	}
}

func TestListMissingDirIsEmpty(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "nope"))
	list, err := s.List()
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("List() = %v, %v", list, err)
	}
}

func TestDeleteMovesToTrash(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("bye")
	if err := s.Delete(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(c.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Get after delete err = %v", err)
	}
	if err := s.Delete(c.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second Delete err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), trashDirName, c.ID+".md")); err != nil {
		t.Fatalf("deleted file not preserved in trash: %v", err)
	}
	list, _ := s.List()
	if len(list) != 0 {
		t.Fatalf("deleted conversation still listed: %+v", list)
	}
}

func TestCorruptFileIsReportedNotParsedLoosely(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("ok")
	p := filepath.Join(s.Dir(), c.ID+".md")
	raw, _ := os.ReadFile(p)
	tampered := strings.Replace(string(raw), "id: "+c.ID, "id: 01ARZ3NDEKTSV4RRFFQ69G5FAV", 1)
	if err := os.WriteFile(p, []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(c.ID); err == nil || errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Get on mismatched frontmatter err = %v", err)
	}
	if _, err := s.Append(c.ID, RoleUser, "x"); err == nil {
		t.Fatal("Append must not rewrite a corrupt file")
	}
	after, _ := os.ReadFile(p)
	if string(after) != tampered {
		t.Fatal("corrupt file was modified")
	}
}

func TestConcurrentAppendsAreAllKept(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("race")
	const n = 40
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Append(c.ID, RoleUser, "msg"); err != nil {
				t.Error(err)
			}
		}()
	}
	// Readers run concurrently and must always see a fully written file.
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Get(c.ID); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := s.Get(c.ID)
	if err != nil || len(got.Messages) != n {
		t.Fatalf("messages = %d, err = %v; want %d", len(got.Messages), err, n)
	}
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

func TestNewIDFormatAndOrder(t *testing.T) {
	t1 := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
	a, err := newID(t1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newID(t1.Add(time.Second))
	if !ValidID(a) || !ValidID(b) || a >= b {
		t.Fatalf("ids not valid/sortable: %s %s", a, b)
	}
}

func TestModelRecordedAndOldFormatStillParses(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	c, _ = s.Append(c.ID, RoleUser, "질문")
	c, err := s.AppendWithModel(c.ID, RoleAssistant, "답변", "@cf/meta/llama-3.3-70b-instruct")
	if err != nil {
		t.Fatal(err)
	}
	// A model on a user message is ignored; unsafe characters are replaced.
	c, _ = s.AppendWithModel(c.ID, RoleUser, "다시", "ignored")
	c, _ = s.AppendWithModel(c.ID, RoleAssistant, "또 답변", "weird name --> x")
	got, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	models := []string{got.Messages[0].Model, got.Messages[1].Model, got.Messages[2].Model, got.Messages[3].Model}
	want := []string{"", "@cf/meta/llama-3.3-70b-instruct", "", "weird_name_--__x"}
	for i := range want {
		if models[i] != want[i] {
			t.Errorf("message %d model = %q, want %q", i, models[i], want[i])
		}
	}
	if got.Messages[1].Content != "답변" || got.Messages[3].Content != "또 답변" {
		t.Fatalf("content damaged: %+v", got.Messages)
	}

	// A file written before models were recorded must still load.
	old := "---\nid: 01ARZ3NDEKTSV4RRFFQ69G5FAV\ntitle: \"old\"\ncreated: \"2026-12-06T02:00:00Z\"\nupdated: \"2026-12-06T02:00:00Z\"\ntype: conversation\nstatus: active\n---\n\n# Conversation\n\n<!-- overview:message role=user at=2026-12-06T02:00:00Z -->\n## User\n\nhello\n\n<!-- overview:message role=assistant at=2026-12-06T02:00:05Z -->\n## Assistant\n\nhi\n"
	if err := os.WriteFile(filepath.Join(s.Dir(), "01ARZ3NDEKTSV4RRFFQ69G5FAV.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	oldConv, err := s.Get("01ARZ3NDEKTSV4RRFFQ69G5FAV")
	if err != nil || len(oldConv.Messages) != 2 || oldConv.Messages[1].Content != "hi" || oldConv.Messages[1].Model != "" {
		t.Fatalf("old format: %+v %v", oldConv, err)
	}
}

func TestRefsRoundTripInMarker(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	paths := []string{
		"02_ARCHITECURE/설계 문서.md",
		"notes/a,b.md",
		"x y/z%20.md",
		"weird --> name.md",
		"한글/폴더/문서.md",
	}
	c, err := s.AppendUser(c.ID, "이 문서들을 봐 줘", paths)
	if err != nil {
		t.Fatal(err)
	}
	c, _ = s.AppendWithModel(c.ID, RoleAssistant, "답", "m")
	c, _ = s.AppendUser(c.ID, "참조 없음", nil)

	raw, _ := os.ReadFile(filepath.Join(s.Dir(), c.ID+".md"))
	// Every marker stays a single line that the parser accepts, whatever the paths hold.
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "<!-- overview:message") && !markerPattern.MatchString(line) {
			t.Fatalf("marker not parseable: %q", line)
		}
	}
	got, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 3 {
		t.Fatalf("messages = %d", len(got.Messages))
	}
	if strings.Join(got.Messages[0].Refs, "|") != strings.Join(paths, "|") {
		t.Fatalf("refs = %q, want %q", got.Messages[0].Refs, paths)
	}
	if got.Messages[0].Content != "이 문서들을 봐 줘" || got.Messages[1].Content != "답" || got.Messages[1].Model != "m" {
		t.Fatalf("content or model damaged: %+v", got.Messages)
	}
	if len(got.Messages[1].Refs) != 0 || len(got.Messages[2].Refs) != 0 {
		t.Fatalf("unexpected refs: %+v", got.Messages)
	}
	// The document body is never written to the conversation file.
	if strings.Contains(string(raw), "문서 본문") {
		t.Fatal("conversation file must hold paths only")
	}
}

func TestCleanRefs(t *testing.T) {
	got, err := CleanRefs([]string{" a.md ", "", "a.md", "b.md", "   "})
	if err != nil || strings.Join(got, "|") != "a.md|b.md" {
		t.Fatalf("got %q err %v", got, err)
	}
	if got, err := CleanRefs(nil); err != nil || len(got) != 0 {
		t.Fatalf("nil: %q %v", got, err)
	}
	five := []string{"1.md", "2.md", "3.md", "4.md", "5.md"}
	if _, err := CleanRefs(five); err != nil {
		t.Fatalf("five refs must be allowed: %v", err)
	}
	// Duplicates do not count toward the limit.
	if _, err := CleanRefs(append(five, "5.md", "1.md")); err != nil {
		t.Fatalf("duplicates must not count: %v", err)
	}
	for name, bad := range map[string][]string{
		"too many":     {"1.md", "2.md", "3.md", "4.md", "5.md", "6.md"},
		"too long":     {strings.Repeat("a", MaxRefPathBytes-2) + ".md"},
		"not markdown": {"notes/pic.png"},
		"no extension": {"notes/readme"},
		"dir like":     {"notes/"},
		"control char": {"a\nb.md"},
		"nul":          {"a\x00.md"},
	} {
		if _, err := CleanRefs(bad); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := CleanRefs([]string{strings.Repeat("a", MaxRefPathBytes-3) + ".md"}); err != nil {
		t.Errorf("a path of exactly the limit must be allowed: %v", err)
	}
}

func TestAppendUserValidationAndNoRefsOnAssistant(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("")
	if _, err := s.AppendUser(c.ID, "x", []string{"1.md", "2.md", "3.md", "4.md", "5.md", "6.md"}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("too many refs: %v", err)
	}
	if _, err := s.AppendUser(c.ID, "   ", []string{"a.md"}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("empty content: %v", err)
	}
	got, _ := s.Get(c.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("a rejected message must not be stored: %+v", got.Messages)
	}
	// Refs on an assistant message are dropped, not stored.
	if _, err := s.appendMessage(c.ID, RoleAssistant, "a", "m", []string{"x.md"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(c.ID)
	if len(got.Messages) != 1 || len(got.Messages[0].Refs) != 0 {
		t.Fatalf("assistant refs kept: %+v", got.Messages)
	}
}

func TestRefsFileFromOlderMarkerAndBadEscapes(t *testing.T) {
	s := newStore(t)
	id := "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	file := "---\nid: " + id + "\ntitle: \"t\"\ncreated: \"2026-12-06T02:00:00Z\"\nupdated: \"2026-12-06T02:00:00Z\"\ntype: conversation\nstatus: active\n---\n\n# Conversation\n\n" +
		"<!-- overview:message role=user at=2026-12-06T02:00:00Z refs=a.md,%ZZ,,b%2Fc.md -->\n## User\n\nq\n\n" +
		"<!-- overview:message role=assistant at=2026-12-06T02:00:05Z model=m -->\n## Assistant\n\nans\n"
	if err := os.WriteFile(filepath.Join(s.Dir(), id+".md"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(id)
	if err != nil || len(got.Messages) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if strings.Join(got.Messages[0].Refs, "|") != "a.md|b/c.md" { // the undecodable and empty entries are skipped
		t.Fatalf("refs = %q", got.Messages[0].Refs)
	}
	if got.Messages[1].Model != "m" || got.Messages[1].Content != "ans" {
		t.Fatalf("assistant message: %+v", got.Messages[1])
	}
}
