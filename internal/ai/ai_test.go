package ai_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Overview-Note/overview/internal/ai"
)

func TestDisabled(t *testing.T) {
	c := ai.New("", "", "")
	if c.Enabled() {
		t.Fatal("empty base URL should be disabled")
	}
	if _, err := c.Chat(context.Background(), nil, 0); err == nil {
		t.Fatal("expected error when disabled")
	}
}

func TestChat(t *testing.T) {
	var gotAuth, gotPath string
	var gotReq struct {
		Model    string       `json:"model"`
		Messages []ai.Message `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotReq)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi there"}}]}`))
	}))
	defer srv.Close()

	c := ai.New(srv.URL, "secret", "test-model")
	if !c.Enabled() || c.Model() != "test-model" {
		t.Fatalf("unexpected client state")
	}
	reply, err := c.Chat(context.Background(), []ai.Message{{Role: "user", Content: "hi"}}, 0.2)
	if err != nil {
		t.Fatal(err)
	}
	if reply != "hi there" {
		t.Fatalf("reply = %q", reply)
	}
	if gotAuth != "Bearer secret" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotReq.Model != "test-model" || len(gotReq.Messages) != 1 {
		t.Errorf("request payload = %+v", gotReq)
	}
}

func TestChatProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()

	c := ai.New(srv.URL, "", "m")
	if _, err := c.Chat(context.Background(), nil, 0); err == nil {
		t.Fatal("expected provider error")
	}
}

func TestMessageMarshalPlainAndWithImages(t *testing.T) {
	plain, err := json.Marshal(ai.Message{Role: "user", Content: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != `{"role":"user","content":"hi"}` {
		t.Fatalf("plain message changed shape: %s", plain)
	}

	img := ai.Message{Role: "user", Content: "what is this?", Images: []ai.Image{{MIME: "image/png", Data: []byte{1, 2, 3}}}}
	b, err := json.Marshal(img)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Role    string `json:"role"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if got.Role != "user" || len(got.Content) != 2 {
		t.Fatalf("unexpected: %s", b)
	}
	if got.Content[0].Type != "text" || got.Content[0].Text != "what is this?" {
		t.Fatalf("text part: %s", b)
	}
	if got.Content[1].Type != "image_url" || got.Content[1].ImageURL.URL != "data:image/png;base64,AQID" {
		t.Fatalf("image part: %s", b)
	}

	// Images without text still produce a valid list.
	only, _ := json.Marshal(ai.Message{Role: "user", Images: img.Images})
	if strings.Contains(string(only), `"type":"text"`) {
		t.Fatalf("empty text must not be sent as a part: %s", only)
	}
}

func TestMessageImagesAreNotDecodedFromJSON(t *testing.T) {
	var m ai.Message
	if err := json.Unmarshal([]byte(`{"role":"user","content":"x","Images":[{"MIME":"image/png","Data":"AQID"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Images) != 0 {
		t.Fatal("a request body must not be able to inject images")
	}
}
