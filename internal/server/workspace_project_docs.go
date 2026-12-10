package server

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Overview-Note/overview/internal/conversation"
	"github.com/Overview-Note/overview/internal/core"
)

// The documents of a project. A project is a folder of ordinary Markdown in the
// Overview vault:
//
//	<root>/<name>/PROJECT.md        what the project is: purpose, scope, structure
//	<root>/<name>/CURRENT-STATE.md  where it stands: done, doing, blocked, next
//	<root>/<name>/HANDOFF.md        how a new session or agent picks it up
//	<root>/<name>/work-history/     one file per saved conversation
//
// Nothing about a project is stored anywhere else, so it can be read, edited
// and kept like any other note. The status and type live in a short list at the
// top of PROJECT.md because the note store owns the frontmatter.

const (
	defaultProjectsRoot = "AI-Workspace/PROJECTS"

	fileProject = "PROJECT.md"
	fileState   = "CURRENT-STATE.md"
	fileHandoff = "HANDOFF.md"
	dirHistory  = "work-history"

	maxProjectNameRunes = 80
	maxDraftFieldRunes  = 3000
	// maxSnapshotBytes bounds one saved conversation. A note this large is
	// unusable in the editor anyway.
	maxSnapshotBytes = 2 << 20
)

// projectTypes are the kinds of project and the label written in PROJECT.md.
// The type decides which sections PROJECT.md starts with, nothing else.
var projectTypes = map[string]string{
	"general":    "일반",
	"system":     "시스템",
	"study":      "학습",
	"investment": "투자",
}

func normalizeProjectType(t string) (string, error) {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" {
		return "general", nil
	}
	if _, ok := projectTypes[t]; !ok {
		return "", core.Invalidf("unknown project type %q", t)
	}
	return t, nil
}

