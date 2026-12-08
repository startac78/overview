package aimodel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Overview-Note/overview/internal/core"
)

type memStore struct {
	mu sync.Mutex
	m  map[string]string
}

func newMem() *memStore { return &memStore{m: map[string]string{}} }
func (s *memStore) GetSetting(_ context.Context, k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[k], nil
}
func (s *memStore) SetSetting(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
	return nil
}

func valid() AddInput {
	return AddInput{Name: "EXAONE", BaseURL: "https://api.exaone.ai/v1/", Model: "k-exaone_v2.5", APIKey: "secret-key"}
}

func TestAddListNeverExposesKey(t *testing.T) {
	ctx := context.Background()
	r := New(newMem())
	m, err := r.Add(ctx, valid())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.ID, "m") || m.BaseURL != "https://api.exaone.ai/v1" || !m.HasKey || m.Builtin {
		t.Fatalf("unexpected model: %+v", m)
	}
	list, _ := r.List(ctx)
	if len(list) != 1 || list[0].ID != m.ID {
		t.Fatalf("list = %+v", list)
	}
	// A new Registry on the same store sees the persisted model.
	st := r.store
	r2 := New(st)
	list, _ = r2.List(ctx)
	if len(list) != 1 {
		t.Fatalf("not persisted: %+v", list)
	}
	c, got, err := r2.Client(ctx, m.ID)
	if err != nil || !c.Enabled() || c.Model() != "k-exaone_v2.5" || got.ID != m.ID {
		t.Fatalf("Client = %v %+v %v", c, got, err)
	}
}

func TestAddValidation(t *testing.T) {
	r := New(newMem())
	bad := []AddInput{
		{Name: "", BaseURL: "https://x/v1", Model: "m"},
		{Name: strings.Repeat("가", 61), BaseURL: "https://x/v1", Model: "m"},
		{Name: "n", BaseURL: "", Model: "m"},
		{Name: "n", BaseURL: "ftp://x/v1", Model: "m"},
		{Name: "n", BaseURL: "not a url", Model: "m"},
		{Name: "n", BaseURL: "https://user:pw@x/v1", Model: "m"},
		{Name: "n", BaseURL: "https://x/v1", Model: ""},
		{Name: "n", BaseURL: "https://x/v1", Model: strings.Repeat("a", 201)},
	}
	for i, in := range bad {
		if _, err := r.Add(context.Background(), in); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("case %d err = %v, want ErrInvalid", i, err)
		}
	}
	if list, _ := r.List(context.Background()); len(list) != 0 {
		t.Fatalf("invalid models stored: %+v", list)
	}
}

func TestMaxModels(t *testing.T) {
	ctx := context.Background()
	r := New(newMem())
	for i := 0; i < maxModels; i++ {
		if _, err := r.Add(ctx, valid()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Add(ctx, valid()); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestActiveDefaultsAndFallsBackAfterDelete(t *testing.T) {
	ctx := context.Background()
	r := New(newMem())
	if id, _ := r.Active(ctx); id != DefaultID {
		t.Fatalf("initial active = %q", id)
	}
	m, _ := r.Add(ctx, valid())
	if err := r.SetActive(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if id, _ := r.Active(ctx); id != m.ID {
		t.Fatalf("active = %q", id)
	}
	if err := r.SetActive(ctx, "nope"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("SetActive unknown err = %v", err)
	}
	if err := r.SetActive(ctx, DefaultID); err != nil {
		t.Fatal(err)
	}
	if err := r.SetActive(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if id, _ := r.Active(ctx); id != DefaultID {
		t.Fatalf("active after delete = %q", id)
	}
	if err := r.Delete(ctx, m.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestDefaultCannotBeRemovedOrServedByRegistry(t *testing.T) {
	ctx := context.Background()
	r := New(newMem())
	if err := r.Delete(ctx, DefaultID); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("delete default err = %v", err)
	}
	if _, _, err := r.Client(ctx, DefaultID); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("Client(default) err = %v", err)
	}
	if ok, _ := r.Exists(ctx, DefaultID); !ok {
		t.Fatal("default must exist")
	}
	if _, _, err := r.Client(ctx, "missing"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("Client(missing) err = %v", err)
	}
}

func TestStaleActiveIDFallsBackToDefault(t *testing.T) {
	ctx := context.Background()
	st := newMem()
	st.m[settingActive] = "mdeadbeef"
	if id, _ := New(st).Active(ctx); id != DefaultID {
		t.Fatalf("active = %q", id)
	}
}

func TestParseDiscovered(t *testing.T) {
	cases := []struct {
		id       string
		provider string
		model    string
		ok       bool
	}{
		{"default:nim-fast", "default", "nim-fast", true},
		{"default:meta/llama-3.1-70b-instruct", "default", "meta/llama-3.1-70b-instruct", true},
		{"default:llama3:8b", "default", "llama3:8b", true}, // only the first colon splits
		{"p1a2b3c4d:gpt-4o", "p1a2b3c4d", "gpt-4o", true},
		{"default", "", "", false},      // the plain default ID
		{"m1a2b3c4d", "", "", false},    // an added model ID
		{":model", "", "", false},       // no provider
		{"default:", "", "", false},     // no model
		{"default: x", "", "", false},   // padded model name
		{"default:a\nb", "", "", false}, // control character
		{"default:" + strings.Repeat("x", maxModelLen+1), "", "", false},
	}
	for _, tc := range cases {
		p, m, ok := ParseDiscovered(tc.id)
		if p != tc.provider || m != tc.model || ok != tc.ok {
			t.Errorf("ParseDiscovered(%q) = %q, %q, %v; want %q, %q, %v", tc.id, p, m, ok, tc.provider, tc.model, tc.ok)
		}
	}
	if got := DiscoveredID("default", "llama3:8b"); got != "default:llama3:8b" {
		t.Fatalf("DiscoveredID = %q", got)
	}
	if p, m, ok := ParseDiscovered(DiscoveredID("default", "llama3:8b")); !ok || p != "default" || m != "llama3:8b" {
		t.Fatalf("round trip failed: %q %q %v", p, m, ok)
	}
}

func TestIsServerDefault(t *testing.T) {
	for id, want := range map[string]bool{
		"default":          true,
		"default:nim-fast": true,
		"m1a2b3c4d":        false,
		"p1a2b3c4d:x":      false,
		"":                 false,
		"default:":         false,
		"defaultx":         false,
	} {
		if got := IsServerDefault(id); got != want {
			t.Errorf("IsServerDefault(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestDiscoveredDefaultModelsCanBeSelectedAndRemembered(t *testing.T) {
	ctx := context.Background()
	r := New(newMem())

	ok, err := r.Exists(ctx, "default:nim-fast")
	if err != nil || !ok {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if ok, _ := r.Exists(ctx, "default:"); ok {
		t.Fatal("a malformed discovered ID must not exist")
	}
	if ok, _ := r.Exists(ctx, "p1a2b3c4d:x"); ok {
		t.Fatal("an unknown provider must not exist yet")
	}
	if err := r.SetActive(ctx, "default:nim-fast"); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Active(ctx); got != "default:nim-fast" {
		t.Fatalf("Active = %q", got)
	}
	// The registry never builds a client for the server's own provider.
	if _, _, err := r.Client(ctx, "default:nim-fast"); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("Client err = %v", err)
	}
	// Deleting an unrelated added model keeps the discovered selection.
	m, err := r.Add(ctx, valid())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Active(ctx); got != "default:nim-fast" {
		t.Fatalf("Active after deleting another model = %q", got)
	}
}
