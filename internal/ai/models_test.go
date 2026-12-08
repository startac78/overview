package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestListModelsOpenAIShape(t *testing.T) {
	var gotPath, gotAuth, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotMethod = r.URL.Path, r.Header.Get("Authorization"), r.Method
		w.Write([]byte(`{"object":"list","data":[
			{"id":"nim-fast","object":"model"},
			{"id":"meta/llama-3.1-70b-instruct","object":"model"},
			{"id":"llama3:8b"},
			{"id":"nim-fast"},
			{"id":"  padded  "},
			{"id":""},
			{"object":"model"}
		]}`))
	}))
	defer srv.Close()

	// A trailing slash and a /v1 suffix must both work.
	c := New(srv.URL+"/v1/", "sekret", "ignored")
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"llama3:8b", "meta/llama-3.1-70b-instruct", "nim-fast", "padded"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if gotPath != "/v1/models" || gotMethod != http.MethodGet {
		t.Fatalf("request was %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sekret" {
		t.Fatalf("auth header = %q", gotAuth)
	}
}

func TestListModelsWithoutKeySendsNoAuthorization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get("Authorization"); v != "" {
			t.Errorf("unexpected Authorization %q", v)
		}
		w.Write([]byte(`{"data":[{"id":"a"}]}`))
	}))
	defer srv.Close()
	got, err := New(srv.URL, "", "m").ListModels(context.Background())
	if err != nil || !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestListModelsBareArrayAndEmpty(t *testing.T) {
	got, err := parseModelList([]byte(`[{"id":"b"},{"id":"a"}]`))
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("array: got %v, %v", got, err)
	}
	got, err = parseModelList([]byte(`{"data":[]}`))
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty: got %#v, %v (want non-nil empty slice)", got, err)
	}
}

func TestListModelsDropsUnusableIDs(t *testing.T) {
	long := strings.Repeat("x", maxModelIDLen+1)
	got, err := parseModelList([]byte(`{"data":[{"id":"ok"},{"id":"bad\nname"},{"id":"` + long + `"}]}`))
	if err != nil || !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestListModelsCapsTheList(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"data":[`)
	for i := 0; i < maxListedModels+50; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"id":"m` + strconv.Itoa(i) + `"}`)
	}
	sb.WriteString(`]}`)
	got, err := parseModelList([]byte(sb.String()))
	if err != nil || len(got) != maxListedModels {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
}

func TestListModelsErrors(t *testing.T) {
	t.Run("status error keeps status and body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad token", http.StatusUnauthorized)
		}))
		defer srv.Close()
		_, err := New(srv.URL, "k", "m").ListModels(context.Background())
		var se *StatusError
		if !errors.As(err, &se) || se.Status != 401 {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("html or garbage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte("<html>login</html>"))
		}))
		defer srv.Close()
		if _, err := New(srv.URL, "k", "m").ListModels(context.Background()); err == nil {
			t.Fatal("expected an error for a non-JSON body")
		}
	})
	t.Run("error object with 200", func(t *testing.T) {
		for _, body := range []string{`{"error":{"message":"nope"}}`, `{"error":"nope"}`} {
			if _, err := parseModelList([]byte(body)); err == nil {
				t.Fatalf("expected an error for %s", body)
			}
		}
	})
	t.Run("not configured", func(t *testing.T) {
		if _, err := New("", "", "m").ListModels(context.Background()); err == nil {
			t.Fatal("expected an error without a base URL")
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		if _, err := New(url, "k", "m").ListModels(context.Background()); err == nil {
			t.Fatal("expected a connection error")
		}
	})
}
