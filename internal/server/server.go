// Package server is the HTTP adapter layer. Handlers are intentionally thin:
// they decode input, delegate to the service layer and map domain errors to
// HTTP responses.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Overview-Note/overview/internal/agent"
	"github.com/Overview-Note/overview/internal/aimodel"
	"github.com/Overview-Note/overview/internal/conversation"
	"github.com/Overview-Note/overview/internal/core"
	"github.com/Overview-Note/overview/internal/service"
)

// Options configures a Server.
type Options struct {
	MaxUploadBytes int64
	Static         fs.FS
	Version        string
	Logger         *slog.Logger
	Auth           *service.AuthService
	Tokens         *service.TokenService
	DAV            http.Handler
	MCP            http.Handler
	AI             *service.AIService
	Agent          *agent.Agent
	Conversations  *conversation.Store // nil disables /ai/conversations
	Models         *aimodel.Registry   // nil disables /ai/models
	Mail           *service.MailService
	Site           *service.SiteService
	Storage        *service.StorageService
	// BaseURL is the externally reachable origin used to build links in
	// outbound email. When empty it is derived from each request.
	BaseURL string
	// Render runs the server as a public documentation site: no auth, the
	// note tree is exposed read-only and the SPA renders notes directly.
	Render    bool
	SiteTitle string
	// LocalOnly enables the loopback host and same-origin guards used by the
	// desktop build.
	LocalOnly bool
	// DesktopHooks supplies desktop-shell state to the settings endpoint. It is
	// nil for a headless server, which hides the desktop endpoints.
	DesktopHooks DesktopHooks
	// SyncHooks supplies vault-sync state and control to the desktop sync
	// endpoints. It is nil for a headless server, which hides them.
	SyncHooks SyncHooks
	// UpdateCheck overrides the release lookup used by the desktop update
	// endpoint. When nil, update.CheckLatest is used.
	UpdateCheck UpdateChecker
}

// Server routes HTTP requests to the application service.
type Server struct {
	svc          *service.Service
	opts         Options
	logger       *slog.Logger
	mux          *http.ServeMux
	static       *staticHandler
	ipLimiter    *rateLimiter
	emailLimiter *rateLimiter
	agentLimiter *rateLimiter
}

// New constructs a Server.
func New(svc *service.Service, opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Auth == nil {
		opts.Auth = service.NewAuth(nil, "none")
	}
	if opts.Render {
		// A documentation site is fully public and read-only.
		opts.Auth = service.NewAuth(nil, "none")
	}
	s := &Server{
		svc:          svc,
		opts:         opts,
		logger:       opts.Logger,
		mux:          http.NewServeMux(),
		ipLimiter:    newRateLimiter(10, 15*time.Minute, 4096),
		emailLimiter: newRateLimiter(3, time.Hour, 4096),
		agentLimiter: newRateLimiter(20, 5*time.Minute, 4096),
	}
	s.routes()
	return s
}

// publicBaseURL returns the origin to use in outbound email links. An explicit
// BaseURL wins; otherwise the scheme and host are derived from the request,
// honouring a reverse proxy's X-Forwarded-Proto.
func (s *Server) publicBaseURL(r *http.Request) string {
	if base := strings.TrimRight(s.opts.BaseURL, "/"); base != "" {
		return base
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = strings.TrimSpace(strings.Split(proto, ",")[0])
	}
	return scheme + "://" + r.Host
}

// Handler returns the composed handler (middleware + routes).
func (s *Server) Handler() http.Handler {
	h := s.authMiddleware(s.mux)
	if s.opts.LocalOnly {
		h = localGuard(h)
	}
	h = s.desktopGuard(h)
	return requestID(recoverer(s.logger)(requestLogger(s.logger)(s.renderGuard(h))))
}

// renderGuard rejects state-changing API requests when running as a docs site.
func (s *Server) renderGuard(next http.Handler) http.Handler {
	if !s.opts.Render {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && !renderAllowed(r.URL.Path) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusMethodNotAllowed, "read-only site")
				return
			}
			next.ServeHTTP(w, r)
		}
	})
}

