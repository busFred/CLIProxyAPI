package registry

import (
	"strings"

	"github.com/MoeForge/moego/json"
	log "github.com/sirupsen/logrus"
)

// forkClaudeModelOverlayJSON holds Claude catalog entries that the fork ships
// although the upstream models catalog does not list them. The release pipeline
// overwrites models/models.json, so these entries live in Go and are merged
// into every published catalog. An upstream entry with the same ID wins.
//
// Anthropic grants Mythos per account, so these entries are only registered on
// credentials whose restricted_models metadata lists them (see
// sdk/cliproxy/auth/restricted_models.go).
//
// Mythos has the specifications of the Fable model with the same version: 1M
// context, 128K output and thinking that is always on, so zero_allowed is false.
// See https://platform.claude.com/docs/en/about-claude/models/overview
const forkClaudeModelOverlayJSON = `[
  {
    "id": "claude-mythos-5-2",
    "object": "model",
    "created": 1794250800,
    "owned_by": "anthropic",
    "type": "claude",
    "display_name": "Claude Mythos 5.2",
    "description": "Claude Mythos 5.2, available only to accounts that Anthropic approved for it",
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
    "id": "claude-mythos-5-1",
    "object": "model",
    "created": 1788220800,
    "owned_by": "anthropic",
    "type": "claude",
    "display_name": "Claude Mythos 5.1",
    "description": "Claude Mythos 5.1, available only to accounts that Anthropic approved for it",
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
