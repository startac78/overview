package server_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type upload map[string]string // JSON of one uploaded file

func up(name, content string) upload { return upload{"name": name, "content": content} }

func (fx *workspaceFixture) post(t *testing.T, conv string, body map[string]any) (int, map[string]any) {
	t.Helper()
	if _, ok := body["model"]; !ok {
		body["model"] = "default:nim-fast"
	}
	resp, out := doJSON(t, http.MethodPost, fx.URL+"/api/v1/ai/conversations/"+conv+"/messages", body)
	return resp.StatusCode, out
}

func TestUploadedFilesReachTheModelAndAreStoredBesideTheConversation(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)

	status, body := fx.post(t, conv, map[string]any{"content": "이 파일 요약해줘", "files": []upload{up("../../회의록 12월.md", "# 회의록\r\n결정: SECRET-FILE-BODY")}})
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	sent := prov.lastSent(t)
	if len(sent) != 1 || sent[0].Role != "user" {
		t.Fatalf("provider received %+v", sent)
	}
	for _, want := range []string{`<attachment name="회의록 12월.md">`, "# 회의록\n결정: SECRET-FILE-BODY", "</attachment>"} {
		if !strings.Contains(sent[0].Content, want) {
			t.Errorf("model input lacks %q:\n%s", want, sent[0].Content)
		}
	}
	if !strings.HasSuffix(sent[0].Content, "\n---\n이 파일 요약해줘") {
		t.Errorf("the question must follow the file:\n%s", sent[0].Content)
	}

	// The stored message is what the person wrote; the reply lists the file.
	first := body["conversation"].(map[string]any)["messages"].([]any)[0].(map[string]any)
	files := first["files"].([]any)
	if first["content"] != "이 파일 요약해줘" || len(files) != 1 {
		t.Fatalf("stored message: %v", first)
	}
	if f := files[0].(map[string]any); f["id"] != "001-회의록 12월.md" || f["name"] != "회의록 12월.md" {
		t.Fatalf("file ref: %v", f)
	}
	raw, _ := os.ReadFile(filepath.Join(fx.ConvDir, conv+".md"))
	if !strings.Contains(string(raw), "files=001-") || strings.Contains(string(raw), "SECRET-FILE-BODY") {
		t.Fatalf("the conversation file must list the file, never hold it:\n%s", raw)
	}
	if b, err := os.ReadFile(filepath.Join(fx.ConvDir, conv+".files", "001-회의록 12월.md")); err != nil || !strings.Contains(string(b), "SECRET-FILE-BODY") {
		t.Fatalf("file not stored beside the conversation: %v", err)
	}
	// A reload still shows the file on the message.
	_, again := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
	if got := again["messages"].([]any)[0].(map[string]any)["files"].([]any); len(got) != 1 {
		t.Fatalf("files lost on reload: %v", got)
	}
}

func TestUploadedFilesStayInContextForLaterTurnsAlongsideDocuments(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	saveDoc(t, fx, "docs/a.md", "DOC-BODY")
	conv := fx.newConversation(t)

	if status, body := fx.post(t, conv, map[string]any{"content": "q1", "refs": []string{"docs/a.md"}, "files": []upload{up("notes.txt", "FILE-BODY")}}); status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	first := prov.lastSent(t)[0].Content
	if strings.Index(first, "FILE-BODY") > strings.Index(first, "DOC-BODY") || !strings.Contains(first, "DOC-BODY") {
		t.Errorf("both must be present, the file first:\n%s", first)
	}

	if status, body := fx.post(t, conv, map[string]any{"content": "q2"}); status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	sent := prov.lastSent(t)
	if roleString(sent) != "uau" || sent[0].Content != "q1" {
		t.Fatalf("roles = %q, first = %q", roleString(sent), sent[0].Content)
	}
	if last := sent[2].Content; !strings.Contains(last, "FILE-BODY") || !strings.Contains(last, "DOC-BODY") || !strings.HasSuffix(last, "q2") {
		t.Errorf("earlier attachments must stay in context:\n%s", last)
	}
}

