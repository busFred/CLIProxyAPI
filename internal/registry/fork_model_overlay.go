package registry

import (
	"strings"

	"github.com/MoeForge/moego/json"
	log "github.com/sirupsen/logrus"
)

// forkClaudeModelOverlayJSON holds Claude catalog entries that the fork ships
// before the upstream models catalog lists them. The release pipeline
// overwrites models/models.json, so these entries live in Go and are merged
// into every published catalog. An upstream entry with the same ID wins.
//
// Claude Opus 5.6 and Sonnet 5.6 always think: thinking "disabled", "enabled"
// with budget_tokens and "between_tools" are rejected, so zero_allowed is false
// and there is no disable_type (a "thinking off" request maps to the lowest level).
const forkClaudeModelOverlayJSON = `[
  {
    "id": "claude-opus-5-6",
    "native_capabilities": {"web_search": true},
    "object": "model",
    "created": 1796860800,
    "owned_by": "anthropic",
    "type": "claude",
    "display_name": "Claude Opus 5.6",
    "description": "Latest premium model combining maximum intelligence with practical performance",
    "context_length": 1000000,
    "max_completion_tokens": 128000,
    "thinking": {
      "zero_allowed": false,
      "dynamic_allowed": true,
      "levels": ["low", "medium", "high", "xhigh", "max"]
    },
    "supportedInputModalities": ["text", "image"],
    "supportedOutputModalities": ["text"]
  },
  {
    "id": "claude-sonnet-5-6",
    "native_capabilities": {"web_search": true},
    "object": "model",
    "created": 1796860800,
    "owned_by": "anthropic",
    "type": "claude",
    "display_name": "Claude Sonnet 5.6",
    "description": "Anthropic's agentic Sonnet model for coding, tool use, and enterprise workflows",
    "context_length": 1000000,
    "max_completion_tokens": 128000,
    "thinking": {
      "zero_allowed": false,
      "dynamic_allowed": true,
      "levels": ["low", "medium", "high", "xhigh", "max"]
    },
    "supportedInputModalities": ["text", "image"],
    "supportedOutputModalities": ["text"]
  }
]`

// applyForkModelOverlay appends the fork's Claude entries to the catalog's
// claude section when no entry with the same ID (case-insensitive) exists.
func applyForkModelOverlay(data *staticModelsJSON) {
	if data == nil {
		return
	}
	var overlay []*ModelInfo
	if errUnmarshal := json.Unmarshal([]byte(forkClaudeModelOverlayJSON), &overlay); errUnmarshal != nil {
		log.Warnf("registry: failed to parse fork model overlay: %v", errUnmarshal)
		return
	}
	existing := make(map[string]struct{}, len(data.Claude))
	for _, model := range data.Claude {
		if model != nil {
			existing[strings.ToLower(strings.TrimSpace(model.ID))] = struct{}{}
		}
	}
	for _, model := range overlay {
		if model == nil {
			continue
		}
		key := strings.ToLower(model.ID)
		if _, ok := existing[key]; ok {
			continue
		}
		existing[key] = struct{}{}
		data.Claude = append(data.Claude, model)
	}
}
