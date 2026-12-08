package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeLiteLLM stands in for the LiteLLM proxy or NIM endpoint the server is
// configured with. It lists models, answers chats, and records what it saw.
type fakeLiteLLM struct {
	*httptest.Server
	mu        sync.Mutex
	listHits  int
	chatModel []string // model names received by /chat/completions, in order
	chatAuth  []string
	listCode  int             // status for /models (0 = 200)
	limited   map[string]bool // models answered with 429
}

func newFakeLiteLLM(t *testing.T, models ...string) *fakeLiteLLM {
	t.Helper()
	f := &fakeLiteLLM{limited: map[string]bool{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			f.listHits++
			if f.listCode != 0 {
				http.Error(w, "Authentication Error, Received API Key = sk-sec***ret", f.listCode)
				return
			}
			type e struct {
				ID string `json:"id"`
			}
			var data []e
			for _, m := range models {
				data = append(data, e{m})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.chatModel = append(f.chatModel, body.Model)
			f.chatAuth = append(f.chatAuth, r.Header.Get("Authorization"))
			if f.limited[body.Model] {
				http.Error(w, `{"error":{"message":"rate limit reached for `+body.Model+`"}}`, http.StatusTooManyRequests)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
				"message": map[string]any{"role": "assistant", "content": "answer from " + body.Model},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeLiteLLM) models() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.chatModel...)
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func errMessage(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	s, _ := e["message"].(string)
	return s
}

func TestDiscoverListsProviderModelsWithoutLeakingTheKey(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-big", "meta/llama-3.1-70b-instruct")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")

	resp, body := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models/discover", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %v", resp.StatusCode, body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "sk-server-key") || strings.Contains(string(raw), prov.URL) {
		t.Fatalf("response leaks the key or the provider URL: %s", raw)
	}
	models, _ := body["models"].([]any)
	if len(models) != 3 {
		t.Fatalf("models = %v", models)
	}
	first, _ := models[0].(map[string]any)
	if first["id"] != "default:meta/llama-3.1-70b-instruct" || first["model"] != "meta/llama-3.1-70b-instruct" {
		t.Fatalf("first model = %v (want sorted, provider spelling kept)", first)
	}
	if body["cached"] != false {
		t.Fatalf("first lookup should not be cached: %v", body["cached"])
	}

	// The second call is served from the cache, the provider is asked once.
	_, body2 := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models/discover", nil)
	if body2["cached"] != true {
		t.Fatalf("second lookup should be cached: %v", body2["cached"])
	}
	prov.mu.Lock()
	hits := prov.listHits
	prov.mu.Unlock()
	if hits != 1 {
		t.Fatalf("provider asked %d times, want 1", hits)
	}
}

func TestDiscoverFailureDoesNotEchoTheProviderAndDoesNotBreakTheDefault(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	prov.listCode = http.StatusUnauthorized
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")

	resp, body := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models/discover", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d body = %v", resp.StatusCode, body)
	}
	if msg := errMessage(body); !strings.Contains(msg, "401") || strings.Contains(msg, "sk-sec") {
		t.Fatalf("message = %q (want the status, never the provider's text)", msg)
	}

	// The default model still answers.
	conv := fx.newConversation(t)
	resp, body = doJSON(t, http.MethodPost, fx.URL+"/api/v1/ai/conversations/"+conv+"/messages", map[string]string{"content": "hello"})
	if resp.StatusCode != http.StatusOK || body["reply"] != "answer from nim-fast" {
		t.Fatalf("default chat broke: %d %v", resp.StatusCode, body)
	}
}

