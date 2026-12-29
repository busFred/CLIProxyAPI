package registry

import (
	"strings"
	"testing"
)

var forkOverlayIDs = []string{"claude-mythos-5-2", "claude-mythos-5-1"}

func findClaudeModels(models []*ModelInfo, id string) []*ModelInfo {
	var found []*ModelInfo
	for _, model := range models {
		if model != nil && strings.EqualFold(model.ID, id) {
			found = append(found, model)
		}
	}
	return found
}

func TestApplyForkModelOverlayMatchesFableSpecifications(t *testing.T) {
	data := &staticModelsJSON{Claude: []*ModelInfo{{ID: "claude-opus-5-6"}}}
	applyForkModelOverlay(data)
	if len(data.Claude) != 1+len(forkOverlayIDs) {
		t.Fatalf("claude section has %d entries, want %d", len(data.Claude), 1+len(forkOverlayIDs))
	}
	for _, id := range forkOverlayIDs {
		found := findClaudeModels(data.Claude, id)
		if len(found) != 1 {
			t.Fatalf("%s count = %d, want 1", id, len(found))
		}
		fable := findClaudeModels(GetClaudeModels(), strings.Replace(id, "mythos", "fable", 1))
		if len(fable) != 1 {
			t.Fatalf("catalog has no Fable model for %s", id)
		}
		got, want := found[0], fable[0]
		if got.Type != want.Type || got.OwnedBy != want.OwnedBy || got.Object != want.Object || got.Created != want.Created ||
			got.ContextLength != want.ContextLength || got.MaxCompletionTokens != want.MaxCompletionTokens {
			t.Errorf("%s = %+v, want the limits of %s: %+v", id, got, want.ID, want)
		}
		if got.Thinking == nil || got.Thinking.ZeroAllowed || !got.Thinking.DynamicAllowed || got.Thinking.DisableType != "" ||
			strings.Join(got.Thinking.Levels, ",") != strings.Join(want.Thinking.Levels, ",") {
			t.Errorf("%s thinking = %+v, want always-on adaptive like %+v", id, got.Thinking, want.Thinking)
		}
	}
}

func TestApplyForkModelOverlayKeepsUpstreamEntry(t *testing.T) {
	upstream := &ModelInfo{ID: "Claude-Mythos-5-2", DisplayName: "Upstream Mythos 5.2"}
	data := &staticModelsJSON{Claude: []*ModelInfo{upstream}}
	applyForkModelOverlay(data)
	if found := findClaudeModels(data.Claude, "claude-mythos-5-2"); len(found) != 1 || found[0] != upstream {
		t.Fatalf("overlay replaced or duplicated the upstream entry: %+v", found)
	}
	if found := findClaudeModels(data.Claude, "claude-mythos-5-1"); len(found) != 1 {
		t.Fatalf("claude-mythos-5-1 count = %d, want 1", len(found))
	}
}

func TestPublishCatalogBytesKeepsOverlayAcrossRefresh(t *testing.T) {
	modelsCatalogStore.mu.RLock()
	original := modelsCatalogStore.data
	modelsCatalogStore.mu.RUnlock()
	t.Cleanup(func() {
		modelsCatalogStore.mu.Lock()
		modelsCatalogStore.data = original
		modelsCatalogStore.mu.Unlock()
	})

	// Startup, then a periodic refresh.
	for i := range 2 {
		if _, err := publishCatalogBytes(embeddedModelsJSON); err != nil {
			t.Fatalf("publishCatalogBytes: %v", err)
		}
		for _, id := range forkOverlayIDs {
			if found := findClaudeModels(getModels().Claude, id); len(found) != 1 {
				t.Fatalf("publish %d: %s count = %d, want 1", i, id, len(found))
			}
		}
	}
	if err := validateModelsCatalog(getModels()); err != nil {
		t.Fatalf("published catalog no longer validates: %v", err)
	}
}

func TestLookupStaticModelInfoForkOverlayVariants(t *testing.T) {
	for _, id := range forkOverlayIDs {
		for _, suffix := range []string{"", "[1m]", "-20261109", "-20261109[1m]"} {
			if info := LookupStaticModelInfo(id + suffix); info == nil || info.ID != id {
				t.Errorf("LookupStaticModelInfo(%q) = %+v, want %q", id+suffix, info, id)
			}
		}
	}
}
