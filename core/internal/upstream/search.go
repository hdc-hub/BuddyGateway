package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"buddy-gateway/internal/config"
)

const (
	agentToolSearchPath        = "/agenttool/v1/search"
	agentToolWebFetchPath      = "/agenttool/v1/webfetch"
	agentToolAgenticSearchPath = "/agenttool/v1/agentic_search"
)

type WebSearchRequest struct {
	Account        config.Account
	Query          string
	MaxResults     int
	AllowedDomains []string
	BlockedDomains []string
	Freshness      string
}

type WebSearchItem struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
	Site    string `json:"site,omitempty"`
	Favicon string `json:"favicon,omitempty"`
}

type WebSearchResponse struct {
	Object         string          `json:"object"`
	Query          string          `json:"query"`
	SearchType     string          `json:"search_type,omitempty"`
	Provider       string          `json:"provider,omitempty"`
	Results        []WebSearchItem `json:"results"`
	TotalResults   int             `json:"total_results"`
	ResponseTimeMs int             `json:"response_time_ms,omitempty"`
}

type WebFetchRequest struct {
	Account        config.Account
	URL            string
	Prompt         string
	Format         string
	TimeoutSeconds int
	MaxLength      int
}

type WebFetchResponse struct {
	Object        string `json:"object"`
	URL           string `json:"url"`
	Title         string `json:"title,omitempty"`
	Content       string `json:"content"`
	ContentType   string `json:"content_type,omitempty"`
	ContentLength int    `json:"content_length,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	StatusCode    int    `json:"status_code,omitempty"`
}

type AgenticSearchResult struct {
	Content string `json:"content"`
}

func (c *Client) WebSearch(ctx context.Context, req WebSearchRequest) (WebSearchResponse, error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return WebSearchResponse{}, fmt.Errorf("search query is required")
	}
	if len(req.BlockedDomains) > 0 {
		terms := make([]string, 0, len(req.BlockedDomains))
		for _, d := range req.BlockedDomains {
			if d = strings.TrimSpace(d); d != "" {
				terms = append(terms, "-site:"+d)
			}
		}
		if len(terms) > 0 {
			q = q + " (" + strings.Join(terms, " ") + ")"
		}
	}
	maxRes := req.MaxResults
	if maxRes <= 0 {
		maxRes = 5
	}
	body := map[string]any{
		"query":       q,
		"type":        "text2text",
		"max_results": maxRes,
	}
	if len(req.AllowedDomains) > 0 {
		body["allowed_domains"] = req.AllowedDomains
	}
	if f := strings.TrimSpace(req.Freshness); f != "" {
		body["freshness"] = f
	}

	var parsed struct {
		Code           int             `json:"code"`
		Msg            string          `json:"msg"`
		Query          string          `json:"query"`
		Type           string          `json:"type"`
		Provider       string          `json:"provider"`
		Results        []WebSearchItem `json:"results"`
		TotalResults   int             `json:"total_results"`
		ResponseTimeMs int             `json:"response_time_ms"`
	}
	if err := c.postAgentTool(ctx, req.Account, agentToolSearchPath, body, &parsed); err != nil {
		return WebSearchResponse{}, err
	}
	if parsed.Code != 0 {
		return WebSearchResponse{}, fmt.Errorf("search failed (code %d): %s", parsed.Code, firstNonEmpty(parsed.Msg, "error"))
	}
	results := parsed.Results
	if results == nil {
		results = []WebSearchItem{}
	}
	total := parsed.TotalResults
	if total == 0 {
		total = len(results)
	}
	return WebSearchResponse{
		Object:         "search.result",
		Query:          firstNonEmpty(parsed.Query, q),
		SearchType:     firstNonEmpty(parsed.Type, "text2text"),
		Provider:       parsed.Provider,
		Results:        results,
		TotalResults:   total,
		ResponseTimeMs: parsed.ResponseTimeMs,
	}, nil
}

func (c *Client) WebFetch(ctx context.Context, req WebFetchRequest) (WebFetchResponse, error) {
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return WebFetchResponse{}, fmt.Errorf("valid http/https url is required")
	}
	format := firstNonEmpty(req.Format, "markdown")
	maxLen := req.MaxLength
	if maxLen <= 0 {
		maxLen = 100000
	}
	timeout := req.TimeoutSeconds
	if timeout <= 0 {
		timeout = 20
	}
	body := map[string]any{
		"url":        req.URL,
		"format":     format,
		"timeout":    timeout,
		"max_length": maxLen,
	}
	if p := strings.TrimSpace(req.Prompt); p != "" {
		body["prompt"] = p
	}
	var parsed struct {
		Code          int    `json:"code"`
		Msg           string `json:"msg"`
		URL           string `json:"url"`
		Title         string `json:"title"`
		Content       string `json:"content"`
		ContentType   string `json:"content_type"`
		ContentLength int    `json:"content_length"`
		Truncated     bool   `json:"truncated"`
		StatusCode    int    `json:"status_code"`
	}
	if err := c.postAgentTool(ctx, req.Account, agentToolWebFetchPath, body, &parsed); err != nil {
		return WebFetchResponse{}, err
	}
	if parsed.Code != 0 {
		return WebFetchResponse{}, fmt.Errorf("webfetch failed (code %d): %s", parsed.Code, firstNonEmpty(parsed.Msg, "error"))
	}
	return WebFetchResponse{
		Object:        "web.fetch",
		URL:           firstNonEmpty(parsed.URL, req.URL),
		Title:         parsed.Title,
		Content:       parsed.Content,
		ContentType:   parsed.ContentType,
		ContentLength: parsed.ContentLength,
		Truncated:     parsed.Truncated,
		StatusCode:    parsed.StatusCode,
	}, nil
}

func (c *Client) AgenticSearch(ctx context.Context, acc config.Account, query string, onDelta func(string)) (AgenticSearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return AgenticSearchResult{}, fmt.Errorf("query is required")
	}
	bizVia := "public"
	if acc.EnterpriseID != "" {
		bizVia = "internal"
	}
	payload, _ := json.Marshal(map[string]any{
		"query":       query,
		"search_mode": 2,
		"stream":      true,
		"biz_via":     bizVia,
	})
	endpoint := ResolveBaseURL(acc.Product, acc.Site) + agentToolAgenticSearchPath
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return AgenticSearchResult{}, err
	}
	h := BuildHeaders(acc, endpoint, "")
	h.Set("Accept", "text/event-stream")
	httpReq.Header = h

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return AgenticSearchResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		code, msg := parseResponseError(resp, raw)
		return AgenticSearchResult{}, &UpstreamError{Status: resp.StatusCode, Code: code, Message: msg}
	}

	var buf strings.Builder
	var finalContent string
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), maxSSELineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		rest, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data := strings.TrimSpace(rest)
		if data == "" || data == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			continue
		}
		evType := fmtString(m["type"])
		delta := fmtString(m["delta"])
		if delta == "" {
			delta = fmtString(m["content"])
		}
		if evType == "synthesis_delta" && delta != "" {
			buf.WriteString(delta)
			if onDelta != nil {
				onDelta(delta)
			}
		} else if (evType == "done" || evType == "synthesis_done") && delta != "" {
			finalContent = delta
		}
	}
	if err := scanner.Err(); err != nil {
		return AgenticSearchResult{}, err
	}
	if finalContent == "" {
		finalContent = buf.String()
	}
	if strings.TrimSpace(finalContent) == "" {
		return AgenticSearchResult{}, fmt.Errorf("agentic search returned empty synthesis")
	}
	return AgenticSearchResult{Content: finalContent}, nil
}

func (c *Client) postAgentTool(ctx context.Context, acc config.Account, path string, body any, out any) error {
	if !config.SupportsSearch(acc.Product) {
		return fmt.Errorf("unsupported_feature: channel does not support search")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	endpoint := ResolveBaseURL(acc.Product, acc.Site) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	h := BuildHeaders(acc, endpoint, "")
	h.Set("Accept", "application/json")
	req.Header = h

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, msg := parseResponseError(resp, raw)
		return &UpstreamError{Status: resp.StatusCode, Code: code, Message: msg, RetryAfter: resp.Header.Get("Retry-After")}
	}
	return json.Unmarshal(raw, out)
}
