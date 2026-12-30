package auth

import (
	"fmt"
	"slices"
	"strings"
)

// RestrictedModelsMetadataKey is the credential metadata key that lists the
// restricted models this account was approved for, as a JSON array of model IDs.
// Anthropic grants Mythos per account and answers other accounts with an error,
// so a Claude credential serves a restricted model only when the key names it.
// No key means none.
const RestrictedModelsMetadataKey = "restricted_models"

// restrictedClaudeModelPrefix covers every current and future Mythos model,
// whether it comes from the fork's overlay or from an upstream catalog.
const restrictedClaudeModelPrefix = "claude-mythos"

// ParseRestrictedModels validates a decoded restricted_models value. It accepts
// only an array of non-empty strings and returns the trimmed IDs in order,
// without case-insensitive duplicates. An empty array returns an empty list.
func ParseRestrictedModels(value any) ([]string, error) {
	items, ok := value.([]any)
	if !ok {
		if typed, okTyped := value.([]string); okTyped {
			for _, item := range typed {
				items = append(items, item)
			}
			ok = true
		}
	}
	if !ok {
		return nil, fmt.Errorf("%s must be an array of model IDs", RestrictedModelsMetadataKey)
	}
	models := make([]string, 0, len(items))
	for _, item := range items {
		model, okString := item.(string)
		if model = strings.TrimSpace(model); !okString || model == "" {
			return nil, fmt.Errorf("%s must contain only non-empty strings", RestrictedModelsMetadataKey)
		}
		if !containsFold(models, model) {
			models = append(models, model)
		}
	}
	return models, nil
}

// RestrictedModels returns the restricted models this credential may serve. An
// invalid stored value grants nothing.
func (a *Auth) RestrictedModels() []string {
	if a == nil {
		return nil
	}
	raw, ok := a.Metadata[RestrictedModelsMetadataKey]
	if !ok {
		return nil
	}
	models, err := ParseRestrictedModels(raw)
	if err != nil {
		return nil
	}
	return models
}

// AllowsClaudeModel reports whether a Claude credential may serve the model.
// Only restricted models need an entry in restricted_models; every other model
// and every other provider is always allowed. The model may carry a namespace,
// a "[1m]" context suffix or a "(high)" thinking suffix.
func (a *Auth) AllowsClaudeModel(model string) bool {
	if a == nil || !strings.EqualFold(strings.TrimSpace(a.Provider), "claude") {
		return true
	}
	model = strings.TrimSpace(model)
	if index := strings.LastIndexByte(model, '/'); index >= 0 {
		model = model[index+1:]
	}
	if !IsRestrictedClaudeModel(model) {
		return true
	}
	if index := strings.IndexAny(model, "[("); index > 0 {
		model = strings.TrimSpace(model[:index])
	}
	return containsFold(a.RestrictedModels(), model)
}

// IsRestrictedClaudeModel reports whether the plain model ID, without a
// namespace, names a model that only approved accounts may use.
func IsRestrictedClaudeModel(model string) bool {
	return len(model) >= len(restrictedClaudeModelPrefix) && strings.EqualFold(model[:len(restrictedClaudeModelPrefix)], restrictedClaudeModelPrefix)
}

func containsFold(values []string, value string) bool {
	return slices.ContainsFunc(values, func(candidate string) bool { return strings.EqualFold(candidate, value) })
}
