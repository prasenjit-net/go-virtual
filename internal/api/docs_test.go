package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestDocsListAdminRoutes fails when docs/admin-api.html has no endpoint
// entry (method badge and path) for a route under /_api. When you add a
// route, document it there.
func TestDocsListAdminRoutes(t *testing.T) {
	b, err := os.ReadFile("../../docs/admin-api.html")
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	entry := regexp.MustCompile(`(?s)class="badge badge-\w+">(\w+)</span>.*?class="path">([^<]+)<`)
	for _, m := range entry.FindAllStringSubmatch(string(b), -1) {
		method := m[1]
		if method == "WS" {
			method = "GET"
		}
		path, _, _ := strings.Cut(m[2], "?")
		documented[method+" "+normalizeRoute(path)] = true
	}

	router := setupTestRouter(t)
	var missing []string
	for _, rt := range router.engine.Routes() {
		if !strings.HasPrefix(rt.Path, "/_api/") {
			continue
		}
		path := normalizeRoute(rt.Path)
		// The page documents each instance route once, under
		// /_api/state-machines/:id, and says it also exists under the spec.
		path = strings.Replace(path, "/_api/specs/:p/state-machines/:p/", "/_api/state-machines/:p/", 1)
		if !documented[rt.Method+" "+path] {
			missing = append(missing, rt.Method+" "+rt.Path)
		}
	}
	if len(missing) > 0 {
		t.Errorf("docs/admin-api.html does not document %d routes:\n  %s", len(missing), strings.Join(missing, "\n  "))
	}
}

// TestDocsSidebarsListEveryPage fails when a page in docs/ is missing from
// another page's sidebar. When you add a page, add it to every sidebar.
func TestDocsSidebarsListEveryPage(t *testing.T) {
	pages, err := filepath.Glob("../../docs/*.html")
	if err != nil {
		t.Fatal(err)
	}
	sidebar := regexp.MustCompile(`(?s)<nav class="sidebar">.*?</nav>`)
	for _, page := range pages {
		b, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		nav := sidebar.FindString(string(b))
		if nav == "" {
			t.Errorf("%s has no sidebar", filepath.Base(page))
			continue
		}
		for _, other := range pages {
			if !strings.Contains(nav, `href="`+filepath.Base(other)+`"`) {
				t.Errorf("the sidebar of %s does not link %s", filepath.Base(page), filepath.Base(other))
			}
		}
	}
}

var routeParam = regexp.MustCompile(`:[A-Za-z]+|\*[A-Za-z]+`)

// normalizeRoute replaces parameter names, so /specs/:specId matches /specs/:id.
func normalizeRoute(p string) string {
	return routeParam.ReplaceAllString(strings.TrimSpace(p), ":p")
}

// TestDocsFaviconMatchesUI fails when docs/favicon.svg, the docs' tab icon
// and logo, is not the admin UI's favicon. When you change one, copy it to
// the other.
func TestDocsFaviconMatchesUI(t *testing.T) {
	docs, err := os.ReadFile("../../docs/favicon.svg")
	if err != nil {
		t.Fatal(err)
	}
	ui, err := os.ReadFile("../../ui/public/favicon.svg")
	if err != nil {
		t.Fatal(err)
	}
	if string(docs) != string(ui) {
		t.Fatal("docs/favicon.svg differs from ui/public/favicon.svg: copy the UI's favicon to docs/")
	}
}

// TestDocsPagesUseThemeAndFavicon fails when a docs page misses the shared
// favicon or theme.js, so it would show no icon or ignore the theme setting.
func TestDocsPagesUseThemeAndFavicon(t *testing.T) {
	pages, err := filepath.Glob("../../docs/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pages {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, want := range []string{`<link rel="icon" type="image/svg+xml" href="favicon.svg">`, `<script src="theme.js"></script>`} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: missing %s", filepath.Base(p), want)
			}
		}
	}
}
