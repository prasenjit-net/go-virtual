package config

import (
	"errors"
	"fmt"
	"strings"
)

// MCPConfig controls the MCP endpoint at /_mcp, through which LLM agents
// read and change the configuration.
type MCPConfig struct {
	// Enabled mounts /_mcp. Off by default; never mounted in headless mode.
	Enabled bool `yaml:"enabled"`
	// Token is the bearer token every MCP request must send. Required when
	// Enabled.
	Token string `yaml:"token"`
	// ReadOnly registers only the tools that read.
	ReadOnly bool `yaml:"readOnly"`
	// AllowedOrigins lists browser origins let in besides the server's own.
	// Requests without an Origin header (agents, CLIs) are not affected.
	AllowedOrigins []string `yaml:"allowedOrigins"`
	// AllowProxyRequests lets send_test_request forward to a spec's real
	// backend. Off: a request that would be proxied gets 502 instead.
	AllowProxyRequests bool `yaml:"allowProxyRequests"`
}

// Normalize trims the token and the origin list.
func (c *MCPConfig) Normalize() {
	c.Token = strings.TrimSpace(c.Token)
	c.AllowedOrigins = normalizeList(c.AllowedOrigins)
}

// Validate refuses an enabled endpoint without a token, and origins that
// are not plain scheme://host[:port].
func (c MCPConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.Token == "" {
		return errors.New("mcp.enabled needs mcp.token (or GOVIRTUAL_MCP_TOKEN): the MCP endpoint can change all configuration")
	}
	for _, origin := range c.AllowedOrigins {
		if err := checkOrigin(origin); err != nil {
			return fmt.Errorf("mcp.allowedOrigins: %w", err)
		}
	}
	return nil
}
