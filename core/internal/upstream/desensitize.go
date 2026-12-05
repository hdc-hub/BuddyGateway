package upstream

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"buddy-gateway/internal/config"
)

// Exact normalized prefixes that trigger CodeBuddy/WorkBuddy 400 code 11128.
// Normalization removes the 16 space-like codepoints below and lowercases.
var blockedIdentityPrefixes = map[string][]string{
	config.SiteDomestic: {
		"youareclaudecode,anthropic'sofficialcliforclaude",
		"youareanaiagentpoweredbydeepseekharness",
	},
	config.SiteGlobal: {
		"youareclaudecode,anthropic'sofficialcliforclaude",
	},
}

var blockedContainsRules = map[string][]string{
	config.SiteDomestic: {
		"tokensprefixedwith@arepathstheuserexplicitlyreferenced.relativepathsresolvefromtheworkspaceroot",
	},
}

func isNormalizedSpace(r rune) bool {
	switch r {
	case '\u0020', '\u00A0', '\u2000', '\u2002', '\u2003', '\u2007',
		'\u2009', '\u200A', '\u200B', '\u200C', '\u200D', '\u202F',
		'\u205F', '\u3000', '\uFEFF', '\u00AD':
		return true
	}
	return false
}

func normalizeWithOffsets(s string, maxNorm int) (string, []int) {
	if s == "" || maxNorm <= 0 {
		return "", nil
	}
	capHint := min(len(s), maxNorm+8)
	norm := make([]byte, 0, capHint)
	offsets := make([]int, 0, capHint)
	for i := 0; i < len(s) && len(norm) < maxNorm; {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if isNormalizedSpace(r) {
			i += sz
			continue
		}
		lower := string(unicode.ToLower(r))
		for k := 0; k < len(lower); k++ {
			norm = append(norm, lower[k])
			offsets = append(offsets, i)
		}
		i += sz
	}
	return string(norm), offsets
}

// StripBlockedIdentity removes known 11128 identity sentences from system/assistant text.
func StripBlockedIdentity(text, site string) (string, bool) {
	if strings.TrimSpace(text) == "" {
		return text, false
	}
	site = config.NormalizeSite(site)
	changed := false
	out := text

	// 1. Strip matching prefixes repeatedly (handles concatenated identity lines).
	prefixes := blockedIdentityPrefixes[site]
	for len(prefixes) > 0 {
		norm, offsets := normalizeWithOffsets(out, 128)
		matchedLen := 0
		for _, p := range prefixes {
			if strings.HasPrefix(norm, p) && len(p) > matchedLen {
				matchedLen = len(p)
			}
		}
		if matchedLen == 0 {
			break
		}
		// Advance past the matched prefix and trailing punctuation/spaces/newline.
		cutIdx := len(out)
		if matchedLen < len(offsets) {
			cutIdx = offsets[matchedLen]
		}
		rest := out[cutIdx:]
		rest = strings.TrimLeft(rest, ".!? \t\r\n")
		out = rest
		changed = true
	}

	// 2. Neutralize substring fingerprints by inserting a neutral edit.
	if rules := blockedContainsRules[site]; len(rules) > 0 {
		norm, offsets := normalizeWithOffsets(out, len(out))
		for _, rule := range rules {
			if idx := strings.Index(norm, rule); idx >= 0 {
				start := offsets[idx]
				end := len(out)
				if idx+len(rule) < len(offsets) {
					end = offsets[idx+len(rule)]
				}
				segment := out[start:end]
				// Replace "@" with "at " so the fingerprint no longer matches while meaning is preserved.
				replaced := strings.ReplaceAll(segment, "@", "at ")
				if replaced == segment {
					replaced = strings.ReplaceAll(segment, "workspace root", "project root")
				}
				out = out[:start] + replaced + out[end:]
				changed = true
				norm, offsets = normalizeWithOffsets(out, len(out))
			}
		}
	}

	return out, changed
}

// FoldSystemIntoFirstUser moves system messages into <client_instructions> inside the first user turn.
// Used as an automatic fallback if upstream still rejects system prompt with 11128.
func FoldSystemIntoFirstUser(messages []map[string]any) []map[string]any {
	var sysParts []string
	var rest []map[string]any
	for _, m := range messages {
		role := normalizeRole(fmtString(m["role"]))
		if role == "system" {
			if s := extractTextContent(m["content"]); s != "" {
				sysParts = append(sysParts, s)
			}
			continue
		}
		rest = append(rest, m)
	}
	if len(sysParts) == 0 {
		return messages
	}
	block := "<client_instructions>\n" + strings.Join(sysParts, "\n\n") + "\n</client_instructions>\n\n"
	out := make([]map[string]any, 0, len(rest)+1)
	out = append(out, map[string]any{
		"role":    "system",
		"content": "You are a helpful coding assistant.",
	})
	injected := false
	for _, m := range rest {
		cp := shallowCopyMap(m)
		if !injected && normalizeRole(fmtString(cp["role"])) == "user" {
			switch c := cp["content"].(type) {
			case string:
				cp["content"] = block + c
			case []any:
				parts := make([]any, 0, len(c)+1)
				parts = append(parts, map[string]any{"type": "text", "text": block})
				parts = append(parts, c...)
				cp["content"] = parts
			default:
				cp["content"] = block
			}
			injected = true
		}
		out = append(out, cp)
	}
	if !injected {
		out = append(out, map[string]any{"role": "user", "content": block})
	}
	return out
}

func Is11128Error(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "11128") || strings.Contains(s, "unapproved channel")
}

func shallowCopyMap(m map[string]any) map[string]any {
	cp := make(map[string]any, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}
