package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"buddy-gateway/internal/config"
)

const (
	consoleModelsPath = "/console/enterprises/personal/models"
	v3ConfigPath      = "/v3/config"
)

var creditNumberRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)`)

// FetchModels retrieves the real-time model catalog for an account.
// It queries /console/enterprises/personal/models (with credit multipliers) and supplements from /v3/config.
func (c *Client) FetchModels(ctx context.Context, acc config.Account) ([]config.ModelInfo, string, error) {
	if strings.TrimSpace(acc.BearerToken) == "" {
		return nil, "no_credentials", fmt.Errorf("missing bearer token")
	}
	// QwenWork has no WorkBuddy-style catalog endpoint; it exposes a fixed set
	// of tiers selected through the X-Model-Key header.
	if p := config.NormalizeProduct(acc.Product); p == config.ProductQwenWork || p == config.ProductQwenWorkIntl {
		return c.FetchQwenModels(ctx, acc)
	}

	bases := catalogCandidateBases(acc)
	var (
		consoleRows []map[string]any
		v3Rows      []map[string]any
		wg          sync.WaitGroup
		mu          sync.Mutex
		lastErr     error
	)

	// Fetch console catalog + v3/config concurrently across candidate bases.
	for _, base := range bases {
		b := base
		wg.Add(2)
		go func() {
			defer wg.Done()
			cliAcc := acc
			cliAcc.Product = config.ProductCodeBuddy
			h := BuildHeaders(cliAcc, b+consoleModelsPath, "")
			h.Set("Accept", "application/json")
			rows, err := c.fetchModelRows(ctx, b+consoleModelsPath, h)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && len(rows) > 0 {
				consoleRows = append(consoleRows, rows...)
			} else if err != nil {
				lastErr = err
			}
		}()
		go func() {
			defer wg.Done()
			h := BuildHeaders(acc, b+v3ConfigPath, "")
			h.Set("Accept", "application/json")
			rows, err := c.fetchModelRows(ctx, b+v3ConfigPath, h)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && len(rows) > 0 {
				v3Rows = append(v3Rows, rows...)
			} else if err != nil && lastErr == nil {
				lastErr = err
			}
		}()
	}
	wg.Wait()

	merged := mergeRows(consoleRows, v3Rows)
	source := "console+v3"
	if len(consoleRows) == 0 && len(v3Rows) > 0 {
		source = "v3_config"
	} else if len(consoleRows) > 0 && len(v3Rows) == 0 {
		source = "console"
	}

	if len(merged) == 0 {
		// Try fallback endpoints.
		base := ResolveBaseURL(acc.Product, acc.Site)
		for _, p := range []string{"/v2/models", "/v1/models"} {
			h := BuildHeaders(acc, base+p, "")
			h.Set("Accept", "application/json")
			if rows, err := c.fetchModelRows(ctx, base+p, h); err == nil && len(rows) > 0 {
				merged = rows
				source = "fallback"
				break
			}
		}
	}

	if len(merged) == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("empty upstream model catalog")
		}
		return nil, "error", lastErr
	}

	models := convertModelRows(merged, acc.Product, acc.Site)
	return models, source, nil
}

func catalogCandidateBases(acc config.Account) []string {
	primary := ResolveBaseURL(acc.Product, acc.Site)
	if config.NormalizeProduct(acc.Product) == config.ProductCodeBuddy && config.NormalizeSite(acc.Site) == config.SiteGlobal {
		// CodeBuddy Global on codebuddy.ai has GPT/Gemini/Grok; copilot.tencent.com may add extra shared entries.
		if !strings.Contains(primary, "copilot.tencent.com") {
			return []string{primary, "https://copilot.tencent.com"}
		}
	}
	return []string{primary}
}

func (c *Client) fetchModelRows(ctx context.Context, endpoint string, headers http.Header) ([]map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header = headers
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, msg := parseResponseError(resp, raw)
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	return extractModelRowsFromJSON(raw), nil
}

func extractModelRowsFromJSON(raw []byte) []map[string]any {
	var anyVal any
	if err := json.Unmarshal(raw, &anyVal); err != nil {
		return nil
	}
	// Direct array of models
	if arr, ok := anyVal.([]any); ok {
		return toMapSlice(arr)
	}
	m, ok := anyVal.(map[string]any)
	if !ok {
		return nil
	}
	// Check common nested paths: models, data.models, data.list, data
	for _, key := range []string{"models", "list"} {
		if arr, ok := m[key].([]any); ok && len(arr) > 0 {
			return toMapSlice(arr)
		}
	}
	if data, ok := m["data"].(map[string]any); ok {
		for _, key := range []string{"models", "list", "items"} {
			if arr, ok := data[key].([]any); ok && len(arr) > 0 {
				return toMapSlice(arr)
			}
		}
	}
	if arr, ok := m["data"].([]any); ok && len(arr) > 0 {
		return toMapSlice(arr)
	}
	return nil
}

func toMapSlice(arr []any) []map[string]any {
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok && m != nil {
			out = append(out, m)
		}
	}
	return out
}

func mergeRows(primary, supplement []map[string]any) []map[string]any {
	seen := map[string]int{}
	out := make([]map[string]any, 0, len(primary)+len(supplement))
	add := func(row map[string]any, prefer bool) {
		id := firstNonEmpty(fmtString(row["id"]), fmtString(row["modelId"]))
		if id == "" {
			return
		}
		if idx, exists := seen[id]; exists {
			if prefer {
				out[idx] = mergeRowFields(row, out[idx])
			} else {
				out[idx] = mergeRowFields(out[idx], row)
			}
			return
		}
		seen[id] = len(out)
		out = append(out, row)
	}
	for _, r := range primary {
		add(r, true)
	}
	for _, r := range supplement {
		add(r, false)
	}
	return out
}

func mergeRowFields(base, extra map[string]any) map[string]any {
	cp := shallowCopyMap(base)
	for k, v := range extra {
		if existing, ok := cp[k]; !ok || existing == nil || fmtString(existing) == "" {
			cp[k] = v
		}
	}
	return cp
}

func convertModelRows(rows []map[string]any, product, site string) []config.ModelInfo {
	out := make([]config.ModelInfo, 0, len(rows))
	for _, row := range rows {
		id := firstNonEmpty(fmtString(row["id"]), fmtString(row["modelId"]))
		if id == "" {
			continue
		}
		name := firstNonEmpty(fmtString(row["name"]), fmtString(row["displayName"]), id)
		credits := fmtString(row["credits"])
		mult, hasMult := ParseCreditMultiplier(credits)
		var multPtr *float64
		free := false
		if hasMult {
			multPtr = &mult
			free = mult == 0
		}
		maxIn := int(asFloat(row["maxInputTokens"]))
		if maxIn <= 0 {
			maxIn = int(asFloat(row["maxAllowedSize"]))
		}
		maxOut := int(asFloat(row["maxOutputTokens"]))
		desc := firstNonEmpty(fmtString(row["descriptionZh"]), fmtString(row["description"]), fmtString(row["descriptionEn"]))

		var reasoning map[string]any
		if r, ok := row["reasoning"].(map[string]any); ok && len(r) > 0 {
			reasoning = r
		}

		info := config.ModelInfo{
			ID:                id,
			UpstreamID:        id,
			Name:              name,
			Product:           config.NormalizeProduct(product),
			Site:              config.NormalizeSite(site),
			Credits:           credits,
			CreditMultiplier:  multPtr,
			Free:              free,
			Description:       desc,
			MaxInputTokens:    maxIn,
			MaxOutputTokens:   maxOut,
			SupportsImages:    truthy(row["supportsImages"]) || truthy(row["supportsImage"]),
			SupportsTools:     truthy(row["supportsToolCall"]) || truthy(row["supportsTools"]),
			SupportsReasoning: truthy(row["supportsReasoning"]),
			OnlyReasoning:     truthy(row["onlyReasoning"]),
			Reasoning:         reasoning,
			Category:          classifyModel(id),
		}
		out = append(out, info)
	}
	return out
}

func classifyModel(id string) string {
	lower := strings.ToLower(id)
	if strings.Contains(lower, "image") {
		return "image"
	}
	if strings.Contains(lower, "video") || strings.Contains(lower, "kling") {
		return "video"
	}
	return "chat"
}

func ParseCreditMultiplier(credits string) (float64, bool) {
	s := strings.TrimSpace(credits)
	if s == "" || s == "-" {
		return 0, false
	}
	m := creditNumberRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true") || strings.TrimSpace(x) == "1"
	default:
		return false
	}
}
