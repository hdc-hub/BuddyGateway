package protocol

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

func rejectQwenMediaSearch(w http.ResponseWriter, r *http.Request, feature string) bool {
	if ChannelFromPath(r.URL.Path) != config.ProductQwenWork {
		return false
	}
	writeOpenAIError(w, http.StatusBadRequest, "unsupported_feature",
		feature+" is not supported on the qwenwork channel")
	return true
}

// HandleImageGenerations serves POST /v1/images/generations.
func (h *Handler) HandleImageGenerations(w http.ResponseWriter, r *http.Request) {
	if rejectQwenMediaSearch(w, r, "image generation") {
		return
	}
	started := time.Now()
	raw, err := readBodyLimited(r, 16<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
		return
	}
	var req struct {
		Model          string `json:"model"`
		Prompt         string `json:"prompt"`
		ResponseFormat string `json:"response_format"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "prompt is required")
		return
	}

	sel, err := h.channelSelect(r.Context(), r, req.Model, true)
	if err != nil {
		recordLog(h.Logs, LogEntry{
			Protocol: "images", Method: r.Method, Path: r.URL.Path, Model: req.Model,
			Status: http.StatusServiceUnavailable, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		return
	}

	res, err := h.Router.Upstream.Image(r.Context(), upstream.ImageRequest{
		Account: sel.Account,
		Model:   sel.UpstreamModel,
		Prompt:  req.Prompt,
	})
	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "images", Method: r.Method, Path: r.URL.Path, Model: req.Model,
			Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
			Status: st, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, "upstream_error", err.Error())
		return
	}

	data := buildImageData(res.URLs, req.ResponseFormat)
	recordLog(h.Logs, LogEntry{
		Protocol: "images", Method: r.Method, Path: r.URL.Path, Model: req.Model,
		Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
		Status: http.StatusOK, LatencyMs: time.Since(started).Milliseconds(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"created": res.Created,
		"data":    data,
	})
}

// HandleImageEdits serves POST /v1/images/edits (supports both multipart/form-data and JSON).
func (h *Handler) HandleImageEdits(w http.ResponseWriter, r *http.Request) {
	if rejectQwenMediaSearch(w, r, "image editing") {
		return
	}
	started := time.Now()
	var (
		model          string
		prompt         string
		responseFormat string
		imageURLs      []string
		imageData      []string
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid multipart form: "+err.Error())
			return
		}
		model = r.FormValue("model")
		prompt = r.FormValue("prompt")
		responseFormat = r.FormValue("response_format")
		if r.MultipartForm != nil {
			for _, field := range []string{"image", "image[]"} {
				for _, fh := range r.MultipartForm.File[field] {
					f, err := fh.Open()
					if err != nil {
						continue
					}
					b, err := io.ReadAll(io.LimitReader(f, 16<<20))
					_ = f.Close()
					if err == nil && len(b) > 0 {
						mimeType := http.DetectContentType(b)
						imageData = append(imageData, fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(b)))
					}
				}
			}
		}
	} else {
		raw, err := readBodyLimited(r, 32<<20)
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
			return
		}
		var req struct {
			Model          string   `json:"model"`
			Prompt         string   `json:"prompt"`
			ResponseFormat string   `json:"response_format"`
			ImageURL       []string `json:"image_url"`
			ImageData      []string `json:"image_data"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
			return
		}
		model = req.Model
		prompt = req.Prompt
		responseFormat = req.ResponseFormat
		imageURLs = req.ImageURL
		imageData = req.ImageData
	}

	if strings.TrimSpace(prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "prompt is required")
		return
	}
	if len(imageURLs) == 0 && len(imageData) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "at least one image is required")
		return
	}

	sel, err := h.channelSelect(r.Context(), r, model, true)
	if err != nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		return
	}

	res, err := h.Router.Upstream.Image(r.Context(), upstream.ImageRequest{
		Account:   sel.Account,
		Model:     sel.UpstreamModel,
		Prompt:    prompt,
		ImageURLs: imageURLs,
		ImageData: imageData,
	})
	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "images", Method: r.Method, Path: r.URL.Path, Model: model,
			Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
			Status: st, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, "upstream_error", err.Error())
		return
	}

	recordLog(h.Logs, LogEntry{
		Protocol: "images", Method: r.Method, Path: r.URL.Path, Model: model,
		Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
		Status: http.StatusOK, LatencyMs: time.Since(started).Milliseconds(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"created": res.Created,
		"data":    buildImageData(res.URLs, responseFormat),
	})
}

func buildImageData(urls []string, responseFormat string) []map[string]any {
	out := make([]map[string]any, 0, len(urls))
	wantB64 := strings.EqualFold(strings.TrimSpace(responseFormat), "b64_json")
	for _, u := range urls {
		if wantB64 {
			if resp, err := http.Get(u); err == nil {
				b, rErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
				_ = resp.Body.Close()
				if rErr == nil && len(b) > 0 {
					out = append(out, map[string]any{"b64_json": base64.StdEncoding.EncodeToString(b)})
					continue
				}
			}
		}
		out = append(out, map[string]any{"url": u})
	}
	return out
}

