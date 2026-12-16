package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"open-ai-gateway/internal/config"
)

func TestMergeProviderModels(t *testing.T) {
	got := mergeProviderModels([]string{" deepseek-v4-flash ", "", "deepseek-v4-pro", "deepseek-v4-flash"}, "deepseek-v4-pro")
	want := []string{"deepseek-v4-flash", "deepseek-v4-pro"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeProviderModels = %#v, want %#v", got, want)
	}
}

func TestAddProviderPersistsDefaultModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"providers":{},"models":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Providers = map[string]config.ProviderConfig{}
	cfg.Models = map[string]config.ModelConfig{}
	api := NewConfigAPI(path, cfg, nil)
	router := chi.NewRouter()
	api.RegisterRoutes(router)

	body := `{"name":"demo","base_url":"https://api.deepseek.com","api_key":"sk-test-key","default_model":"deepseek-v4-flash"}`
	req := httptest.NewRequest(http.MethodPost, "/config/providers", strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	model, ok := cfg.Models["deepseek-v4-flash"]
	if !ok {
		t.Fatal("default model was not added to config models")
	}
	if model.Provider != "demo" || model.UpstreamModel != "deepseek-v4-flash" || !reflect.DeepEqual(model.Capabilities, []string{"chat"}) {
		t.Fatalf("model = %#v", model)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), `"deepseek-v4-flash"`) {
		t.Fatalf("saved config does not contain model: %s", saved)
	}
}
