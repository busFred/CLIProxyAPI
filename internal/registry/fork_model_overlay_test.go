package registry

import (
	"strings"
	"testing"
)

var forkClaude56IDs = []string{"claude-opus-5-6", "claude-sonnet-5-6"}

func countClaudeModel(models []*ModelInfo, id string) int {
	n := 0
	for _, model := range models {
		if model != nil && strings.EqualFold(model.ID, id) {
			n++
		}
	}
	return n
}

func TestApplyForkModelOverlayAddsMissingClaude56(t *testing.T) {
	data := &staticModelsJSON{Claude: []*ModelInfo{{ID: "claude-opus-5-5"}}}
	applyForkModelOverlay(data)
	for _, id := range forkClaude56IDs {
		if got := countClaudeModel(data.Claude, id); got != 1 {
			t.Fatalf("%s count = %d, want 1", id, got)
		}
	}
	for _, model := range data.Claude {
		if model.ID == "claude-opus-5-5" {
			continue
		}
		if model.Type != "claude" || model.OwnedBy != "anthropic" || model.ContextLength != 1000000 || model.MaxCompletionTokens != 128000 {
			t.Fatalf("%s has unexpected limits or owner: %+v", model.ID, model)
		}
		if model.Thinking == nil || model.Thinking.ZeroAllowed || !model.Thinking.DynamicAllowed || model.Thinking.DisableType != "" {
			t.Fatalf("%s thinking = %+v, want always-on adaptive without disable type", model.ID, model.Thinking)
		}
		if strings.Join(model.Thinking.Levels, ",") != "low,medium,high,xhigh,max" {
			t.Fatalf("%s levels = %v", model.ID, model.Thinking.Levels)
		}
		if model.NativeCapabilities == nil || model.NativeCapabilities.WebSearch == nil || !*model.NativeCapabilities.WebSearch {
			t.Fatalf("%s lost native web_search capability", model.ID)
		}
	}
}

func TestApplyForkModelOverlayKeepsUpstreamEntry(t *testing.T) {
	upstream := &ModelInfo{ID: "Claude-Opus-5-6", DisplayName: "Upstream Opus 5.6"}
	data := &staticModelsJSON{Claude: []*ModelInfo{upstream, {ID: "claude-sonnet-5-6", DisplayName: "Upstream Sonnet 5.6"}}}
	applyForkModelOverlay(data)
	if len(data.Claude) != 2 {
		t.Fatalf("claude section has %d entries, want 2 (no duplicates)", len(data.Claude))
	}
	if data.Claude[0] != upstream || data.Claude[1].DisplayName != "Upstream Sonnet 5.6" {
		t.Fatalf("overlay replaced upstream entries: %+v %+v", data.Claude[0], data.Claude[1])
	}
}

func TestPublishCatalogBytesKeepsClaude56AcrossRefresh(t *testing.T) {
	modelsCatalogStore.mu.RLock()
	original := modelsCatalogStore.data
	modelsCatalogStore.mu.RUnlock()
	t.Cleanup(func() {
		modelsCatalogStore.mu.Lock()
		modelsCatalogStore.data = original
		modelsCatalogStore.mu.Unlock()
	})

	if strings.Contains(string(embeddedModelsJSON), `"claude-opus-5-6"`) {
		t.Skip("embedded catalog already lists claude-opus-5-6; the overlay is a no-op")
	}
	// The embedded catalog lacks the 5.6 models; publishing it twice simulates
	// startup followed by a periodic refresh.
	for i := 0; i < 2; i++ {
		if _, err := publishCatalogBytes(embeddedModelsJSON); err != nil {
			t.Fatalf("publishCatalogBytes: %v", err)
		}
		for _, id := range forkClaude56IDs {
			if got := countClaudeModel(getModels().Claude, id); got != 1 {
				t.Fatalf("publish %d: %s count = %d, want 1", i, id, got)
			}
		}
	}
	if err := validateModelsCatalog(getModels()); err != nil {
		t.Fatalf("published catalog no longer validates: %v", err)
	}
}

func TestLookupStaticModelInfoClaude56Variants(t *testing.T) {
	tests := []struct {
		id     string
		family string
	}{
		{id: "claude-opus-5-6", family: "claude-opus-5-6"},
		{id: "claude-opus-5-6[1m]", family: "claude-opus-5-6"},
		{id: "claude-opus-5-6-20261210", family: "claude-opus-5-6"},
		{id: "claude-sonnet-5-6", family: "claude-sonnet-5-6"},
		{id: "claude-sonnet-5-6[1m]", family: "claude-sonnet-5-6"},
		{id: "claude-sonnet-5-6-20261210", family: "claude-sonnet-5-6"},
	}
	for _, tt := range tests {
		if info := LookupStaticModelInfo(tt.id); info == nil || info.ID != tt.family {
			t.Errorf("LookupStaticModelInfo(%q) = %+v, want %q", tt.id, info, tt.family)
		}
		if info := LookupStaticModelInfoByChannel(tt.id, "claude"); info == nil || info.ID != tt.family {
			t.Errorf("LookupStaticModelInfoByChannel(%q, claude) = %+v, want %q", tt.id, info, tt.family)
		}
	}
	claudeModels := GetClaudeModels()
	for _, id := range forkClaude56IDs {
		if countClaudeModel(claudeModels, id) != 1 {
			t.Errorf("GetClaudeModels() is missing %s", id)
		}
	}
}