// HandleSearch serves POST /v1/search (official upstream /agenttool/v1/search).
func (h *Handler) HandleSearch(w http.ResponseWriter, r *http.Request) {
	if rejectQwenMediaSearch(w, r, "web search") {
		return
	}
	started := time.Now()
	raw, err := readBodyLimited(r, 4<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
		return
	}
	var req struct {
		Query          string   `json:"query"`
		MaxResults     int      `json:"max_results"`
		AllowedDomains []string `json:"allowed_domains"`
		BlockedDomains []string `json:"blocked_domains"`
		Freshness      string   `json:"freshness"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	sel, err := h.channelSelect(r.Context(), r, "", false)
	if err != nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		return
	}
	res, err := h.Router.Upstream.WebSearch(r.Context(), upstream.WebSearchRequest{
		Account:        sel.Account,
		Query:          req.Query,
		MaxResults:     req.MaxResults,
		AllowedDomains: req.AllowedDomains,
		BlockedDomains: req.BlockedDomains,
		Freshness:      req.Freshness,
	})
	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "search", Method: r.Method, Path: r.URL.Path, Model: "web_search",
			Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
			Status: st, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, "upstream_error", err.Error())
		return
	}
	recordLog(h.Logs, LogEntry{
		Protocol: "search", Method: r.Method, Path: r.URL.Path, Model: "web_search",
		Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
		Status: http.StatusOK, LatencyMs: time.Since(started).Milliseconds(),
	})
	writeJSON(w, http.StatusOK, res)
}

// HandleWebFetch serves POST /v1/webfetch (official upstream /agenttool/v1/webfetch).
func (h *Handler) HandleWebFetch(w http.ResponseWriter, r *http.Request) {
	if rejectQwenMediaSearch(w, r, "webfetch") {
		return
	}
	started := time.Now()
	raw, err := readBodyLimited(r, 4<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
		return
	}
	var req struct {
		URL            string `json:"url"`
		Prompt         string `json:"prompt"`
		Format         string `json:"format"`
		TimeoutSeconds int    `json:"timeout"`
		MaxLength      int    `json:"max_length"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	sel, err := h.channelSelect(r.Context(), r, "", false)
	if err != nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		return
	}
	res, err := h.Router.Upstream.WebFetch(r.Context(), upstream.WebFetchRequest{
		Account:        sel.Account,
		URL:            req.URL,
		Prompt:         req.Prompt,
		Format:         req.Format,
		TimeoutSeconds: req.TimeoutSeconds,
		MaxLength:      req.MaxLength,
	})
	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "webfetch", Method: r.Method, Path: r.URL.Path, Model: "webfetch",
			Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
			Status: st, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, "upstream_error", err.Error())
		return
	}
	recordLog(h.Logs, LogEntry{
		Protocol: "webfetch", Method: r.Method, Path: r.URL.Path, Model: "webfetch",
		Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
		Status: http.StatusOK, LatencyMs: time.Since(started).Milliseconds(),
	})
	writeJSON(w, http.StatusOK, res)
}

// HandleAgenticSearch serves POST /v1/agentic_search.
func (h *Handler) HandleAgenticSearch(w http.ResponseWriter, r *http.Request) {
	if rejectQwenMediaSearch(w, r, "agentic search") {
		return
	}
	started := time.Now()
	raw, err := readBodyLimited(r, 4<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
		return
	}
	var req struct {
		Query  string `json:"query"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	sel, err := h.channelSelect(r.Context(), r, "", false)
	if err != nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		return
	}

	var flusher http.Flusher
	headersSent := false
	var onDelta func(string)
	if req.Stream {
		onDelta = func(delta string) {
			if !headersSent {
				flusher = setupSSEHeaders(w)
				headersSent = true
			}
			writeSSEData(w, flusher, map[string]any{"type": "delta", "delta": delta})
		}
	}

	res, err := h.Router.Upstream.AgenticSearch(r.Context(), sel.Account, req.Query, onDelta)
	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "search", Method: r.Method, Path: r.URL.Path, Model: "agentic_search",
			Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
			Status: st, Stream: req.Stream, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		if !headersSent {
			writeOpenAIError(w, st, "upstream_error", err.Error())
		}
		return
	}

	recordLog(h.Logs, LogEntry{
		Protocol: "search", Method: r.Method, Path: r.URL.Path, Model: "agentic_search",
		Product: sel.Product, AccountLabel: sel.Account.Label, AccountID: sel.Account.ID,
		Status: http.StatusOK, Stream: req.Stream, LatencyMs: time.Since(started).Milliseconds(),
	})
	if req.Stream {
		if !headersSent {
			flusher = setupSSEHeaders(w)
		}
		writeSSEData(w, flusher, map[string]any{"type": "done", "content": res.Content})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object":  "agentic_search.result",
		"query":   req.Query,
		"content": res.Content,
	})
}
