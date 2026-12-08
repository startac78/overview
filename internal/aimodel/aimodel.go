// Package aimodel keeps the list of extra AI models that can be chosen in the
// AI Workspace, and which model was used last.
//
// The server's own AI configuration (OVERVIEW_AI_* and Settings > AI) is the
// built-in "default" model and is handled by service.AIService; it is not
// stored here. Models added at runtime live in the same settings table as the
// existing AI configuration, API keys included, and keys are never returned by
// any method of this package.
package aimodel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/Overview-Note/overview/internal/ai"
	"github.com/Overview-Note/overview/internal/core"
)

const (
	// DefaultID identifies the built-in model backed by the server configuration.
	DefaultID = "default"

	settingModels = "ai_models"
	settingActive = "ai_workspace_active_model"

	maxModels    = 20
	maxNameRunes = 60
	maxModelLen  = 200
	maxKeyLen    = 1024
)

// DiscoveredID builds the ID of a model that a provider reports through
// GET /models. These models are not stored: the ID alone says which provider to
// ask and which model name to send. The built-in server provider is
// DefaultID, so the server's own LiteLLM or NIM models look like "default:nim-fast".
func DiscoveredID(providerID, model string) string { return providerID + ":" + model }

// ParseDiscovered splits an ID made by DiscoveredID. Only the first colon
// separates the provider, because model names may contain colons or slashes
// ("llama3:8b", "meta/llama-3.1-70b-instruct"). ok is false for plain IDs and
// for model names that could not be sent to a provider.
func ParseDiscovered(id string) (providerID, model string, ok bool) {
	i := strings.Index(id, ":")
	if i <= 0 {
		return "", "", false
	}
	providerID, model = id[:i], id[i+1:]
	if model == "" || len(model) > maxModelLen || strings.TrimSpace(model) != model ||
		strings.ContainsFunc(model, unicode.IsControl) {
		return "", "", false
	}
	return providerID, model, true
}

// IsServerDefault reports whether id is served by the server's own AI
// configuration: the default model itself or a model discovered from it.
func IsServerDefault(id string) bool {
	if id == DefaultID {
		return true
	}
	p, _, ok := ParseDiscovered(id)
	return ok && p == DefaultID
}

// Store is the settings storage the registry persists to.
type Store interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
}

// Model is the public view of a model. It never includes the API key.
type Model struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	HasKey  bool   `json:"hasKey"`
	Builtin bool   `json:"builtin"`
}

// AddInput describes a model to add.
type AddInput struct {
	Name    string
	BaseURL string
	Model   string
	APIKey  string
}

type stored struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	APIKey  string `json:"apiKey,omitempty"`
}

func (s stored) public() Model {
	return Model{ID: s.ID, Name: s.Name, BaseURL: s.BaseURL, Model: s.Model, HasKey: s.APIKey != ""}
}

// Registry reads and writes the added models.
type Registry struct {
	store Store
	mu    sync.Mutex
}

// New returns a Registry backed by store.
func New(store Store) *Registry { return &Registry{store: store} }