// renderAllowed whitelists the API paths reachable in render mode. Everything
// else under /api/ is hidden so private endpoints (history, trash, orphan
// assets, search, settings) cannot leak notes on a public docs site.
func renderAllowed(p string) bool {
	switch p {
	case "/api/v1/health",
		"/api/v1/auth/state",
		"/api/v1/tree",
		"/api/v1/note",
		"/api/v1/public/notes",
		"/api/v1/public/note",
		"/api/v1/openapi.json",
		"/api/docs":
		return true
	}
	// Attachment maintenance endpoints are never exposed.
	if strings.HasPrefix(p, "/api/v1/assets/orphans") {
		return false
	}
	// Attachments are needed so images in public notes render.
	if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/api/v1/assets/") {
		return true
	}
	return false
}

func (s *Server) routes() {
	const base = "/api/v1"

	// Authentication.
	s.mux.HandleFunc("GET "+base+"/auth/state", s.handleAuthState)
	s.mux.HandleFunc("POST "+base+"/auth/setup", s.handleSetup)
	s.mux.HandleFunc("POST "+base+"/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST "+base+"/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET "+base+"/auth/me", s.handleMe)
	s.mux.HandleFunc("POST "+base+"/auth/password", s.handleChangePassword)
	s.mux.HandleFunc("GET "+base+"/auth/users", s.handleListUsers)
	s.mux.HandleFunc("POST "+base+"/auth/users", s.handleCreateUser)
	s.mux.HandleFunc("DELETE "+base+"/auth/users/{id}", s.handleDeleteUser)
	s.mux.HandleFunc("POST "+base+"/auth/users/invite", s.handleInviteUser)
	s.mux.HandleFunc("POST "+base+"/auth/users/{id}/resend-invite", s.handleResendInvite)
	s.mux.HandleFunc("PUT "+base+"/auth/users/{id}/email", s.handleSetUserEmail)
	s.mux.HandleFunc("POST "+base+"/auth/users/{id}/send-verification", s.handleSendVerification)

	// Email account flows (public).
	s.mux.HandleFunc("POST "+base+"/auth/password/request", s.handlePasswordRequest)
	s.mux.HandleFunc("POST "+base+"/auth/password/reset", s.handlePasswordReset)
	s.mux.HandleFunc("POST "+base+"/auth/accept-invite", s.handleAcceptInvite)
	s.mux.HandleFunc("POST "+base+"/auth/verify-email", s.handleVerifyEmail)
	s.mux.HandleFunc("POST "+base+"/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST "+base+"/auth/verify/resend", s.handleResendVerification)
	s.mux.HandleFunc("GET "+base+"/auth/tokens", s.handleListTokens)
	s.mux.HandleFunc("POST "+base+"/auth/tokens", s.handleCreateToken)
	s.mux.HandleFunc("DELETE "+base+"/auth/tokens/{id}", s.handleDeleteToken)

	s.mux.HandleFunc("GET "+base+"/health", s.handleHealth)
	s.mux.HandleFunc("GET "+base+"/tree", s.handleTree)
	s.mux.HandleFunc("GET "+base+"/note", s.handleGetNote)
	s.mux.HandleFunc("PUT "+base+"/note", s.handleSaveNote)
	s.mux.HandleFunc("DELETE "+base+"/note", s.handleDelete)
	s.mux.HandleFunc("POST "+base+"/folder", s.handleCreateFolder)
	s.mux.HandleFunc("POST "+base+"/rename", s.handleRename)
	s.mux.HandleFunc("GET "+base+"/search", s.handleSearch)
	s.mux.HandleFunc("GET "+base+"/links", s.handleLinks)
	s.mux.HandleFunc("GET "+base+"/resolve", s.handleResolve)
	s.mux.HandleFunc("POST "+base+"/assets", s.handleUploadAsset)
	s.mux.HandleFunc("GET "+base+"/assets/{path...}", s.handleAsset)
	s.mux.HandleFunc("PUT "+base+"/assets/{path...}", s.handleRestoreAsset)
	s.mux.HandleFunc("POST "+base+"/capture/preview", s.handleCapturePreview)
	s.mux.HandleFunc("POST "+base+"/reindex", s.handleReindex)

	// Desktop/server synchronization.
	s.mux.HandleFunc("GET "+base+"/sync/manifest", s.handleSyncManifest)
	s.mux.HandleFunc("GET "+base+"/sync/changes", s.handleSyncChanges)
	s.mux.HandleFunc("GET "+base+"/sync/events", s.handleSyncEvents)

	// API documentation (public).
	s.mux.HandleFunc("GET /api/v1/openapi.json", s.handleOpenAPI)
	s.mux.HandleFunc("GET /api/docs", s.handleAPIDocs)

	// SEO: crawler directives and (render-mode) sitemap.
	s.mux.HandleFunc("GET /robots.txt", s.handleRobots)
	s.mux.HandleFunc("GET /sitemap.xml", s.handleSitemap)

	// Asset maintenance.
	s.mux.HandleFunc("GET "+base+"/assets/orphans", s.handleOrphanAssets)
	s.mux.HandleFunc("POST "+base+"/assets/orphans/purge", s.handlePurgeOrphans)

	// Portable archive export / import.
	s.mux.HandleFunc("GET "+base+"/export", s.handleExport)
	s.mux.HandleFunc("POST "+base+"/import", s.handleImport)

	// Version history.
	s.mux.HandleFunc("GET "+base+"/history", s.handleHistoryList)
	s.mux.HandleFunc("GET "+base+"/history/revision", s.handleHistoryGet)
	s.mux.HandleFunc("POST "+base+"/history/restore", s.handleHistoryRestore)

	// Trash.
	s.mux.HandleFunc("GET "+base+"/trash", s.handleTrashList)
	s.mux.HandleFunc("POST "+base+"/trash/restore", s.handleTrashRestore)
	s.mux.HandleFunc("DELETE "+base+"/trash", s.handleTrashPurge)

	// AI assistance (available only when configured).
	s.mux.HandleFunc("GET "+base+"/ai/status", s.handleAIStatus)
	s.mux.HandleFunc("POST "+base+"/ai/chat", s.handleAIChat)
	s.mux.HandleFunc("POST "+base+"/ai/agent", s.handleAgent)
	s.mux.HandleFunc("POST "+base+"/ai/agent/confirm", s.handleAgentConfirm)
	s.mux.HandleFunc("POST "+base+"/ai/agent/stop", s.handleAgentStop)

	// AI Workspace model selection.
	s.mux.HandleFunc("GET "+base+"/ai/models", s.handleAIModelList)
	s.mux.HandleFunc("GET "+base+"/ai/models/discover", s.handleAIModelDiscover)
	s.mux.HandleFunc("POST "+base+"/ai/models", s.handleAIModelAdd)
	s.mux.HandleFunc("PUT "+base+"/ai/models/active", s.handleAIModelActive)
	s.mux.HandleFunc("DELETE "+base+"/ai/models/{id}", s.handleAIModelDelete)

	// AI Workspace conversations (Markdown-backed persistence).
	s.mux.HandleFunc("GET "+base+"/ai/conversations", s.handleConversationList)
	s.mux.HandleFunc("POST "+base+"/ai/conversations", s.handleConversationCreate)
	s.mux.HandleFunc("GET "+base+"/ai/conversations/{id}", s.handleConversationGet)
	s.mux.HandleFunc("DELETE "+base+"/ai/conversations/{id}", s.handleConversationDelete)
	s.mux.HandleFunc("POST "+base+"/ai/conversations/{id}/messages", s.handleConversationMessage)
	s.mux.HandleFunc("GET "+base+"/ai/conversations/{id}/files/{file}", s.handleConversationFile)
	s.mux.HandleFunc("PATCH "+base+"/ai/conversations/{id}", s.handleConversationPatch)
	s.mux.HandleFunc("POST "+base+"/ai/conversations/{id}/save", s.handleConversationSave)
	s.mux.HandleFunc("GET "+base+"/ai/projects", s.handleProjectList)
	s.mux.HandleFunc("POST "+base+"/ai/projects", s.handleProjectCreate)
	s.mux.HandleFunc("POST "+base+"/ai/projects/draft", s.handleProjectDraft)
	s.mux.HandleFunc("GET "+base+"/settings/ai", s.handleGetAISettings)
	s.mux.HandleFunc("PUT "+base+"/settings/ai", s.handleSaveAISettings)

	// Mail / SMTP configuration (reserved for email-based user management).
	s.mux.HandleFunc("GET "+base+"/settings/mail", s.handleGetMailSettings)
	s.mux.HandleFunc("PUT "+base+"/settings/mail", s.handleSaveMailSettings)

	// Public site configuration (login page presentation).
	s.mux.HandleFunc("GET "+base+"/settings/site", s.handleGetSiteSettings)
	s.mux.HandleFunc("PUT "+base+"/settings/site", s.handleSaveSiteSettings)

	// Asset backend (local filesystem or S3-compatible object storage).
	s.mux.HandleFunc("GET "+base+"/settings/storage", s.handleGetStorageSettings)
	s.mux.HandleFunc("PUT "+base+"/settings/storage", s.handleSaveStorageSettings)
	s.mux.HandleFunc("POST "+base+"/settings/storage/test", s.handleTestStorage)

	// Desktop shell (available only when running under LocalOnly).
	s.mux.HandleFunc("GET "+base+"/desktop/settings", s.handleDesktopSettingsGet)
	s.mux.HandleFunc("PUT "+base+"/desktop/settings", s.handleDesktopSettingsPut)
	s.mux.HandleFunc("PUT "+base+"/desktop/vault", s.handleDesktopVaultPut)
	s.mux.HandleFunc("POST "+base+"/desktop/restart", s.handleDesktopRestart)
	s.mux.HandleFunc("POST "+base+"/desktop/open-folder", s.handleDesktopOpenFolder)
	s.mux.HandleFunc("GET "+base+"/desktop/update", s.handleDesktopUpdate)

	// Desktop vault synchronization (available only when running under
	// LocalOnly with a sync engine attached).
	s.mux.HandleFunc("GET "+base+"/desktop/sync", s.handleSyncGet)
	s.mux.HandleFunc("PUT "+base+"/desktop/sync", s.handleSyncPut)
	s.mux.HandleFunc("POST "+base+"/desktop/sync/run", s.handleSyncRun)
	s.mux.HandleFunc("GET "+base+"/desktop/sync/conflicts", s.handleSyncConflicts)
	s.mux.HandleFunc("POST "+base+"/desktop/sync/conflicts/resolve", s.handleSyncResolve)

	// Public (anonymous) read-only access to shared notes.
	s.mux.HandleFunc("GET "+base+"/public/notes", s.handlePublicNotes)
	s.mux.HandleFunc("GET "+base+"/public/note", s.handlePublicNote)

	// Vault-relative asset URLs (portable across tools / exports).
	s.mux.HandleFunc("GET /assets/{path...}", s.handleAsset)

	if s.opts.DAV != nil {
		s.mux.Handle("/dav/", s.opts.DAV)
		s.mux.Handle("/dav", s.opts.DAV)
	}
	if s.opts.MCP != nil {
		s.mux.Handle("/mcp", s.opts.MCP)
	}

	s.mountStatic()
}