func TestRejectedUploadsStoreNothingAndNeverReachTheModel(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	cases := map[string][]upload{
		"too many":  {up("1.txt", "x"), up("2.txt", "x"), up("3.txt", "x"), up("4.txt", "x")},
		"too large": {up("big.txt", strings.Repeat("a", 200<<10+1))},
		"binary":    {up("b.bin", "ab\x00cd")},
		"empty":     {up("e.txt", "")},
		"blank":     {up("e.txt", "  \n ")},
	}
	for name, files := range cases {
		conv := fx.newConversation(t)
		status, body := fx.post(t, conv, map[string]any{"content": "q", "files": files})
		if status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%v)", name, status, body)
		}
		if _, err := os.Stat(filepath.Join(fx.ConvDir, conv+".files")); !os.IsNotExist(err) {
			t.Errorf("%s: files directory created (%v)", name, err)
		}
		_, c := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
		if msgs, _ := c["messages"].([]any); len(msgs) != 0 {
			t.Errorf("%s: a rejected message was stored: %v", name, msgs)
		}
	}
	if n := prov.chatCalls(); n != 0 {
		t.Errorf("the provider was called %d times for rejected uploads", n)
	}
	// The error says which file and why.
	conv := fx.newConversation(t)
	_, body := fx.post(t, conv, map[string]any{"content": "q", "files": []upload{up("pic.bin", "a\x00b")}})
	if msg := body["error"].(map[string]any)["message"].(string); !strings.Contains(msg, "pic.bin") || !strings.Contains(msg, "not a text file") {
		t.Errorf("message = %q", msg)
	}
}

func TestRetryUsesStoredFilesAndIgnoresNewOnes(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-big")
	prov.limited["nim-big"] = true
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)

	if status, _ := fx.post(t, conv, map[string]any{"content": "q", "model": "default:nim-big", "files": []upload{up("kept.txt", "KEPT-FILE")}}); status != http.StatusTooManyRequests {
		t.Fatalf("expected the limited model to fail, got %d", status)
	}
	status, body := fx.post(t, conv, map[string]any{"content": "", "files": []upload{up("ignored.txt", "IGNORED-FILE")}})
	if status != http.StatusOK {
		t.Fatalf("retry status %d %v", status, body)
	}
	got := prov.lastSent(t)[0].Content
	if !strings.Contains(got, "KEPT-FILE") || strings.Contains(got, "IGNORED-FILE") {
		t.Errorf("retry must use the stored file only:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(fx.ConvDir, conv+".files", "002-ignored.txt")); !os.IsNotExist(err) {
		t.Errorf("a file sent with a retry must not be stored (%v)", err)
	}
}

func TestMissingStoredFileDoesNotBlockARetry(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-big")
	prov.limited["nim-big"] = true
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	if status, _ := fx.post(t, conv, map[string]any{"content": "q", "model": "default:nim-big", "files": []upload{up("lost.txt", "LOST-BODY")}}); status != http.StatusTooManyRequests {
		t.Fatalf("status %d", status)
	}
	if err := os.Remove(filepath.Join(fx.ConvDir, conv+".files", "001-lost.txt")); err != nil {
		t.Fatal(err)
	}
	status, body := fx.post(t, conv, map[string]any{"content": ""})
	if status != http.StatusOK {
		t.Fatalf("retry status %d %v", status, body)
	}
	got := prov.lastSent(t)[0].Content
	if !strings.Contains(got, "(attachment unavailable: lost.txt)") || strings.Contains(got, "LOST-BODY") {
		t.Errorf("a missing file must be named as unavailable:\n%s", got)
	}
}

func TestDeletingAConversationMovesItsFiles(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	if status, _ := fx.post(t, conv, map[string]any{"content": "q", "files": []upload{up("a.txt", "A")}}); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if resp, _ := doJSON(t, http.MethodDelete, fx.URL+"/api/v1/ai/conversations/"+conv, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(fx.ConvDir, conv+".files")); !os.IsNotExist(err) {
		t.Fatalf("the files directory must leave the active set: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fx.ConvDir, ".trash", conv+".files", "001-a.txt")); err != nil {
		t.Fatalf("files must be recoverable from the trash: %v", err)
	}
	// And it does not break listing.
	_, list := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations", nil)
	if c, _ := list["conversations"].([]any); len(c) != 0 {
		t.Fatalf("conversations = %v", c)
	}
}
