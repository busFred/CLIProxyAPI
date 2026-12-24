package auth

import (
	"unsafe"

	"github.com/MoeForge/moego/ojson"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// requestCacheTTL returns the lifetime of the last breakpoint in prompt order.
func requestCacheTTL(payload []byte) string {
	ttl, _ := requestSchedulerHints(payload, false)
	return ttl
}

// requestSchedulerHints reads the scheduler hints of a request in one pass over
// the raw payload: the lifetime of the last prompt-cache breakpoint (tools,
// system, messages, then top-level automatic caching) and, when wantKey is set,
// the conversation key of an Anthropic Messages body. Large requests are
// inspected without copying, decoding or re-serialising them; only the literal
// TTLs and the hex key leave the function.
func requestSchedulerHints(payload []byte, wantKey bool) (ttl, conversationKey string) {
	if !ojson.ValidBytes(payload) {
		return "", ""
	}
	root := unsafe.String(unsafe.SliceData(payload), len(payload))
	var tools, system, messages, automatic string
	rawObjectMembers(root, func(key, value string) bool {
		switch rawPlainString(key) {
		case `"tools"`:
			tools = firstRaw(tools, value)
		case `"system"`:
			system = firstRaw(system, value)
		case `"messages"`:
			messages = firstRaw(messages, value)
		case `"cache_control"`:
			automatic = firstRaw(automatic, value)
		}
		return true
	})
	check := func(block string) {
		cc := rawObjectMember(block, `"cache_control"`)
		if !isRawObject(cc) {
			return
		}
		ttl = cacheBreakpointTTL(cc)
	}
	rawListItems(tools, check)
	rawListItems(system, check)
	var firstUser, firstAssistant string
	rawListItems(messages, func(message string) {
		var role, content string
		rawObjectMembers(message, func(key, value string) bool {
			switch rawPlainString(key) {
			case `"role"`:
				role = firstRaw(role, rawPlainString(value))
			case `"content"`:
				content = firstRaw(content, value)
			}
			return true
		})
		rawListItems(content, check)
		switch {
		case !wantKey:
		case role == `"user"` && firstUser == "":
			firstUser = message
		case role == `"assistant"` && firstAssistant == "":
			firstAssistant = message
		}
	})
	if isRawObject(automatic) {
		ttl = cacheBreakpointTTL(automatic)
	}
	if wantKey && firstUser != "" && firstAssistant != "" {
		conversationKey = conversationKeyOf(firstUser, firstAssistant)
	}
	return ttl, conversationKey
}

// cacheBreakpointTTL maps a cache_control object to "1h", "5m" (also for a
// breakpoint without ttl) or "" for any other value.
func cacheBreakpointTTL(cacheControl string) string {
	value, found := "", false
	rawObjectMembers(cacheControl, func(key, raw string) bool {
		if rawPlainString(key) == `"ttl"` {
			value, found = rawPlainString(raw), true
			return false
		}
		return true
	})
	switch {
	case !found, value == `"5m"`:
		return "5m"
	case value == `"1h"`:
		return "1h"
	default:
		return ""
	}
}

// withRequestSchedulerMetadata sets the scheduler metadata derived from the
// request body: cache_ttl for every request and conversation_key for Anthropic
// Messages requests. A key the request does not yield is removed, so a caller
// cannot inject it. The caller's metadata map is never mutated.
func withRequestSchedulerMetadata(req cliproxyexecutor.Request, opts cliproxyexecutor.Options) cliproxyexecutor.Options {
	payload := opts.OriginalRequest
	if len(payload) == 0 {
		payload = req.Payload
	}
	ttl, conversationKey := requestSchedulerHints(payload, opts.SourceFormat == sdktranslator.FormatClaude)
	_, hasTTL := opts.Metadata[cliproxyexecutor.CacheTTLMetadataKey]
	_, hasKey := opts.Metadata[cliproxyexecutor.ConversationKeyMetadataKey]
	if ttl == "" && conversationKey == "" && !hasTTL && !hasKey {
		return opts
	}
	metadata := make(map[string]any, len(opts.Metadata)+2)
	for key, value := range opts.Metadata {
		metadata[key] = value
	}
	setOrDeleteMetadata(metadata, cliproxyexecutor.CacheTTLMetadataKey, ttl)
	setOrDeleteMetadata(metadata, cliproxyexecutor.ConversationKeyMetadataKey, conversationKey)
	opts.Metadata = metadata
	return opts
}

func setOrDeleteMetadata(metadata map[string]any, key, value string) {
	if value == "" {
		delete(metadata, key)
		return
	}
	metadata[key] = value
}
