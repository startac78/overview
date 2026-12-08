package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Overview-Note/overview/internal/ai"
	"github.com/Overview-Note/overview/internal/aimodel"
	"github.com/Overview-Note/overview/internal/core"
)

// AI Workspace model selection. The built-in "default" model is the server's
// own AI configuration; additional models are stored by aimodel.Registry. API
// keys are write-only: no response here contains one.

type aiModelView struct {
	aimodel.Model
	// Available is false when the model cannot be used right now, for example
	// when the server's default AI is not configured.
	Available bool `json:"available"`
}

type aiModelAddRequest struct {
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	APIKey  string `json:"apiKey"`
}

type aiModelActiveRequest struct {
	ID string `json:"id"`
}

func (s *Server) modelRegistry(w http.ResponseWriter) (*aimodel.Registry, bool) {
	if s.opts.Models == nil {
		writeError(w, http.StatusServiceUnavailable, "model management is not available")
		return nil, false
	}
	return s.opts.Models, true
}

func (s *Server) builtinModel(includeURL bool) aiModelView {
	v := aiModelView{Model: aimodel.Model{ID: aimodel.DefaultID, Name: "Server default", Builtin: true}}
	if s.opts.AI != nil {
		baseURL, model, hasKey := s.opts.AI.Config()
		v.Model.Model = model
		v.Model.HasKey = hasKey
		if includeURL {
			v.Model.BaseURL = baseURL
		}
		v.Available = s.opts.AI.Enabled()
	}
	return v
}

func (s *Server) handleAIModelList(w http.ResponseWriter, r *http.Request) {
	reg, ok := s.modelRegistry(w)
	if !ok {
		return
	}
	// Endpoint URLs can embed account identifiers, so only administrators see them.
	user, hasUser := userFromContext(r.Context())
	isAdmin := hasUser && user.Role == core.RoleAdmin

	added, err := reg.List(r.Context())
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	models := []aiModelView{s.builtinModel(isAdmin)}
	for _, m := range added {
		if !isAdmin {
			m.BaseURL = ""
		}
		models = append(models, aiModelView{Model: m, Available: true})
	}
	active, err := reg.Active(r.Context())
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models, "active": active})
}

type discoveredModel struct {
	ID    string `json:"id"`
	Model string `json:"model"`
}

// handleAIModelDiscover lists the models the server's own AI provider offers
// (GET {base}/models), so they do not have to be registered one by one. The
// list is cached on the server; ?refresh=1 asks for a new lookup. A provider
// failure only affects this call: the default model and chats keep working.
// The response carries model names only, never the key or the provider's
// error text (some providers echo parts of the credentials there).
func (s *Server) handleAIModelDiscover(w http.ResponseWriter, r *http.Request) {
	if s.opts.AI == nil || !s.opts.AI.Enabled() {
		writeError(w, http.StatusServiceUnavailable, "AI is not configured")
		return
	}
	list, err := s.opts.AI.ListModels(r.Context(), r.URL.Query().Get("refresh") == "1")
	if err != nil {
		s.logger.Warn("model discovery failed", "error", err)
		writeError(w, http.StatusBadGateway, discoveryFailure(err))
		return
	}
	models := make([]discoveredModel, 0, len(list.Models))
	for _, name := range list.Models {
		models = append(models, discoveredModel{ID: aimodel.DiscoveredID(aimodel.DefaultID, name), Model: name})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":  map[string]string{"id": aimodel.DefaultID, "name": "Server default"},
		"models":    models,
		"fetchedAt": list.FetchedAt.UTC().Format(time.RFC3339),
		"cached":    list.Cached,
	})
}

// discoveryFailure describes a failed lookup without repeating anything the
// provider sent back.
func discoveryFailure(err error) string {
	if se, ok := asStatusError(err); ok {
		switch se.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Sprintf("the provider rejected the server's credentials (%d)", se.Status)
		case http.StatusNotFound:
			return "the provider has no model list at {base}/models (404)"
		}
		return fmt.Sprintf("the provider answered %d when the model list was requested", se.Status)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "the provider did not answer in time"
	}
	return "the provider could not be reached or sent an unreadable model list"
}

func (s *Server) handleAIModelAdd(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	reg, ok := s.modelRegistry(w)
	if !ok {
		return
	}
	var req aiModelAddRequest
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	m, err := reg.Add(r.Context(), aimodel.AddInput{
		Name: req.Name, BaseURL: req.BaseURL, Model: req.Model, APIKey: req.APIKey,
	})
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, aiModelView{Model: m, Available: true})
}

func (s *Server) handleAIModelDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	reg, ok := s.modelRegistry(w)
	if !ok {
		return
	}
	if err := reg.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAIModelActive(w http.ResponseWriter, r *http.Request) {
	reg, ok := s.modelRegistry(w)
	if !ok {
		return
	}
	var req aiModelActiveRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if err := reg.SetActive(r.Context(), strings.TrimSpace(req.ID)); err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"active": strings.TrimSpace(req.ID)})
}

// chatWithModel sends history to the default model, to a model discovered from
// the server's provider, or to an added model, and returns the reply together
// with the provider model name that answered.
func (s *Server) chatWithModel(ctx context.Context, modelID string, history []ai.Message) (reply, modelName string, err error) {
	if modelID == aimodel.DefaultID {
		if s.opts.AI == nil || !s.opts.AI.Enabled() {
			return "", "", core.Invalidf("AI is not configured")
		}
		reply, err = s.opts.AI.Chat(ctx, history)
		return reply, s.opts.AI.Model(), err
	}
	if _, model, ok := aimodel.ParseDiscovered(modelID); ok && aimodel.IsServerDefault(modelID) {
		// A model the server's own provider offers: same URL and key, other model name.
		if s.opts.AI == nil || !s.opts.AI.Enabled() {
			return "", "", core.Invalidf("AI is not configured")
		}
		reply, err = s.opts.AI.ChatModel(ctx, model, history)
		return reply, model, err
	}
	if s.opts.Models == nil {
		return "", "", core.ErrNotFound
	}
	client, m, err := s.opts.Models.Client(ctx, modelID)
	if err != nil {
		return "", "", err
	}
	reply, err = client.Chat(ctx, history, 0.3)
	return reply, m.Model, err
}

// limitMessage explains a refused request in plain words and passes the
// provider's own message along, because providers word these errors differently.
func limitMessage(model string, err error) string {
	detail := err.Error()
	if se, ok := asStatusError(err); ok {
		detail = fmt.Sprintf("%d %s", se.Status, se.Body)
	}
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	return fmt.Sprintf("Model %q reached its usage limit or is being rate limited, so it cannot answer right now. "+
		"Choose another model and press Retry. Provider said: %s", model, detail)
}

func asStatusError(err error) (*ai.StatusError, bool) {
	var se *ai.StatusError
	if errors.As(err, &se) {
		return se, true
	}
	return nil, false
}