func (r *Registry) load(ctx context.Context) ([]stored, error) {
	raw, err := r.store.GetSetting(ctx, settingModels)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var list []stored
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (r *Registry) save(ctx context.Context, list []stored) error {
	if list == nil {
		list = []stored{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return r.store.SetSetting(ctx, settingModels, string(b))
}

// List returns the added models (not the built-in default), without keys.
func (r *Registry) List(ctx context.Context) ([]Model, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(list))
	for _, m := range list {
		out = append(out, m.public())
	}
	return out, nil
}

// Add validates and stores a new model.
func (r *Registry) Add(ctx context.Context, in AddInput) (Model, error) {
	name := strings.Join(strings.Fields(in.Name), " ")
	if name == "" {
		return Model{}, core.Invalidf("name is required")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return Model{}, core.Invalidf("name must be at most %d characters", maxNameRunes)
	}
	base, err := cleanBaseURL(in.BaseURL)
	if err != nil {
		return Model{}, err
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		return Model{}, core.Invalidf("model is required")
	}
	if len(model) > maxModelLen {
		return Model{}, core.Invalidf("model must be at most %d bytes", maxModelLen)
	}
	key := strings.TrimSpace(in.APIKey)
	if len(key) > maxKeyLen {
		return Model{}, core.Invalidf("api key is too long")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.load(ctx)
	if err != nil {
		return Model{}, err
	}
	if len(list) >= maxModels {
		return Model{}, core.Invalidf("at most %d added models are allowed", maxModels)
	}
	id, err := newID(list)
	if err != nil {
		return Model{}, err
	}
	m := stored{ID: id, Name: name, BaseURL: base, Model: model, APIKey: key}
	if err := r.save(ctx, append(list, m)); err != nil {
		return Model{}, err
	}
	return m.public(), nil
}

// Delete removes an added model. The built-in default cannot be removed. If the
// removed model was the active one, the active model falls back to the default.
func (r *Registry) Delete(ctx context.Context, id string) error {
	if id == DefaultID {
		return core.Invalidf("the default model cannot be removed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.load(ctx)
	if err != nil {
		return err
	}
	kept := make([]stored, 0, len(list))
	found := false
	for _, m := range list {
		if m.ID == id {
			found = true
			continue
		}
		kept = append(kept, m)
	}
	if !found {
		return core.ErrNotFound
	}
	if err := r.save(ctx, kept); err != nil {
		return err
	}
	if cur, err := r.store.GetSetting(ctx, settingActive); err == nil && cur == id {
		return r.store.SetSetting(ctx, settingActive, DefaultID)
	}
	return nil
}

// Exists reports whether id names the default model or an added model.
//
// A model discovered from the server default ("default:<name>") exists whenever
// its name is well formed: the provider's current list is not consulted, so a
// model that was removed upstream is reported by the provider when it is used.
func (r *Registry) Exists(ctx context.Context, id string) (bool, error) {
	if IsServerDefault(id) {
		return true, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.load(ctx)
	if err != nil {
		return false, err
	}
	for _, m := range list {
		if m.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// Client returns an AI client for an added model.
func (r *Registry) Client(ctx context.Context, id string) (*ai.Client, Model, error) {
	if IsServerDefault(id) {
		return nil, Model{}, core.Invalidf("the default model is served by the server AI configuration")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.load(ctx)
	if err != nil {
		return nil, Model{}, err
	}
	for _, m := range list {
		if m.ID == id {
			return ai.New(m.BaseURL, m.APIKey, m.Model), m.public(), nil
		}
	}
	return nil, Model{}, core.ErrNotFound
}

// Active returns the model that was selected last. It is the default model when
// nothing was selected yet or the selected model no longer exists.
func (r *Registry) Active(ctx context.Context) (string, error) {
	id, err := r.store.GetSetting(ctx, settingActive)
	if err != nil {
		return DefaultID, err
	}
	if id == "" {
		return DefaultID, nil
	}
	ok, err := r.Exists(ctx, id)
	if err != nil {
		return DefaultID, err
	}
	if !ok {
		return DefaultID, nil
	}
	return id, nil
}

// SetActive remembers id as the last selected model.
func (r *Registry) SetActive(ctx context.Context, id string) error {
	ok, err := r.Exists(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return core.ErrNotFound
	}
	return r.store.SetSetting(ctx, settingActive, id)
}

func cleanBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", core.Invalidf("base url is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", core.Invalidf("base url must be an http or https URL")
	}
	if u.User != nil {
		return "", core.Invalidf("base url must not contain credentials")
	}
	return strings.TrimRight(raw, "/"), nil
}

func newID(existing []stored) (string, error) {
	for i := 0; i < 5; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		id := "m" + hex.EncodeToString(b[:])
		clash := false
		for _, m := range existing {
			if m.ID == id {
				clash = true
				break
			}
		}
		if !clash {
			return id, nil
		}
	}
	return "", core.Invalidf("could not allocate a model id")
}
