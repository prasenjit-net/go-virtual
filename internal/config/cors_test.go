package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultCORS(t *testing.T) {
	c := Default().CORS
	if len(c.Admin.AllowedOrigins) != 0 {
		t.Errorf("admin origins = %v, want none", c.Admin.AllowedOrigins)
	}
	m := c.Mock
	if !m.Enabled || !slices.Equal(m.AllowedOrigins, []string{"*"}) || !slices.Equal(m.ExposedHeaders, []string{"*"}) ||
		len(m.AllowedHeaders) != 0 || m.AllowCredentials || m.MaxAgeSeconds != 86400 || !slices.Contains(m.AllowedMethods, "PATCH") {
		t.Errorf("mock defaults = %+v", m)
	}
	// The defaults are copies: changing one config leaves the next alone.
	m.AllowedOrigins[0] = "https://changed.example"
	if DefaultCORS().Mock.AllowedOrigins[0] != "*" {
		t.Error("DefaultCORS shares its slices")
	}
}

func TestCORSNormalize(t *testing.T) {
	c := CORSConfig{
		Admin: AdminCORSConfig{AllowedOrigins: []string{" https://a.example, https://b.example ", ""}},
		Mock:  MockCORSConfig{AllowedMethods: []string{"get,post"}, ExposedHeaders: []string{"X-A,", " X-B"}, MaxAgeSeconds: -1},
	}
	c.Normalize()
	if !slices.Equal(c.Admin.AllowedOrigins, []string{"https://a.example", "https://b.example"}) ||
		!slices.Equal(c.Mock.AllowedMethods, []string{"GET", "POST"}) ||
		!slices.Equal(c.Mock.ExposedHeaders, []string{"X-A", "X-B"}) || c.Mock.MaxAgeSeconds != 0 {
		t.Errorf("normalized = %+v", c)
	}
}

func TestCORSValidate(t *testing.T) {
	for _, tc := range []struct {
		admin, mock []string
		wantErr     string
	}{
		{admin: []string{"https://ui.example.com", "http://localhost:5173"}, mock: []string{"*", "https://app.example"}},
		{admin: []string{"*"}, wantErr: "cors.admin.allowedOrigins"},
		{admin: []string{"ui.example.com"}, wantErr: "not an origin"},
		{admin: []string{"https://ui.example.com/"}, wantErr: "trailing slash"},
		{admin: []string{"https://ui.example.com/app"}, wantErr: "not an origin"},
		{mock: []string{"app.example"}, wantErr: "cors.mock.allowedOrigins"},
	} {
		c := CORSConfig{Admin: AdminCORSConfig{AllowedOrigins: tc.admin}, Mock: MockCORSConfig{AllowedOrigins: tc.mock}}
		err := c.Validate()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%v %v: %v", tc.admin, tc.mock, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%v %v: err %v, want %q", tc.admin, tc.mock, err, tc.wantErr)
		}
	}
}

func TestLoadCORS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "cors:\n  admin:\n    allowedOrigins: [\"https://ui.example.com\"]\n  mock:\n    allowedOrigins: [\"https://app.example.com\"]\n    allowCredentials: true\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m := cfg.CORS.Mock
	if !slices.Equal(cfg.CORS.Admin.AllowedOrigins, []string{"https://ui.example.com"}) ||
		!slices.Equal(m.AllowedOrigins, []string{"https://app.example.com"}) || !m.AllowCredentials ||
		!m.Enabled || m.MaxAgeSeconds != 86400 {
		t.Errorf("loaded = %+v", cfg.CORS)
	}

	if err := os.WriteFile(path, []byte("cors:\n  admin:\n    allowedOrigins: [\"ui.example.com\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("an invalid origin should fail Load")
	}
}
