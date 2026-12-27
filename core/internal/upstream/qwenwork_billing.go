package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"buddy-gateway/internal/config"
)

// qwenAccountPath returns the account context endpoint, which carries the
// plan name and the remaining quota.
const qwenAccountPath = "/api/v1/adapter/user/account-context?include=user,plan,quota,page,data_sharing"

// FetchQwenCredits reads the remaining quota from the QwenWork account context.
// The upstream reports only "remaining"; total/used are null on the basic plan.
func (c *Client) FetchQwenCredits(ctx context.Context, acc config.Account) config.CreditsSnapshot {
	snap := config.CreditsSnapshot{UpdatedAt: time.Now().UnixMilli()}
	if acc.BearerToken == "" {
		snap.LastError = "missing token"
		return snap
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qwenGatewayFor(acc.Product)+qwenAccountPath, nil)
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+acc.BearerToken)
	version, release := qwenClientVersions(acc.Product)
	req.Header.Set("User-Agent", "QwenWork/"+version)
	req.Header.Set("X-QwenWork-Version", version)
	req.Header.Set("X-QwenWork-Release-Version", release)
	req.Header.Set("X-QwenWork-Channel", "stable")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, msg := parseResponseError(resp, raw)
		snap.LastError = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg)
		return snap
	}

	var payload struct {
		Code string `json:"code"`
		Data struct {
			Quota struct {
				Total     *float64 `json:"total"`
				Used      *float64 `json:"used"`
				Remaining *float64 `json:"remaining"`
				Exceeded  bool     `json:"exceeded"`
			} `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		snap.LastError = "invalid account context"
		return snap
	}
	if payload.Code != "" && payload.Code != "ok" {
		snap.LastError = "upstream code " + payload.Code
		return snap
	}
	snap.Remaining = payload.Data.Quota.Remaining
	if payload.Data.Quota.Exceeded {
		zero := 0.0
		snap.Remaining = &zero
	}
	snap.Total = payload.Data.Quota.Total
	snap.Used = payload.Data.Quota.Used
	return snap
}
