package main

import (
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/viper"

	govirtual "github.com/prasenjit/go-virtual"
	"github.com/prasenjit/go-virtual/internal/ai"
	"github.com/prasenjit/go-virtual/internal/api"
	"github.com/prasenjit/go-virtual/internal/config"
	mcpserver "github.com/prasenjit/go-virtual/internal/mcp"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

func loadAIConfig() ai.Config {
	return ai.Config{
		Provider:  strings.TrimSpace(viper.GetString("ai.provider")),
		HTTPProxy: strings.TrimSpace(viper.GetString("ai.httpProxy")),
		OpenAI: ai.ProviderConfig{
			APIKey:  firstNonEmpty(viper.GetString("ai.openai.apiKey"), viper.GetString("ai.openaiApiKey")),
			Model:   firstNonEmpty(viper.GetString("ai.openai.model"), viper.GetString("ai.openaiModel")),
			BaseURL: firstNonEmpty(viper.GetString("ai.openai.baseUrl"), viper.GetString("ai.openaiBaseUrl")),
		},
		Claude: ai.ClaudeProviderConfig{
			APIKey:     strings.TrimSpace(viper.GetString("ai.claude.apiKey")),
			Model:      strings.TrimSpace(viper.GetString("ai.claude.model")),
			BaseURL:    strings.TrimSpace(viper.GetString("ai.claude.baseUrl")),
			APIVersion: strings.TrimSpace(viper.GetString("ai.claude.apiVersion")),
		},
		Copilot: ai.CopilotProviderConfig{
			OAuthToken:          strings.TrimSpace(viper.GetString("ai.copilot.oauthToken")),
			Model:               strings.TrimSpace(viper.GetString("ai.copilot.model")),
			BaseURL:             strings.TrimSpace(viper.GetString("ai.copilot.baseUrl")),
			EditorVersion:       strings.TrimSpace(viper.GetString("ai.copilot.editorVersion")),
			EditorPluginVersion: strings.TrimSpace(viper.GetString("ai.copilot.editorPluginVersion")),
			IntegrationID:       strings.TrimSpace(viper.GetString("ai.copilot.integrationId")),
			OpenAIIntent:        strings.TrimSpace(viper.GetString("ai.copilot.openaiIntent")),
		},
	}
}

func loadSessionConfig() config.SessionConfig {
	cfg := config.SessionConfig{
		StoreType:         strings.TrimSpace(viper.GetString("session.storeType")),
		HeaderName:        viper.GetString("session.headerName"),
		InactivityTimeout: viper.GetDuration("session.inactivityTimeout"),
		MaxSessions:       viper.GetInt("session.maxSessions"),
		Redis: config.RedisSessionConfig{
			Addr:      strings.TrimSpace(viper.GetString("session.redis.addr")),
			Username:  strings.TrimSpace(viper.GetString("session.redis.username")),
			Password:  strings.TrimSpace(viper.GetString("session.redis.password")),
			DB:        viper.GetInt("session.redis.db"),
			KeyPrefix: strings.TrimSpace(viper.GetString("session.redis.keyPrefix")),
		},
	}
	cfg.Normalize()
	return cfg
}

// loadCORSConfig reads the cors section. A list may also be given as one
// comma-separated string, as environment variables give it.
func loadCORSConfig() (config.CORSConfig, error) {
	cfg := config.CORSConfig{
		Admin: config.AdminCORSConfig{
			AllowedOrigins: viper.GetStringSlice("cors.admin.allowedOrigins"),
		},
		Mock: config.MockCORSConfig{
			Enabled:          viper.GetBool("cors.mock.enabled"),
			AllowedOrigins:   viper.GetStringSlice("cors.mock.allowedOrigins"),
			AllowedMethods:   viper.GetStringSlice("cors.mock.allowedMethods"),
			AllowedHeaders:   viper.GetStringSlice("cors.mock.allowedHeaders"),
			ExposedHeaders:   viper.GetStringSlice("cors.mock.exposedHeaders"),
			AllowCredentials: viper.GetBool("cors.mock.allowCredentials"),
			MaxAgeSeconds:    viper.GetInt("cors.mock.maxAgeSeconds"),
		},
	}
	cfg.Normalize()
	return cfg, cfg.Validate()
}

func loadMCPConfig() (config.MCPConfig, error) {
	cfg := config.MCPConfig{
		Enabled:            viper.GetBool("mcp.enabled"),
		Token:              viper.GetString("mcp.token"),
		ReadOnly:           viper.GetBool("mcp.readOnly"),
		AllowedOrigins:     viper.GetStringSlice("mcp.allowedOrigins"),
		AllowProxyRequests: viper.GetBool("mcp.allowProxyRequests"),
	}
	cfg.Normalize()
	return cfg, cfg.Validate()
}

// newMCPHandler builds the MCP server on the router's configuration facade.
// Its guides come from the docs the server serves at /_docs.
func newMCPHandler(router *api.Router, tracingService *tracing.Service, cfg config.MCPConfig, devMode bool) http.Handler {
	var docs fs.FS
	if devMode {
		docs = os.DirFS("./docs")
	} else if sub, err := fs.Sub(govirtual.EmbeddedDocs, "docs"); err == nil {
		docs = sub
	}
	srv := mcpserver.NewServer(mcpserver.Options{
		Admin:              router.Admin(),
		Tracing:            tracingService,
		Docs:               docs,
		ReadOnly:           cfg.ReadOnly,
		AllowProxyRequests: cfg.AllowProxyRequests,
	})
	return mcpserver.Handler(srv, mcpserver.HTTPOptions{Token: cfg.Token, AllowedOrigins: cfg.AllowedOrigins})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
