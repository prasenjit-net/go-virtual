package config

import (
	"fmt"
	"net/url"
	"strings"
)

// CORSConfig says which browser pages may call go-virtual from another
// origin.
type CORSConfig struct {
	// Admin covers the admin API (/_api).
	Admin AdminCORSConfig `yaml:"admin"`
	// Mock covers mock and proxy traffic: every path that is not go-virtual's
	// own (/_api, /_ui, /_docs, /_health, /_prometheus).
	Mock MockCORSConfig `yaml:"mock"`
}

// AdminCORSConfig: the admin API answers only the page it is served from.
// Cross-origin writes are refused with 403 and responses carry no CORS
// headers, so other sites can neither change nor read the configuration.
type AdminCORSConfig struct {
	// AllowedOrigins are further browser origins, such as
	// "https://ui.example.com", that may call the admin API: a UI hosted
	// somewhere else. Each is scheme://host[:port], with no path.
	AllowedOrigins []string `yaml:"allowedOrigins"`
}

// MockCORSConfig sets the CORS headers sent on mock and proxy traffic.
type MockCORSConfig struct {
	// Enabled sends CORS headers and answers preflights. Defaults to true.
	Enabled bool `yaml:"enabled"`
	// AllowedOrigins lists the origins allowed; "*" allows any. Defaults to
	// ["*"].
	AllowedOrigins []string `yaml:"allowedOrigins"`
	// AllowedMethods answers a preflight's Access-Control-Request-Method.
	AllowedMethods []string `yaml:"allowedMethods"`
	// AllowedHeaders answers a preflight's Access-Control-Request-Headers.
	// Empty allows whatever the preflight asks for.
	AllowedHeaders []string `yaml:"allowedHeaders"`
	// ExposedHeaders are the response headers page scripts may read. "*"
	// means all, except when AllowCredentials is on (browsers then read it
	// as a header named "*").
	ExposedHeaders []string `yaml:"exposedHeaders"`
	// AllowCredentials lets pages send cookies and HTTP authentication. The
	// allowed origin is then echoed back instead of "*".
	AllowCredentials bool `yaml:"allowCredentials"`
	// MaxAgeSeconds is how long a browser may cache a preflight answer.
	MaxAgeSeconds int `yaml:"maxAgeSeconds"`
}

// Defaults for mock CORS: any origin, any request header, all response
// headers readable.
var (
	DefaultMockCORSAllowedOrigins = []string{"*"}
	DefaultMockCORSAllowedMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}
	DefaultMockCORSExposedHeaders = []string{"*"}
)

// DefaultMockCORSMaxAgeSeconds is the default preflight cache time.
const DefaultMockCORSMaxAgeSeconds = 86400

// DefaultCORS returns the default CORS configuration.
func DefaultCORS() CORSConfig {
	return CORSConfig{
		Mock: MockCORSConfig{
			Enabled:        true,
			AllowedOrigins: append([]string(nil), DefaultMockCORSAllowedOrigins...),
			AllowedMethods: append([]string(nil), DefaultMockCORSAllowedMethods...),
			ExposedHeaders: append([]string(nil), DefaultMockCORSExposedHeaders...),
			MaxAgeSeconds:  DefaultMockCORSMaxAgeSeconds,
		},
	}
}

// Normalize trims the lists, splits comma-separated entries (as environment
// variables give them) and drops empty ones.
func (c *CORSConfig) Normalize() {
	c.Admin.AllowedOrigins = normalizeList(c.Admin.AllowedOrigins)
	c.Mock.AllowedOrigins = normalizeList(c.Mock.AllowedOrigins)
	c.Mock.AllowedMethods = normalizeList(c.Mock.AllowedMethods)
	for i, m := range c.Mock.AllowedMethods {
		c.Mock.AllowedMethods[i] = strings.ToUpper(m)
	}
	c.Mock.AllowedHeaders = normalizeList(c.Mock.AllowedHeaders)
	c.Mock.ExposedHeaders = normalizeList(c.Mock.ExposedHeaders)
	if c.Mock.MaxAgeSeconds < 0 {
		c.Mock.MaxAgeSeconds = 0
	}
}

// Validate checks that every origin is "*" (mock only) or
// scheme://host[:port].
func (c *CORSConfig) Validate() error {
	for _, o := range c.Admin.AllowedOrigins {
		if err := checkOrigin(o); err != nil {
			return fmt.Errorf("cors.admin.allowedOrigins: %w", err)
		}
	}
	for _, o := range c.Mock.AllowedOrigins {
		if o == "*" {
			continue
		}
		if err := checkOrigin(o); err != nil {
			return fmt.Errorf("cors.mock.allowedOrigins: %w", err)
		}
	}
	return nil
}

func checkOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q is not an origin: want scheme://host[:port], such as https://ui.example.com", origin)
	}
	if u.Path == "/" {
		return fmt.Errorf("%q is not an origin: leave out the trailing slash", origin)
	}
	return nil
}

func normalizeList(in []string) []string {
	var out []string
	for _, item := range in {
		for _, part := range strings.Split(item, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