func (s *Server) mountStatic() {
	if s.opts.Static == nil {
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
			writeNotFoundPage(w)
		})
		return
	}
	static := newStaticHandler(s.opts.Static)
	s.static = static
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		static.serve(w, r)
	})
}

// ---------------------------------------------------------------------------
// middleware
// ---------------------------------------------------------------------------

type ctxKey int

const ctxRequestID ctxKey = iota

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = time.Now().UTC().Format("20060102150405.000000")
		}
		w.Header().Set("X-Request-Id", id)
		ctx := context.WithValue(r.Context(), ctxRequestID, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying connection so an SSE
// handler can clear the server's write deadline.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Flush forwards to the underlying writer for streamed responses.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			logger.Info("request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rec.status,
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", r.Context().Value(ctxRequestID),
			)
		})
	}
}

func recoverer(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic recovered", "error", rec, "path", r.URL.Path)
					writeError(w, http.StatusInternalServerError, "internal server error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------------------
// authentication
// ---------------------------------------------------------------------------

const sessionCookie = "overview_session"

type userCtxKey int

const ctxUser userCtxKey = iota

func withUser(ctx context.Context, u core.User) context.Context {
	return context.WithValue(ctx, ctxUser, u)
}

func userFromContext(ctx context.Context) (core.User, bool) {
	u, ok := ctx.Value(ctxUser).(core.User)
	return u, ok
}

// ownerUser is the implicit administrator injected on every request when
// authentication is disabled. Single-user installs (desktop, local) behave as
// the owner so admin-gated handlers remain reachable without a session.
var ownerUser = core.User{ID: "owner", Username: "owner", Role: core.RoleAdmin}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.opts.Auth.Required() {
			next.ServeHTTP(w, r.WithContext(withUser(r.Context(), ownerUser)))
			return
		}
		p := r.URL.Path
		if isPublicPath(p) {
			next.ServeHTTP(w, r)
			return
		}
		if !requiresAuth(r.Method, p, s.opts.Static) {
			next.ServeHTTP(w, r) // SPA shell and bundled assets are public
			return
		}
		user, err := s.opts.Auth.Authenticate(r.Context(), s.sessionToken(r))
		if err != nil && s.opts.Tokens != nil {
			// Long-lived API tokens authenticate as an administrator.
			if tok, terr := s.opts.Tokens.Verify(r.Context(), s.sessionToken(r)); terr == nil {
				user = core.User{ID: "token:" + tok.ID, Username: tok.Name, Role: core.RoleAdmin}
				err = nil
			}
		}
		if err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(withUser(r.Context(), user)))
	})
}