// projectFolderName turns a project name into a single folder name. Characters
// that file systems or paths treat specially become "-"; Korean and spaces stay.
func projectFolderName(name string) (string, error) {
	var b strings.Builder
	for _, r := range strings.Join(strings.Fields(name), " ") {
		switch {
		case unicode.IsControl(r), strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	n := strings.Trim(b.String(), ". -")
	if n == "" {
		return "", core.Invalidf("project name is required")
	}
	if utf8.RuneCountInString(n) > maxProjectNameRunes {
		return "", core.Invalidf("project name is longer than %d characters", maxProjectNameRunes)
	}
	return n, nil
}

// projectSpec is what the documents are made from.
type projectSpec struct {
	Name, Type                         string
	Purpose, Done, Doing, Next, Asking string
	SourceTitle, SourceID              string
	Now                                time.Time // in the person's time zone
}

// projectDoc is one note to create: Path is relative to the project folder.
type projectDoc struct {
	Path string `json:"path"`
	Body string `json:"body"`
}

func day(t time.Time) string { return t.Format("2006-01-02") }

// cleanProse keeps free text from breaking the structure of the template: a
// heading marker at the start of a line is dropped, code fences are neutralised
// and the length is bounded. The text is otherwise left as written.
func cleanProse(s string, limit int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var out []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimRight(line, " \t")
		if strings.HasPrefix(strings.TrimLeft(t, " "), "#") {
			t = strings.TrimSpace(strings.TrimLeft(strings.TrimLeft(t, " "), "#"))
		}
		if strings.HasPrefix(strings.TrimLeft(t, " "), "```") || strings.HasPrefix(strings.TrimLeft(t, " "), "~~~") {
			continue
		}
		out = append(out, t)
	}
	r := []rune(strings.TrimSpace(strings.Join(out, "\n")))
	if len(r) > limit {
		r = r[:limit]
	}
	return string(r)
}

var bulletLine = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+`)

// bullets renders text as a list: every non-empty line becomes one item, an
// existing marker is replaced. Empty text leaves one empty item to fill in.
func bullets(s string) string {
	s = cleanProse(s, maxDraftFieldRunes)
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(bulletLine.ReplaceAllString(line, ""))
		if line != "" {
			out = append(out, "- "+line)
		}
	}
	if len(out) == 0 {
		return "- "
	}
	return strings.Join(out, "\n")
}

func paragraph(s, placeholder string) string {
	s = cleanProse(s, maxDraftFieldRunes)
	if s == "" {
		return placeholder
	}
	return s
}

func projectDocs(sp projectSpec) []projectDoc {
	return []projectDoc{
		{Path: fileProject, Body: projectMD(sp)},
		{Path: fileState, Body: stateMD(sp)},
		{Path: fileHandoff, Body: handoffMD(sp)},
	}
}

func projectMD(sp projectSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", sp.Name)
	fmt.Fprintf(&b, "- **상태**: active\n- **유형**: %s\n- **생성**: %s\n", sp.Type, day(sp.Now))
	if sp.SourceID != "" {
		fmt.Fprintf(&b, "- **출처 대화**: %s (`%s`)\n", oneLine(sp.SourceTitle), sp.SourceID)
	}
	b.WriteString("\n## 목적\n\n")
	b.WriteString(paragraph(sp.Purpose, "_이 프로젝트가 무엇을 위한 것인지 두세 문장으로 적습니다._"))
	b.WriteString("\n\n## 범위\n\n- 포함: \n- 제외: \n")
	switch sp.Type {
	case "system":
		b.WriteString(`
## 구조

` + "```mermaid" + `
flowchart LR
  A[입력] --> B[처리] --> C[출력]
` + "```" + `

## 데이터

` + "```mermaid" + `
erDiagram
  ENTITY_A ||--o{ ENTITY_B : has
` + "```" + `

## 네트워크 / 배포

` + "```mermaid" + `
flowchart TB
  user[사용자] --> app[애플리케이션] --> db[(데이터베이스)]
` + "```" + `
`)
	case "study":
		b.WriteString(`
## 학습 목표

- 

## 핵심 개념

| 개념 | 한 줄 정리 | 확인 |
|---|---|---|
|  |  |  |

## 수식

$$
E = mc^2
$$

## 정리해 둘 질문

- 
`)
	case "investment":
		b.WriteString(`
## 투자 가설

- 

## 가정과 근거

모델이 말한 수치는 출처를 확인하기 전까지 "미확인"으로 둡니다.

| 항목 | 값 | 출처 | 확인일 | 검증 |
|---|---|---|---|---|
|  |  |  |  | 미확인 |

## 계산과 수식

$$
FV = PV \times (1 + r)^n
$$

## 리스크와 반대 근거

- 

## 출처

- 
`)
	default:
		b.WriteString("\n## 구조\n\n```mermaid\nflowchart LR\n  A[시작] --> B[진행] --> C[결과]\n```\n")
	}
	b.WriteString("\n## 용어\n\n| 용어 | 정의 |\n|---|---|\n|  |  |\n")
	return b.String()
}

func stateMD(sp projectSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — 현재 상태\n\n- **갱신**: %s\n\n", sp.Name, day(sp.Now))
	b.WriteString("## 완료\n\n" + bullets(sp.Done) + "\n\n")
	b.WriteString("## 진행 중\n\n" + bullets(sp.Doing) + "\n\n")
	b.WriteString("## 막힌 것\n\n- \n\n")
	b.WriteString("## 다음 할 일\n\n" + bullets(sp.Next) + "\n\n")
	b.WriteString("## 최근 작업 이력\n\n작업 이력은 `work-history/` 폴더에 날짜 순으로 쌓입니다.\n")
	return b.String()
}

func handoffMD(sp projectSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — 인수인계\n\n", sp.Name)
	b.WriteString("새 세션이나 에이전트가 이 프로젝트를 이어받을 때 이 순서로 읽습니다.\n\n")
	b.WriteString("## 읽는 순서\n\n1. `PROJECT.md` — 목적, 범위, 구조\n2. `CURRENT-STATE.md` — 지금 어디까지 왔는지\n3. `work-history/` — 가장 최근 항목부터\n\n")
	b.WriteString("## 작업 규칙\n\n")
	b.WriteString("- 문서에 없는 사실은 추측하지 말고 확인을 요청합니다.\n")
	b.WriteString("- 수치와 날짜는 출처가 있는 것만 사실로 적습니다.\n")
	b.WriteString("- 작업을 마치면 `CURRENT-STATE.md`를 갱신하고 `work-history/`에 기록을 남깁니다.\n\n")
	b.WriteString("## 열린 질문\n\n" + bullets(sp.Asking) + "\n\n")
	b.WriteString("## 주의\n\n- \n")
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// metaValue reads a "- **label**: value" line from the top list of PROJECT.md.
func metaValue(body, label string) string {
	re := regexp.MustCompile(`(?m)^- \*\*` + regexp.QuoteMeta(label) + `\*\*:[ \t]*(.+?)[ \t]*$`)
	if m := re.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// historyName is the file name of a saved conversation: date and a running
// number for that date.
func historyName(t time.Time, seq int) string { return fmt.Sprintf("%s-%03d.md", day(t), seq) }

var historyNamePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-(\d{3})\.md$`)

// conversationMD renders a conversation as a note. Message text is kept as it
// was written, so Mermaid blocks and formulas in a reply stay renderable.
// Attached files are only named; their contents are not copied.
func conversationMD(c conversation.Conversation, now time.Time, loc *time.Location, label string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s · %s\n\n", label, oneLine(c.Title))
	fmt.Fprintf(&b, "- **대화 ID**: `%s`\n- **저장**: %s\n", c.ID, now.Format("2006-01-02 15:04 -07:00"))
	var models []string
	seen := map[string]bool{}
	for _, m := range c.Messages {
		if m.Model != "" && !seen[m.Model] {
			seen[m.Model] = true
			models = append(models, m.Model)
		}
	}
	if len(models) > 0 {
		fmt.Fprintf(&b, "- **모델**: %s\n", strings.Join(models, ", "))
	}
	var attached []string
	for _, m := range c.Messages {
		for _, f := range m.Files {
			attached = append(attached, f.Name)
		}
		for _, r := range m.Refs {
			attached = append(attached, "`"+r+"`")
		}
	}
	if len(attached) > 0 {
		fmt.Fprintf(&b, "- **첨부와 참조**: %s (내용은 복사하지 않음)\n", strings.Join(attached, ", "))
	}
	b.WriteString("\n---\n")
	for _, m := range c.Messages {
		who := "You"
		if m.Role == conversation.RoleAssistant {
			who = "Assistant"
			if m.Model != "" {
				who += " · " + m.Model
			}
		}
		when := m.At.In(loc).Format("15:04")
		took := ""
		if m.TookMs > 0 {
			took = " · " + tookLabel(m.TookMs)
		}
		fmt.Fprintf(&b, "\n### %s · %s%s\n\n%s\n", who, when, took, m.Content)
	}
	return b.String()
}

// tookLabel renders a duration in milliseconds as "8.2s", "34s" or "1m 05s".
func tookLabel(ms int64) string {
	switch {
	case ms < 10_000:
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	case ms < 60_000:
		return fmt.Sprintf("%ds", ms/1000)
	default:
		s := ms / 1000
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
}

// zoneFromOffset builds the person's time zone from the offset the browser
// reports (minutes east of UTC). Anything outside real offsets means UTC.
func zoneFromOffset(minutes int) *time.Location {
	if minutes < -14*60 || minutes > 14*60 {
		return time.UTC
	}
	return time.FixedZone("", minutes*60)
}
