package userrouting

import (
	"cmp"
	"context"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const modelRegistrationProvider = PluginIdentifier

type catalogModelMetadata struct {
	ID                  string   `json:"id"`
	Object              string   `json:"object"`
	OwnedBy             string   `json:"owned_by"`
	Type                string   `json:"type"`
	Created             int64    `json:"created"`
	CreatedAt           string   `json:"created_at"`
	DisplayName         string   `json:"display_name"`
	Version             string   `json:"version"`
	Description         string   `json:"description"`
	ContextLength       int64    `json:"context_length"`
	MaxCompletionTokens int64    `json:"max_completion_tokens"`
	SupportedParameters []string `json:"supported_parameters"`
	MaxInputTokens      int64    `json:"max_input_tokens"`
	MaxTokens           int64    `json:"max_tokens"`
}

func (c *modelCatalog) registrationMetadata(ctx context.Context, key string, claude bool) map[string]catalogModelMetadata {
	var payload struct {
		Data []catalogModelMetadata `json:"data"`
	}
	if err := c.fetchCatalog(ctx, key, claude, &payload); err != nil {
		return nil
	}
	models := make(map[string]catalogModelMetadata, len(payload.Data))
	for _, model := range payload.Data {
		if id := catalogModelID(model.ID, claude); id != "" {
			models[id] = model
		}
	}
	return models
}

func (model catalogModelMetadata) alias(base string, claude catalogModelMetadata) pluginapi.ModelInfo {
	name := model.DisplayName
	if name == "" {
		name = claude.DisplayName
		// CPA uses the model ID as the Claude display name when no label exists.
		if name == claude.ID || name == catalogModelID(claude.ID, true) {
			name = base
		}
	}
	created := model.Created
	if created == 0 {
		if timestamp, err := time.Parse(time.RFC3339, claude.CreatedAt); err == nil {
			created = timestamp.Unix()
		}
	}
	return pluginapi.ModelInfo{
		ID:                  base,
		Object:              cmp.Or(model.Object, claude.Object, "model"),
		OwnedBy:             cmp.Or(model.OwnedBy, claude.OwnedBy, modelRegistrationProvider),
		Type:                model.Type,
		Name:                base,
		DisplayName:         cmp.Or(name, base),
		Created:             created,
		Version:             model.Version,
		Description:         model.Description,
		ContextLength:       cmp.Or(model.ContextLength, claude.MaxInputTokens),
		MaxCompletionTokens: cmp.Or(model.MaxCompletionTokens, claude.MaxTokens),
		SupportedParameters: model.SupportedParameters,
	}
}

// RegisterModels contributes additive, unprefixed aliases to CPA's model
// registry. The original prefixed models remain available in CPA.
func (r *Runtime) RegisterModels(ctx context.Context) (pluginapi.ModelRegistrationResponse, error) {
	response := pluginapi.ModelRegistrationResponse{Provider: modelRegistrationProvider}
	if r == nil {
		return response, nil
	}
	r.deduplicatedModelsLoaded.Store(false)
	if !r.config.RegisterDeduplicatedModels {
		return response, nil
	}

	prefixes := r.deduplicationPrefixes()
	if len(prefixes) == 0 || r.catalog == nil {
		return response, nil
	}

	keys := make([]string, 0)
	seenKeys := make(map[string]struct{})
	for key, prefix := range r.config.PrefixMap {
		if key == "default" || prefix == "" {
			continue
		}
		if _, seen := seenKeys[key]; seen {
			continue
		}
		seenKeys[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	models := make(map[string]pluginapi.ModelInfo)
	for _, key := range keys {
		openAI := r.catalog.registrationMetadata(ctx, key, false)
		claude := r.catalog.registrationMetadata(ctx, key, true)
		// Preserve catalog and ID precedence. The Claude view may fill gaps only
		// for the same prefixed model, since different routes can have different limits.
		for _, catalog := range []map[string]catalogModelMetadata{openAI, claude} {
			modelIDs := make([]string, 0, len(catalog))
			for modelID := range catalog {
				modelIDs = append(modelIDs, modelID)
			}
			sort.Strings(modelIDs)
			for _, modelID := range modelIDs {
				base, ok := stripModelPrefix(modelID, prefixes)
				if !ok || base == "" {
					continue
				}
				if _, exists := models[base]; exists {
					continue
				}
				models[base] = openAI[modelID].alias(base, claude[modelID])
			}
		}
	}

	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	response.Models = make([]pluginapi.ModelInfo, 0, len(ids))
	for _, id := range ids {
		response.Models = append(response.Models, models[id])
	}
	// Do not hide source models unless at least one replacement was discovered.
	// During this method CPA may call back into /v1/models for catalog lookup;
	// keeping the filter disabled until discovery completes avoids filtering our
	// own inputs and leaving the public catalog empty.
	r.deduplicatedModelsLoaded.Store(len(response.Models) > 0)
	return response, nil
}

func (r *Runtime) deduplicationPrefixes() []string {
	if r == nil {
		return nil
	}
	seen := make(map[string]struct{})
	prefixes := make([]string, 0, len(r.config.PrefixMap))
	for key, prefix := range r.config.PrefixMap {
		if key == "default" || prefix == "" {
			continue
		}
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	if r.config.IncludeDefaultPrefix {
		if prefix := r.config.PrefixMap["default"]; prefix != "" {
			if _, exists := seen[prefix]; !exists {
				prefixes = append(prefixes, prefix)
			}
		}
	}
	sort.Slice(prefixes, func(i, j int) bool {
		if len(prefixes[i]) != len(prefixes[j]) {
			return len(prefixes[i]) > len(prefixes[j])
		}
		return prefixes[i] < prefixes[j]
	})
	return prefixes
}

// HidePrefixedModels reports whether the model-list response interceptor should
// be registered. Hiding is meaningful only while deduplicated models are added.
func (r *Runtime) HidePrefixedModels() bool {
	return r != nil && r.config.RegisterDeduplicatedModels && r.config.HidePrefixedModels
}

func stripModelPrefix(model string, prefixes []string) (string, bool) {
	model = strings.TrimSpace(model)
	for _, prefix := range prefixes {
		if strings.HasPrefix(model, prefix) {
			return strings.TrimPrefix(model, prefix), true
		}
	}
	return "", false
}
