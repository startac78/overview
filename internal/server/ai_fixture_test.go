package server_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Overview-Note/overview/internal/aimodel"
	"github.com/Overview-Note/overview/internal/conversation"
	"github.com/Overview-Note/overview/internal/index"
	"github.com/Overview-Note/overview/internal/server"
	"github.com/Overview-Note/overview/internal/service"
	"github.com/Overview-Note/overview/internal/store"
)

type workspaceFixture struct {
	URL     string
	ConvDir string
	Svc     *service.Service // to create notes the conversations can reference
	notes   string
}

// newWorkspaceFixture builds a server with AI Workspace wired the way app.go
// does: server AI configuration, model registry and Markdown conversations.
func newWorkspaceFixture(t *testing.T, baseURL, apiKey, model string) *workspaceFixture {
	t.Helper()
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	assets := filepath.Join(root, "assets")
	for _, d := range []string{notes, assets} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ix, err := index.Open(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	st := store.New(notes, assets)
	svc := service.New(st, ix, st, nil, nil)

	convDir := filepath.Join(root, "ai", "conversations")
	convStore := conversation.New(convDir)
	if err := convStore.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(svc, server.Options{
		MaxUploadBytes: 1 << 20,
		Auth:           service.NewAuth(ix, "none"),
		AI:             service.NewAI(ix, service.AIConfig{BaseURL: baseURL, APIKey: apiKey, Model: model}),
		Models:         aimodel.New(ix),
		Conversations:  convStore,
	}).Handler())
	t.Cleanup(ts.Close)
	return &workspaceFixture{URL: ts.URL, ConvDir: convDir, Svc: svc, notes: notes}
}

func (f *workspaceFixture) newConversation(t *testing.T) string {
	t.Helper()
	_, body := doJSON(t, "POST", f.URL+"/api/v1/ai/conversations", map[string]string{})
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatalf("conversation was not created: %v", body)
	}
	return id
}

// removeNote deletes a note file behind the service's back, like an outside edit.
func (f *workspaceFixture) removeNote(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.notes, filepath.FromSlash(path))); err != nil {
		t.Fatal(err)
	}
}