func TestDiscoverNeedsConfiguredAI(t *testing.T) {
	fx := newWorkspaceFixture(t, "", "", "")
	resp, _ := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models/discover", nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestChatWithADiscoveredModel(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-big", "llama3:8b")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	url := fx.URL + "/api/v1/ai/conversations/" + conv + "/messages"

	// Default (no model in the request) uses the configured model.
	resp, body := doJSON(t, http.MethodPost, url, map[string]string{"content": "one"})
	if resp.StatusCode != http.StatusOK || body["model"] != "nim-fast" {
		t.Fatalf("default: %d %v", resp.StatusCode, body)
	}

	// A discovered model is sent with the server's URL and key. A model name with a
	// colon keeps working because only the first colon separates the provider.
	for _, name := range []string{"nim-big", "llama3:8b"} {
		resp, body = doJSON(t, http.MethodPost, url, map[string]string{"content": "to " + name, "model": "default:" + name})
		if resp.StatusCode != http.StatusOK || body["reply"] != "answer from "+name || body["model"] != name {
			t.Fatalf("%s: %d %v", name, resp.StatusCode, body)
		}
	}
	want := []string{"nim-fast", "nim-big", "llama3:8b"}
	got := prov.models()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("provider saw models %v, want %v", got, want)
	}
	prov.mu.Lock()
	for _, a := range prov.chatAuth {
		if a != "Bearer sk-server-key" {
			t.Errorf("auth = %q", a)
		}
	}
	prov.mu.Unlock()

	// The selection is remembered, and the model is written into the Markdown.
	_, list := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models", nil)
	if list["active"] != "default:llama3:8b" {
		t.Fatalf("active = %v", list["active"])
	}
	files, _ := filepath.Glob(filepath.Join(fx.ConvDir, "*.md"))
	if len(files) != 1 {
		t.Fatalf("conversation files = %v", files)
	}
	md, _ := os.ReadFile(files[0])
	for _, want := range []string{"model=nim-fast", "model=nim-big", "model=llama3:8b"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
}

func TestDiscoveredModelLimitErrorsAskForAnotherModelAndRetryWorks(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast", "nim-big")
	prov.limited["nim-big"] = true
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	url := fx.URL + "/api/v1/ai/conversations/" + conv + "/messages"

	resp, body := doJSON(t, http.MethodPost, url, map[string]string{"content": "hi", "model": "default:nim-big"})
	if resp.StatusCode != http.StatusTooManyRequests || errCode(body) != "ai_limit" {
		t.Fatalf("limit: %d %v", resp.StatusCode, body)
	}
	if msg := errMessage(body); !strings.Contains(msg, "nim-big") || !strings.Contains(msg, "another model") {
		t.Fatalf("message = %q", msg)
	}

	// Retry with another model: empty content re-asks about the saved user message.
	resp, body = doJSON(t, http.MethodPost, url, map[string]string{"content": "", "model": "default:nim-fast"})
	if resp.StatusCode != http.StatusOK || body["reply"] != "answer from nim-fast" {
		t.Fatalf("retry: %d %v", resp.StatusCode, body)
	}
}

func TestMalformedAndUnknownModelIDsAreRejected(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	conv := fx.newConversation(t)
	url := fx.URL + "/api/v1/ai/conversations/" + conv + "/messages"

	for _, id := range []string{"default:", "nope:model", "m00000000", "default: padded"} {
		resp, body := doJSON(t, http.MethodPost, url, map[string]string{"content": "x", "model": id})
		if resp.StatusCode != http.StatusBadRequest || errMessage(body) != "unknown model" {
			t.Errorf("%q: %d %v", id, resp.StatusCode, body)
		}
	}
	// Nothing was saved or sent for the rejected requests.
	if got := prov.models(); len(got) != 0 {
		t.Fatalf("provider was called for rejected requests: %v", got)
	}
	_, c := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/conversations/"+conv, nil)
	if msgs, _ := c["messages"].([]any); len(msgs) != 0 {
		t.Fatalf("messages were saved for a rejected model: %v", msgs)
	}
}

func TestExistingModelListStillWorks(t *testing.T) {
	prov := newFakeLiteLLM(t, "nim-fast")
	fx := newWorkspaceFixture(t, prov.URL+"/v1", "sk-server-key", "nim-fast")
	resp, body := doJSON(t, http.MethodGet, fx.URL+"/api/v1/ai/models", nil)
	if resp.StatusCode != http.StatusOK || body["active"] != "default" {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
	models, _ := body["models"].([]any)
	if len(models) != 1 {
		t.Fatalf("models = %v", models)
	}
	m, _ := models[0].(map[string]any)
	if m["id"] != "default" || m["model"] != "nim-fast" || m["builtin"] != true {
		t.Fatalf("builtin model = %v", m)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "sk-server-key") {
		t.Fatal("model list leaks the key")
	}
}
