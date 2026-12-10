package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Overview-Note/overview/internal/ai"
	"github.com/Overview-Note/overview/internal/aimodel"
	"github.com/Overview-Note/overview/internal/conversation"
	"github.com/Overview-Note/overview/internal/core"
)

// AI Workspace conversations. They are stored as Markdown files separate from
// the notes vault and are never promoted into Knowledge documents implicitly.
// The existing stateless /ai/chat endpoint is unchanged.

const maxConversationBody = 2 << 20

// maxMessageBody is the limit for posting a message. Up to three pictures of
// conversation.MaxImageBytes each travel in it as base64, which is a third
// larger than the bytes.
const maxMessageBody = 6 << 20

type conversationCreateRequest struct {
	Title string `json:"title"`
}

type conversationMessageRequest struct {
	// Content is the user message. When empty and the conversation already ends
	// with a user message (for example after an AI failure), the assistant
	// reply to that message is generated again without adding a new message.
	Content string `json:"content"`
	// Model picks the model that answers: "default" or the id of an added
	// model. When empty, the model that was selected last is used.
	Model string `json:"model"`
	// Refs are paths of Overview documents attached to this message. They are
	// stored with the message and their contents are given to the model. Ignored
	// when Content is empty (a retry uses the references already stored).
	Refs []string `json:"refs"`
	// Files are text files uploaded with this message. They are saved with the
	// conversation and given to the model for this and later messages. Ignored
	// when Content is empty, like Refs.
	Files []conversation.NewFile `json:"files"`
}

func (s *Server) conversationStore(w http.ResponseWriter) (*conversation.Store, bool) {
	if s.opts.Conversations == nil {
		writeError(w, http.StatusServiceUnavailable, "conversation storage is not available")
		return nil, false
	}
	return s.opts.Conversations, true
}

func (s *Server) handleConversationList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	list, err := store.List()
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": list})
}

