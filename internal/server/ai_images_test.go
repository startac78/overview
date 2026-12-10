package server_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, 3, 3))
	for x := 0; x < 3; x++ {
		m.Set(x, x, color.RGBA{R: 255, A: 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func upImg(name string, data []byte) upload {
	return upload{"name": name, "data": base64.StdEncoding.EncodeToString(data)}
}

func getRaw(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestImageReachesTheModelAsAnImagePartAndIsNotRepeated(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	img := testPNG(t)

	status, body := fx.post(t, conv, map[string]any{"content": "이 화면 설명해줘", "files": []upload{upImg("화면 캡처.png", img)}})
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	sent := prov.lastSent(t)
	if len(sent) != 1 || len(sent[0].Images) != 1 {
		t.Fatalf("provider received %+v", sent)
	}
	if want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(img); sent[0].Images[0] != want {
		t.Errorf("image part differs from the upload")
	}
	if !strings.Contains(sent[0].Content, "이 화면 설명해줘") || !strings.Contains(sent[0].Content, "[Attached image: 화면 캡처.png]") {
		t.Errorf("text part:\n%s", sent[0].Content)
	}
	if strings.Contains(sent[0].Content, "<attachment") {
		t.Errorf("a picture must not be sent as a text attachment:\n%s", sent[0].Content)
	}

	// Stored: marked as an image, bytes beside the conversation, none in the Markdown.
	first := body["conversation"].(map[string]any)["messages"].([]any)[0].(map[string]any)
	f := first["files"].([]any)[0].(map[string]any)
	if f["image"] != true || f["id"] != "001-화면 캡처.png" {
		t.Fatalf("file ref: %v", f)
	}
	if first["content"] != "이 화면 설명해줘" {
		t.Fatalf("stored text changed: %v", first["content"])
	}
	md, _ := os.ReadFile(filepath.Join(fx.ConvDir, conv+".md"))
	if !strings.Contains(string(md), "files=001-") || strings.Contains(string(md), "iVBOR") {
		t.Fatalf("the Markdown must list the picture, never hold it:\n%s", md)
	}
	if b, err := os.ReadFile(filepath.Join(fx.ConvDir, conv+".files", "001-화면 캡처.png")); err != nil || !bytes.Equal(b, img) {
		t.Fatalf("picture not stored: %v", err)
	}

	// The next turn names the picture but does not send it again.
	if status, body := fx.post(t, conv, map[string]any{"content": "방금 그림에서 빨간 부분은?"}); status != http.StatusOK {
		t.Fatalf("second turn: %d %v", status, body)
	}
	sent = prov.lastSent(t)
	if roleString(sent) != "uau" {
		t.Fatalf("roles = %q", roleString(sent))
	}
	for i, m := range sent {
		if len(m.Images) != 0 {
			t.Errorf("message %d carries a picture again", i)
		}
	}
	if !strings.Contains(sent[0].Content, "[Image attached earlier, not shown again: 화면 캡처.png]") {
		t.Errorf("earlier picture must be named:\n%s", sent[0].Content)
	}
}

func TestImageAndTextFileTravelTogetherEachTheirWay(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	status, body := fx.post(t, conv, map[string]any{"content": "비교", "files": []upload{up("n.txt", "TEXT-BODY"), upImg("a.png", testPNG(t))}})
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	m := prov.lastSent(t)[0]
	if !strings.Contains(m.Content, "TEXT-BODY") || len(m.Images) != 1 {
		t.Fatalf("text %q images %d", m.Content, len(m.Images))
	}
	if strings.Count(m.Content, "<attachment") != 1 {
		t.Errorf("only the text file is an attachment:\n%s", m.Content)
	}
}

func TestRetryResendsThePictureOfTheUnansweredMessage(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-text")
	prov.noVision["nim-text"] = true
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)

	// A model without vision refuses; the message stays and the error says why.
	status, body := fx.post(t, conv, map[string]any{"content": "뭐가 보여?", "model": "default:nim-text", "files": []upload{upImg("a.png", testPNG(t))}})
	if status != http.StatusBadGateway {
		t.Fatalf("status %d %v", status, body)
	}
	msg := errMessage(body)
	if !strings.Contains(msg, "may not support images") || !strings.Contains(msg, "nim-text") || !strings.Contains(msg, "does not support image input") {
		t.Errorf("error should explain and pass the provider's words on: %q", msg)
	}
	_, got := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
	if n := len(got["messages"].([]any)); n != 1 {
		t.Fatalf("the user message must stay without a reply, got %d messages", n)
	}

	// Retry with a vision model: empty content, the stored picture is sent again.
	status, body = fx.post(t, conv, map[string]any{"content": "", "model": "default:nim-fast"})
	if status != http.StatusOK {
		t.Fatalf("retry: %d %v", status, body)
	}
	if m := prov.lastSent(t)[0]; len(m.Images) != 1 || !strings.Contains(m.Content, "뭐가 보여?") {
		t.Fatalf("retry sent %+v", m)
	}
}

func TestOtherProviderErrorsKeepTheirOwnMessage(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	prov.limited["nim-fast"] = true
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	status, body := fx.post(t, conv, map[string]any{"content": "q", "files": []upload{upImg("a.png", testPNG(t))}})
	if status != http.StatusTooManyRequests || errCode(body) != "ai_limit" {
		t.Fatalf("a rate limit must stay a rate limit even with a picture: %d %v", status, body)
	}
}

func TestBadImageIsRefusedBeforeAnythingIsStored(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	for name, f := range map[string]upload{
		"text as png": upImg("a.png", []byte("not a picture")),
		"svg":         upImg("a.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)),
		"too big":     upImg("big.png", append(testPNG(t), make([]byte, 1<<20)...)),
	} {
		if status, body := fx.post(t, conv, map[string]any{"content": "q", "files": []upload{f}}); status != http.StatusBadRequest {
			t.Errorf("%s: status %d %v", name, status, body)
		}
	}
	if prov.chatCalls() != 0 {
		t.Error("the provider must not be called for a refused upload")
	}
	_, got := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
	if n := len(got["messages"].([]any)); n != 0 {
		t.Fatalf("a refused upload left %d messages", n)
	}
	if _, err := os.Stat(filepath.Join(fx.ConvDir, conv+".files")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(fx.ConvDir, conv+".files"))
		if len(entries) != 0 {
			t.Errorf("a refused upload left files: %v", entries)
		}
	}
}

func TestThreeFullSizeImagesFitInOneMessage(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	big := append(testPNG(t), make([]byte, (1<<20)-len(testPNG(t)))...) // exactly the limit
	status, body := fx.post(t, conv, map[string]any{"content": "셋 다", "files": []upload{upImg("1.png", big), upImg("2.png", big), upImg("3.png", big)}})
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	if got := len(prov.lastSent(t)[0].Images); got != 3 {
		t.Fatalf("provider got %d images", got)
	}
}

func TestMissingPictureIsNamedNotFatal(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	if status, body := fx.post(t, conv, map[string]any{"content": "q", "model": "default:nim-fast", "files": []upload{upImg("gone.png", testPNG(t))}}); status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	// Remove the picture and the reply, then retry: the request still goes out.
	if err := os.Remove(filepath.Join(fx.ConvDir, conv+".files", "001-gone.png")); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(fx.ConvDir, conv+".md"))
	cut := strings.Index(string(md), "\n<!-- overview:message role=assistant")
	if err := os.WriteFile(filepath.Join(fx.ConvDir, conv+".md"), md[:cut+1], 0o644); err != nil {
		t.Fatal(err)
	}
	status, body := fx.post(t, conv, map[string]any{"content": "", "model": "default:nim-fast"})
	if status != http.StatusOK {
		t.Fatalf("retry status %d %v", status, body)
	}
	m := prov.lastSent(t)[0]
	if len(m.Images) != 0 || !strings.Contains(m.Content, "(image unavailable: gone.png)") {
		t.Fatalf("sent %+v", m)
	}
}

func TestPicturesAreServedBackSafely(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	img := testPNG(t)
	if status, body := fx.post(t, conv, map[string]any{"content": "q", "files": []upload{upImg("화면 캡처.png", img), up("n.txt", "SECRET-TEXT")}}); status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	base := fx.URL + "/api/v1/ai/conversations/" + conv + "/files/"

	resp, b := getRaw(t, base+"001-%ED%99%94%EB%A9%B4%20%EC%BA%A1%EC%B2%98.png")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(b, img) {
		t.Fatalf("picture: %d, %d bytes", resp.StatusCode, len(b))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("content type %q", ct)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("headers: %v", resp.Header)
	}

	// Text files are not served, and nothing outside the conversation is.
	for _, path := range []string{"002-n.txt", "..%2F..%2Fetc%2Fpasswd.png", "001-missing.png", "1-a.png"} {
		if resp, b := getRaw(t, base+path); resp.StatusCode == http.StatusOK || strings.Contains(string(b), "SECRET-TEXT") {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}
	if resp, _ := getRaw(t, fx.URL+"/api/v1/ai/conversations/not-an-id/files/001-a.png"); resp.StatusCode == http.StatusOK {
		t.Error("bad conversation id was served")
	}

	// A file that has a picture's name but other bytes is not served.
	if err := os.WriteFile(filepath.Join(fx.ConvDir, conv+".files", "009-evil.png"), []byte("<html><script>alert(1)</script></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if resp, b := getRaw(t, base+"009-evil.png"); resp.StatusCode == http.StatusOK || strings.Contains(string(b), "script") {
		t.Errorf("non-image bytes served: %d", resp.StatusCode)
	}
}

func TestReplyRecordsHowLongTheModelTookAndKeepsIt(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	status, body := fx.post(t, conv, map[string]any{"content": "q"})
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	msgs := body["conversation"].(map[string]any)["messages"].([]any)
	user, reply := msgs[0].(map[string]any), msgs[1].(map[string]any)
	if took, _ := reply["tookMs"].(float64); took < 1 {
		t.Fatalf("reply has no tookMs: %v", reply)
	}
	if _, has := user["tookMs"]; has {
		t.Errorf("a user message must not carry tookMs: %v", user)
	}
	if reply["model"] != "nim-fast" {
		t.Errorf("model: %v", reply["model"])
	}
	md, _ := os.ReadFile(filepath.Join(fx.ConvDir, conv+".md"))
	if !strings.Contains(string(md), " model=nim-fast took=") {
		t.Fatalf("took is not stored:\n%s", md)
	}
	_, again := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
	if took, _ := again["messages"].([]any)[1].(map[string]any)["tookMs"].(float64); took < 1 {
		t.Fatalf("tookMs lost on reload: %v", again["messages"])
	}
}