func isPublicPath(p string) bool {
	switch p {
	case "/api/v1/health",
		"/api/v1/auth/state",
		"/api/v1/auth/setup",
		"/api/v1/auth/login",
		"/api/v1/auth/password/request",
		"/api/v1/auth/password/reset",
		"/api/v1/auth/accept-invite",
		"/api/v1/auth/verify-email",
		"/api/v1/auth/register",
		"/api/v1/auth/verify/resend",
		"/api/v1/public/notes",
		"/api/v1/public/note":
		return true
	default:
		return false
	}
}

// requiresAuth reports whether a request path must be authenticated. API and
// uploaded attachment paths do; the SPA shell and embedded static assets do
// not, and the WebDAV handler performs its own Basic auth.
//
// Anonymous GET/HEAD of /assets/... is intentionally allowed: public notes are
// rendered with their attachments rewritten to /assets/... and must load for
// readers who have no session. Asset names carry a random ULID prefix and are
// not enumerable, so this read-only relaxation is an accepted trade-off.
// Uploads (POST /api/v1/assets), asset maintenance (orphans/purge) and
// /api/v1/assets/{path} all remain authenticated.
func requiresAuth(method, p string, static fs.FS) bool {
	switch {
	case strings.HasPrefix(p, "/dav"):
		return false
	case p == "/mcp":
		return false // MCP performs its own bearer-token auth
	case p == "/api/v1/openapi.json", p == "/api/docs":
		return false
	case strings.HasPrefix(p, "/api/v1/"):
		return true
	case strings.HasPrefix(p, "/assets/"):
		if method == http.MethodGet || method == http.MethodHead {
			return false
		}
		// A real static file wins over the attachment route.
		if static != nil {
			if _, err := fs.Stat(static, strings.TrimPrefix(p, "/")); err == nil {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (s *Server) sessionToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		return c.Value
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

// ---------------------------------------------------------------------------
// responses
// ---------------------------------------------------------------------------

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("encode response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]apiError{"error": {Code: statusCode(status), Message: msg}})
}

func statusCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "too_large"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusNotImplemented:
		return "not_supported"
	case http.StatusBadGateway:
		return "bad_gateway"
	case http.StatusServiceUnavailable:
		return "unavailable"
	default:
		return "internal"
	}
}

// writeDomainError maps domain sentinel errors to HTTP status codes.
func (s *Server) writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, core.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, core.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, core.ErrNotSupported):
		writeError(w, http.StatusNotImplemented, err.Error())
	case errors.Is(err, core.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, core.ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrEmailNotVerified):
		writeJSON(w, http.StatusForbidden, map[string]apiError{
			"error": {Code: "email_not_verified", Message: err.Error()},
		})
	case errors.Is(err, service.ErrMailDisabled), errors.Is(err, service.ErrMailDelivery):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		s.logger.Error("internal error", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}
