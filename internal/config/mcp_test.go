package config

import (
	"strings"
	"testing"
)

func TestMCPConfigValidate(t *testing.T) {
	if err := (MCPConfig{}).Validate(); err != nil {
		t.Errorf("disabled: %v", err)
	}
	c := MCPConfig{Enabled: true, Token: "  "}
	c.Normalize()
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "mcp.token") {
		t.Errorf("no token: %v", err)
	}
	c = MCPConfig{Enabled: true, Token: "t", AllowedOrigins: []string{"https://a.example, https://b.example/"}}
	c.Normalize()
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "trailing slash") {
		t.Errorf("bad origin: %v", err)
	}
	c = MCPConfig{Enabled: true, Token: "t", AllowedOrigins: []string{"https://a.example"}}
	if err := c.Validate(); err != nil {
		t.Errorf("valid: %v", err)
	}
}
