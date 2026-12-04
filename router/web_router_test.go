package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWebAssetsDirectoryServesHistoricalChunks(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"static/old.js", "assets/old.css", "api/secret.json", "private.txt"} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
		require.NoError(t, os.WriteFile(file, []byte("historical asset"), 0600))
	}
	t.Setenv("WEB_ASSETS_DIR", dir)
	engine := gin.New()
	SetWebRouter(engine, ThemeAssets{DefaultIndexPage: []byte("index page")})
	for _, name := range []string{"/static/old.js", "/assets/old.css"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(method, name, nil))
			require.Equal(t, http.StatusOK, response.Code, name)
			if method == http.MethodGet {
				require.Equal(t, "historical asset", response.Body.String())
			}
		}
	}
	for _, name := range []string{"/api/secret.json", "/private.txt"} {
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, name, nil))
		require.NotContains(t, response.Body.String(), "historical asset")
	}
}

func TestIsWebStaticAssetPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		want bool
	}{
		{name: "default javascript", path: "/static/js/async/3479.js", want: true},
		{name: "default stylesheet", path: "/static/css/index.css", want: true},
		{name: "classic asset", path: "/assets/index-abc123.js", want: true},
		{name: "root public image", path: "/logo.png", want: true},
		{name: "root favicon", path: "/favicon.ico", want: true},
		{name: "root robots", path: "/robots.txt", want: true},
		{name: "public route", path: "/sign-in", want: false},
		{name: "authenticated route", path: "/profile", want: false},
		{name: "nested api-like file", path: "/api/export.csv", want: false},
		{name: "well-known challenge", path: "/.well-known/acme-challenge/token", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isWebStaticAssetPath(tt.path); got != tt.want {
				t.Fatalf("isWebStaticAssetPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}
