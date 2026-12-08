package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Overview-Note/overview/internal/ai"
	"github.com/Overview-Note/overview/internal/core"
)

type memSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSettings) GetSetting(_ context.Context, k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[k], nil
}

func (s *memSettings) SetSetting(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]string{}
	}
	s.m[k] = v
	return nil
}

func modelServer(t *testing.T, hits *atomic.Int32, ids ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		type e struct {
			ID string `json:"id"`
		}
		var data []e
		for _, id := range ids {
			data = append(data, e{id})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListModelsCachesAndRefreshes(t *testing.T) {
	var hits atomic.Int32
	srv := modelServer(t, &hits, "b", "a")
	svc := NewAI(nil, AIConfig{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "a"})
	ctx := context.Background()

	first, err := svc.ListModels(ctx, false)
	if err != nil || first.Cached || !reflect.DeepEqual(first.Models, []string{"a", "b"}) {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := svc.ListModels(ctx, false)
	if err != nil || !second.Cached || hits.Load() != 1 {
		t.Fatalf("second = %+v, %v, hits=%d", second, err, hits.Load())
	}
	// A forced refresh right after a lookup is ignored (rate protection).
	third, _ := svc.ListModels(ctx, true)
	if !third.Cached || hits.Load() != 1 {
		t.Fatalf("refresh too early was not ignored: %+v hits=%d", third, hits.Load())
	}
	// Once the list is old enough, a refresh goes to the provider again.
	svc.list.fetched = time.Now().Add(-modelListMinRefresh - time.Second)
	fourth, err := svc.ListModels(ctx, true)
	if err != nil || fourth.Cached || hits.Load() != 2 {
		t.Fatalf("fourth = %+v, %v, hits=%d", fourth, err, hits.Load())
	}
	// An expired list is fetched again without asking.
	svc.list.fetched = time.Now().Add(-modelListTTL - time.Second)
	fifth, _ := svc.ListModels(ctx, false)
	if fifth.Cached || hits.Load() != 3 {
		t.Fatalf("expired list was reused: %+v hits=%d", fifth, hits.Load())
	}
}

func TestListModelsResultIsACopy(t *testing.T) {
	var hits atomic.Int32
	srv := modelServer(t, &hits, "a", "b")
	svc := NewAI(nil, AIConfig{BaseURL: srv.URL + "/v1", Model: "a"})
	l, _ := svc.ListModels(context.Background(), false)
	l.Models[0] = "tampered"
	l2, _ := svc.ListModels(context.Background(), false)
	if l2.Models[0] != "a" {
		t.Fatalf("cache was modified through a returned slice: %v", l2.Models)
	}
}

func TestListModelsFollowsConfigChanges(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	a := modelServer(t, &hitsA, "from-a")
	b := modelServer(t, &hitsB, "from-b")
	store := &memSettings{}
	svc := NewAI(store, AIConfig{BaseURL: a.URL + "/v1", APIKey: "k1", Model: "x"})
	ctx := context.Background()

	l, _ := svc.ListModels(ctx, false)
	if !reflect.DeepEqual(l.Models, []string{"from-a"}) {
		t.Fatalf("got %v", l.Models)
	}
	if err := svc.SaveConfig(ctx, AIConfig{BaseURL: b.URL + "/v1", APIKey: "k1", Model: "x"}); err != nil {
		t.Fatal(err)
	}
	l, _ = svc.ListModels(ctx, false)
	if l.Cached || !reflect.DeepEqual(l.Models, []string{"from-b"}) {
		t.Fatalf("config change not noticed: %+v", l)
	}
	// Changing only the key also drops the cache.
	if err := svc.SaveConfig(ctx, AIConfig{BaseURL: b.URL + "/v1", APIKey: "k2", Model: "x"}); err != nil {
		t.Fatal(err)
	}
	l, _ = svc.ListModels(ctx, false)
	if l.Cached || hitsB.Load() != 2 {
		t.Fatalf("key change not noticed: %+v hitsB=%d", l, hitsB.Load())
	}
}

func TestListModelsFailureIsNotCached(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "nope", http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"data":[{"id":"ok"}]}`))
	}))
	defer srv.Close()
	svc := NewAI(nil, AIConfig{BaseURL: srv.URL + "/v1", Model: "m"})

	_, err := svc.ListModels(context.Background(), false)
	var se *ai.StatusError
	if !errors.As(err, &se) || se.Status != 502 {
		t.Fatalf("err = %v", err)
	}
	fail.Store(false)
	l, err := svc.ListModels(context.Background(), false)
	if err != nil || !reflect.DeepEqual(l.Models, []string{"ok"}) {
		t.Fatalf("after recovery: %+v, %v", l, err)
	}
}

func TestListModelsNeedsConfiguration(t *testing.T) {
	_, err := NewAI(nil, AIConfig{}).ListModels(context.Background(), false)
	if !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("err = %v, want an invalid-input error", err)
	}
}

func TestListModelsConcurrentCallsShareOneLookup(t *testing.T) {
	var hits atomic.Int32
	srv := modelServer(t, &hits, "a")
	svc := NewAI(nil, AIConfig{BaseURL: srv.URL + "/v1", Model: "a"})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ListModels(context.Background(), true); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("provider was asked %d times, want 1", hits.Load())
	}
}

func TestChatModelUsesTheGivenModelAndServerKey(t *testing.T) {
	var gotModel, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		gotModel, gotAuth = body.Model, r.Header.Get("Authorization")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	}))
	defer srv.Close()
	svc := NewAI(nil, AIConfig{BaseURL: srv.URL + "/v1", APIKey: "server-key", Model: "default-model"})

	reply, err := svc.ChatModel(context.Background(), " nim-big ", []ai.Message{{Role: "user", Content: "yo"}})
	if err != nil || reply != "hi" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if gotModel != "nim-big" || gotAuth != "Bearer server-key" {
		t.Fatalf("model=%q auth=%q", gotModel, gotAuth)
	}
	// The configured default model is untouched.
	if svc.Model() != "default-model" {
		t.Fatalf("default model changed to %q", svc.Model())
	}
	if _, err := svc.ChatModel(context.Background(), "", []ai.Message{{Role: "user", Content: "x"}}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("empty model: %v", err)
	}
	if _, err := svc.ChatModel(context.Background(), "m", nil); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("no messages: %v", err)
	}
}
