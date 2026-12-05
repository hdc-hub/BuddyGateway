package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

const (
	imageGenerationsPath = "/v2/images/generations"
	imageEditsPath       = "/v2/images/edits"
)

type ImageRequest struct {
	Account   config.Account
	Model     string
	Prompt    string
	ImageURLs []string
	ImageData []string
}

type ImageResult struct {
	Created int64
	URLs    []string
	Usage   Usage
}

func (c *Client) Image(ctx context.Context, req ImageRequest) (ImageResult, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		if config.NormalizeProduct(req.Account.Product) == config.ProductWorkBuddy {
			model = "hunyuan-image-alpha"
		} else {
			model = "hy-image-3.5"
		}
	}
	path := imageGenerationsPath
	body := map[string]any{
		"model":  model,
		"prompt": req.Prompt,
	}
	if len(req.ImageURLs) > 0 || len(req.ImageData) > 0 {
		path = imageEditsPath
		if len(req.ImageURLs) > 0 {
			body["image_url"] = req.ImageURLs
		}
		if len(req.ImageData) > 0 {
			body["image_data"] = req.ImageData
		}
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return ImageResult{}, err
	}
	endpoint := ResolveBaseURL(req.Account.Product, req.Account.Site) + path
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return ImageResult{}, err
	}
	h := BuildHeaders(req.Account, endpoint, "")
	h.Set("Accept", "application/json, text/event-stream")
	httpReq.Header = h

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return ImageResult{}, fmt.Errorf("image request transport error: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return ImageResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, msg := parseErrorPayload(raw, resp.StatusCode)
		return ImageResult{}, &UpstreamError{
			Status:     resp.StatusCode,
			Code:       code,
			Message:    msg,
			RetryAfter: resp.Header.Get("Retry-After"),
		}
	}

	text := strings.TrimSpace(string(raw))
	if rest, ok := strings.CutPrefix(text, "data:"); ok {
		line, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
		text = strings.TrimSpace(line)
	}

	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Created int64 `json:"created"`
			Data    []struct {
				URL string `json:"url"`
			} `json:"data"`
			Usage map[string]any `json:"usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		return ImageResult{}, fmt.Errorf("invalid image response: %w", err)
	}
	if env.Code != 0 {
		return ImageResult{}, fmt.Errorf("upstream image error (code %d): %s", env.Code, firstNonEmpty(env.Msg, "failed"))
	}
	urls := make([]string, 0, len(env.Data.Data))
	for _, item := range env.Data.Data {
		if u := strings.TrimSpace(item.URL); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return ImageResult{}, fmt.Errorf("image response contained no url")
	}
	created := env.Data.Created
	if created <= 0 {
		created = time.Now().Unix()
	}
	return ImageResult{
		Created: created,
		URLs:    urls,
		Usage:   parseUsage(env.Data.Usage),
	}, nil
}