func (s *Server) handleConversationCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	var req conversationCreateRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxConversationBody)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) { // an empty body is allowed
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	c, err := store.Create(req.Title)
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleConversationGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	c, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleConversationDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	if err := store.Delete(r.PathValue("id")); err != nil {
		s.writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// isClientError reports whether the provider answered with a 4xx status.
func isClientError(err error) bool {
	se, ok := asStatusError(err)
	return ok && se.Status >= 400 && se.Status < 500
}

// handleConversationFile serves a picture that was uploaded to a conversation,
// so the page can show it again. Only pictures are served: the bytes are
// checked, not the name, and the response cannot run anything.
func (s *Server) handleConversationFile(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	fileID := r.PathValue("file")
	if conversation.ImageMIME(fileID) == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	data, err := store.ReadFileBytes(r.PathValue("id"), fileID)
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	mime := http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// historyForModel converts the stored messages to what is sent to a model.
// A request that failed leaves its user message without an answer, so the next
// question follows it directly. Chat templates of some models (Gemma is one)
// expect user and assistant turns to alternate, and providers may answer
// nothing or fail when they do not. Adjacent messages of the same role are
// therefore joined into one. The stored conversation is not changed.
func historyForModel(msgs []conversation.Message) []ai.Message {
	out := make([]ai.Message, 0, len(msgs))
	pendingFrom := trailingUserStart(msgs)
	for i, m := range msgs {
		content := m.Content + imageNotes(m, i >= pendingFrom)
		if n := len(out); n > 0 && out[n-1].Role == m.Role {
			out[n-1].Content += "\n\n" + content
			continue
		}
		out = append(out, ai.Message{Role: m.Role, Content: content})
	}
	return out
}

// handleConversationMessage appends a user message, asks the configured AI for
// a reply using the stored history, and appends that reply.
//
// Failure policy: the user message is saved before the AI is called. If the AI
// request fails, the user message stays, nothing is written for the failure,
// and the client may retry by posting an empty content.
func (s *Server) handleConversationMessage(w http.ResponseWriter, r *http.Request) {
	store, ok := s.conversationStore(w)
	if !ok {
		return
	}
	var req conversationMessageRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxMessageBody)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	ctx := r.Context()
	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		modelID = aimodel.DefaultID
		if s.opts.Models != nil {
			if active, err := s.opts.Models.Active(ctx); err == nil {
				modelID = active
			}
		}
	} else if modelID != aimodel.DefaultID {
		exists := false
		if s.opts.Models != nil {
			exists, _ = s.opts.Models.Exists(ctx, modelID)
		}
		if !exists {
			writeError(w, http.StatusBadRequest, "unknown model")
			return
		}
	}
	if aimodel.IsServerDefault(modelID) && (s.opts.AI == nil || !s.opts.AI.Enabled()) {
		writeError(w, http.StatusServiceUnavailable, "AI is not configured")
		return
	}
	// Selecting a model in a request also remembers it for the next visit.
	if req.Model != "" && s.opts.Models != nil {
		if err := s.opts.Models.SetActive(ctx, modelID); err != nil {
			s.logger.Warn("remember active model", "model", modelID, "error", err)
		}
	}

	id := r.PathValue("id")
	var (
		conv conversation.Conversation
		err  error
	)
	if req.Content == "" {
		conv, err = store.Get(id)
		if err == nil && (len(conv.Messages) == 0 || conv.Messages[len(conv.Messages)-1].Role != conversation.RoleUser) {
			writeError(w, http.StatusBadRequest, "content is required")
			return
		}
	} else {
		refs, rerr := conversation.CleanRefs(req.Refs)
		if rerr != nil {
			s.writeDomainError(w, rerr)
			return
		}
		// Check the documents before anything is stored, so a bad reference
		// leaves no unanswered message behind.
		for _, p := range refs {
			if _, gerr := s.svc.GetNote(ctx, p); gerr != nil {
				if errors.Is(gerr, core.ErrNotFound) || errors.Is(gerr, core.ErrInvalid) {
					writeError(w, http.StatusBadRequest, "document not found: "+p)
				} else {
					s.logger.Warn("conversation reference unreadable", "path", p, "error", gerr)
					writeError(w, http.StatusBadRequest, "document could not be read: "+p)
				}
				return
			}
		}
		files, ferr := conversation.CleanFiles(req.Files)
		if ferr != nil {
			s.writeDomainError(w, ferr)
			return
		}
		conv, err = store.AppendUserWith(id, req.Content, refs, files)
	}
	if err != nil {
		s.writeDomainError(w, err)
		return
	}

	started := time.Now()
	readFile := func(fileID string) (string, error) { return store.ReadFile(id, fileID) }
	readBytes := func(fileID string) ([]byte, error) { return store.ReadFileBytes(id, fileID) }
	items := projectContextItems(conv.Project, contextItems(conv.Messages))
	history := withContext(historyForModel(conv.Messages), buildContext(ctx, s.svc, readFile, items))
	images, missing := replyImages(conv.Messages, readBytes)
	history = withImages(history, images, missing)
	reply, modelName, err := s.chatWithModel(ctx, modelID, history)
	if err != nil {
		s.logger.Warn("conversation ai request failed", "conversation", id, "model", modelName, "error", err)
		switch {
		case ai.IsLimitError(err):
			writeErrorCode(w, http.StatusTooManyRequests, "ai_limit", limitMessage(modelName, err))
		case errors.Is(err, core.ErrNotFound), errors.Is(err, core.ErrInvalid):
			s.writeDomainError(w, err)
		case len(images) > 0 && isClientError(err):
			writeError(w, http.StatusBadGateway, imageRejected(modelName, err))
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	if strings.TrimSpace(reply) == "" {
		writeError(w, http.StatusBadGateway, "AI returned an empty reply")
		return
	}
	conv, err = store.AppendReply(id, reply, modelName, time.Since(started))
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": conv, "reply": reply, "model": modelName})
}
