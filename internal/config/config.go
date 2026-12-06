package config

import (
	"os"
	"path/filepath"
	"strconv"
)

// Config holds runtime configuration resolved from environment variables.
type Config struct {
	Addr         string
	DataDir      string
	NotesDir     string
	AssetsDir    string
	DBPath       string
	HistoryDir   string
	TrashDir     string
	ConvDir      string // AI Workspace conversations (Markdown), apart from notes
	MaxUploadMB  int64
	HistoryKeep  int
	LogLevel     string
	LogFormat    string
	LogFile      string
	LogMaxMB     int
	LogBackups   int
	AuthMode     string
	MCPToken     string
	AIBaseURL    string
	AIAPIKey     string
	AIModel      string
	MailHost     string
	MailPort     int
	MailUsername string
	MailPassword string
	MailFrom     string
	MailStartTLS bool
	BaseURL      string
	S3Endpoint   string
	S3Region     string
	S3AccessKey  string
	S3SecretKey  string
	S3Bucket     string
	S3UseSSL     bool
	S3PublicURL  string
	SiteTitle    string
	Render       bool
	// Desktop marks the embedded desktop build. It tightens the defaults
	// (per-user data directory, loopback address, no auth) while remaining
	// overridable through the environment.
	Desktop bool
	// EnableMCP and EnableDAV gate the MCP and WebDAV endpoints. They stay on
	// for self-hosted servers and default off for the desktop build.
	EnableMCP bool
	EnableDAV bool
}

// S3Enabled reports whether an S3-compatible asset backend is configured.
func (c Config) S3Enabled() bool { return c.S3Bucket != "" }

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Load builds a Config from environment variables with sensible defaults.
func Load() Config {
	desktop := env("OVERVIEW_DESKTOP", "") == "true"
	dataDirDefault := "./data"
	addrDefault := ":5230"
	authDefault := "multi"
	mcpDefault := "true"
	davDefault := "true"
	if desktop {
		dataDirDefault = DefaultDataDir()
		addrDefault = "127.0.0.1:5230"
		authDefault = "none"
		mcpDefault = "false"
		davDefault = "false"
	}
	dataDir := env("OVERVIEW_DATA_DIR", dataDirDefault)
	maxUpload, err := strconv.ParseInt(env("OVERVIEW_MAX_UPLOAD_MB", "32"), 10, 64)
	if err != nil || maxUpload <= 0 {
		maxUpload = 32
	}
	historyKeep, err := strconv.Atoi(env("OVERVIEW_HISTORY_KEEP", "50"))
	if err != nil || historyKeep < 0 {
		historyKeep = 50
	}
	logMaxMB, err := strconv.Atoi(env("OVERVIEW_LOG_MAX_MB", "10"))
	if err != nil || logMaxMB <= 0 {
		logMaxMB = 10
	}
	logBackups, err := strconv.Atoi(env("OVERVIEW_LOG_BACKUPS", "3"))
	if err != nil || logBackups < 0 {
		logBackups = 3
	}
	mailPort, err := strconv.Atoi(env("OVERVIEW_MAIL_PORT", "587"))
	if err != nil || mailPort <= 0 {
		mailPort = 587
	}
	return Config{
		Addr:         env("OVERVIEW_ADDR", addrDefault),
		DataDir:      dataDir,
		NotesDir:     filepath.Join(dataDir, "notes"),
		AssetsDir:    filepath.Join(dataDir, "assets"),
		DBPath:       env("OVERVIEW_DB", filepath.Join(dataDir, "overview.db")),
		HistoryDir:   filepath.Join(dataDir, ".history"),
		TrashDir:     filepath.Join(dataDir, ".trash"),
		ConvDir:      filepath.Join(dataDir, "ai", "conversations"),
		MaxUploadMB:  maxUpload,
		HistoryKeep:  historyKeep,
		LogLevel:     env("OVERVIEW_LOG_LEVEL", "info"),
		LogFormat:    env("OVERVIEW_LOG_FORMAT", "json"),
		LogFile:      env("OVERVIEW_LOG_FILE", ""),
		LogMaxMB:     logMaxMB,
		LogBackups:   logBackups,
		AuthMode:     env("OVERVIEW_AUTH", authDefault),
		MCPToken:     env("OVERVIEW_MCP_TOKEN", ""),
		AIBaseURL:    env("OVERVIEW_AI_BASE_URL", ""),
		AIAPIKey:     env("OVERVIEW_AI_API_KEY", ""),
		AIModel:      env("OVERVIEW_AI_MODEL", "gpt-4o-mini"),
		MailHost:     env("OVERVIEW_MAIL_HOST", ""),
		MailPort:     mailPort,
		MailUsername: env("OVERVIEW_MAIL_USERNAME", ""),
		MailPassword: env("OVERVIEW_MAIL_PASSWORD", ""),
		MailFrom:     env("OVERVIEW_MAIL_FROM", ""),
		MailStartTLS: env("OVERVIEW_MAIL_STARTTLS", "true") == "true",
		BaseURL:      env("OVERVIEW_BASE_URL", ""),
		S3Endpoint:   env("OVERVIEW_S3_ENDPOINT", ""),
		S3Region:     env("OVERVIEW_S3_REGION", "us-east-1"),
		S3AccessKey:  env("OVERVIEW_S3_ACCESS_KEY", ""),
		S3SecretKey:  env("OVERVIEW_S3_SECRET_KEY", ""),
		S3Bucket:     env("OVERVIEW_S3_BUCKET", ""),
		S3UseSSL:     env("OVERVIEW_S3_USE_SSL", "true") == "true",
		S3PublicURL:  env("OVERVIEW_S3_PUBLIC_URL", ""),
		SiteTitle:    env("OVERVIEW_SITE_TITLE", "Overview"),
		Render:       env("OVERVIEW_RENDER", "") == "true",
		Desktop:      desktop,
		EnableMCP:    env("OVERVIEW_ENABLE_MCP", mcpDefault) == "true",
		EnableDAV:    env("OVERVIEW_ENABLE_DAV", davDefault) == "true",
	}
}

// EnsureDirs creates the directories Overview depends on if they do not exist.
func (c Config) EnsureDirs() error {
	for _, dir := range []string{c.DataDir, c.NotesDir, c.AssetsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// WithDataDir returns a copy of the config rooted at a different data
// directory, recomputing every derived path. It is used by the CLI so commands
// can target a vault without exporting environment variables.
func (c Config) WithDataDir(dataDir string) Config {
	c.DataDir = dataDir
	c.NotesDir = filepath.Join(dataDir, "notes")
	c.AssetsDir = filepath.Join(dataDir, "assets")
	c.DBPath = filepath.Join(dataDir, "overview.db")
	c.HistoryDir = filepath.Join(dataDir, ".history")
	c.TrashDir = filepath.Join(dataDir, ".trash")
	c.ConvDir = filepath.Join(dataDir, "ai", "conversations")
	return c
}
