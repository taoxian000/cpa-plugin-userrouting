package userrouting

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

func TestRegisterModelsPreservesSourceMetadata(t *testing.T) {
	runtime := modelRegistrationRuntime(t, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body := `{"data":[]}`
		switch req.Header.Get("Authorization") {
		case "Bearer key-a":
			if req.Header.Get("Anthropic-Version") == "" {
				body = `{"data":[{"id":"a/gpt-6-sol","owned_by":"openai","type":"codex","created":1700000000,"display_name":"GPT-6 Sol","version":"6","description":"Source description","context_length":272000,"supported_parameters":["reasoning_effort"]}]}`
			} else {
				body = `{"data":[{"id":"claude-fable-5-dd-los-6-tpg/a","display_name":"Claude view of Sol","max_input_tokens":200000,"max_tokens":32000},{"id":"a/claude-sonnet","display_name":"Claude Sonnet","created_at":"2023-11-14T22:13:20Z","max_input_tokens":180000,"max_tokens":16000}]}`
			}
		case "Bearer key-b":
			body = `{"data":[{"id":"b/gpt-6-sol","display_name":"Other account","context_length":128000}]}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	runtime.catalog.url = server.URL

	response, err := runtime.RegisterModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []pluginapi.ModelInfo{
		{ID: "claude-sonnet", Name: "claude-sonnet", Object: "model", OwnedBy: modelRegistrationProvider, DisplayName: "Claude Sonnet", Created: 1700000000, ContextLength: 180000, MaxCompletionTokens: 16000},
		{ID: "gpt-6-sol", Name: "gpt-6-sol", Object: "model", OwnedBy: "openai", Type: "codex", DisplayName: "GPT-6 Sol", Created: 1700000000, Version: "6", Description: "Source description", ContextLength: 272000, MaxCompletionTokens: 32000, SupportedParameters: []string{"reasoning_effort"}},
	}
	if !reflect.DeepEqual(response.Models, want) {
		t.Fatalf("registered models = %#v, want %#v", response.Models, want)
	}
}

func TestRegisterModelsDeduplicatesAndIncludesDefaultPrefix(t *testing.T) {
	runtime := modelRegistrationRuntime(t, map[string]struct {
		status int
		models []string
	}{
		"key-a":    {status: http.StatusOK, models: []string{"a/gpt-5.5", "a/claude", "fallback/default-only", "other/x"}},
		"key-b":    {status: http.StatusOK, models: []string{"b/gpt-5.5", "b/claude", "b/unique"}},
		"key-fail": {status: http.StatusInternalServerError},
	})

	response, err := runtime.RegisterModels(context.Background())
	if err != nil {
		t.Fatalf("RegisterModels() error = %v", err)
	}
	if response.Provider != modelRegistrationProvider {
		t.Fatalf("provider = %q, want %q", response.Provider, modelRegistrationProvider)
	}
	if got, want := registeredModelIDs(response.Models), []string{"claude", "default-only", "gpt-5.5", "unique"}; !equalStrings(got, want) {
		t.Fatalf("registered models = %#v, want %#v", got, want)
	}
}

func TestRegisterModelsCanExcludeDefaultPrefix(t *testing.T) {
	runtime := modelRegistrationRuntime(t, map[string]struct {
		status int
		models []string
	}{
		"key-a": {status: http.StatusOK, models: []string{"a/gpt-5.5", "fallback/default-only"}},
	})
	runtime.config.IncludeDefaultPrefix = false

	response, err := runtime.RegisterModels(context.Background())
	if err != nil {
		t.Fatalf("RegisterModels() error = %v", err)
	}
	if got, want := registeredModelIDs(response.Models), []string{"gpt-5.5"}; !equalStrings(got, want) {
		t.Fatalf("registered models = %#v, want %#v", got, want)
	}
}

func TestRegisterModelsDisabledReturnsEmptyModels(t *testing.T) {
	runtime := modelRegistrationRuntime(t, map[string]struct {
		status int
		models []string
	}{
		"key-a": {status: http.StatusOK, models: []string{"a/gpt-5.5"}},
	})
	runtime.config.RegisterDeduplicatedModels = false

	response, err := runtime.RegisterModels(context.Background())
	if err != nil {
		t.Fatalf("RegisterModels() error = %v", err)
	}
	if response.Provider != modelRegistrationProvider || len(response.Models) != 0 {
		t.Fatalf("response = %#v, want provider with no models", response)
	}
}

func TestRegisterModelsUsesLongestPrefix(t *testing.T) {
	if got, ok := stripModelPrefix("team/codex/gpt-5", []string{"team/codex/", "team/"}); !ok || got != "gpt-5" {
		t.Fatalf("stripModelPrefix() = (%q, %v), want (gpt-5, true)", got, ok)
	}
}

func TestRegisterModelsIncludesClaudeOnlyCloakedModels(t *testing.T) {
	runtime := modelRegistrationRuntimeWithViews(t, map[string]struct {
		status       int
		models       []string
		claudeStatus int
		claudeModels []string
	}{
		"key-a": {
			status:       http.StatusOK,
			models:       []string{},
			claudeModels: []string{"claude-fable-5-dd-los-6-tpg/a"},
		},
	})
	response, err := runtime.RegisterModels(context.Background())
	if err != nil {
		t.Fatalf("RegisterModels() error = %v", err)
	}
	if got, want := registeredModelIDs(response.Models), []string{"gpt-6-sol"}; !equalStrings(got, want) {
		t.Fatalf("registered models = %#v, want %#v", got, want)
	}
}

func modelRegistrationRuntime(t *testing.T, responses map[string]struct {
	status int
	models []string
}) *Runtime {
	t.Helper()
	views := make(map[string]struct {
		status       int
		models       []string
		claudeStatus int
		claudeModels []string
	}, len(responses))
	for key, response := range responses {
		views[key] = struct {
			status       int
			models       []string
			claudeStatus int
			claudeModels []string
		}{status: response.status, models: response.models}
	}
	return modelRegistrationRuntimeWithViews(t, views)
}

func modelRegistrationRuntimeWithViews(t *testing.T, responses map[string]struct {
	status       int
	models       []string
	claudeStatus int
	claudeModels []string
}) *Runtime {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		key := req.Header.Get("Authorization")
		if len(key) > len("Bearer ") {
			key = key[len("Bearer "):]
		}
		response, ok := responses[key]
		if !ok {
			http.Error(w, "unknown key", http.StatusUnauthorized)
			return
		}
		status := response.status
		models := response.models
		if req.Header.Get("Anthropic-Version") != "" {
			if response.claudeStatus != 0 {
				status = response.claudeStatus
			}
			if response.claudeModels != nil {
				models = response.claudeModels
			}
		}
		if status != http.StatusOK {
			http.Error(w, "catalog failed", status)
			return
		}
		data := make([]map[string]string, 0, len(models))
		for _, model := range models {
			data = append(data, map[string]string{"id": model})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(server.Close)

	path := writeCPAConfig(t, "key-a", "key-b", "key-fail")
	raw := "cpa_config_path: " + quotedYAML(path) + "\n" +
		"models_url: " + quotedYAML(server.URL+"/v1/models") + "\n" +
		"register_deduplicated_models: true\n" +
		"include_default_prefix: true\n" +
		"prefix_map:\n" +
		"  key-a: a\n" +
		"  key-b: b\n" +
		"  key-fail: fail\n" +
		"  default: fallback\n"
	runtime, err := NewRuntime(&fakeHost{}, []byte(raw), ConfigureOptions{})
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	return runtime
}

func registeredModelIDs(models []pluginapi.ModelInfo) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}
