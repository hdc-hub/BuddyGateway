package router

import (
	"context"
	"fmt"
	"strings"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

type ProbeOutcome struct {
	AccountID  string `json:"accountId"`
	ModelID    string `json:"modelId"`
	Status     string `json:"status"`
	StatusText string `json:"statusText"`
	LatencyMs  int64  `json:"latencyMs"`
}

// ProbeModels runs a tiny real request against each candidate chat model of a
// channel (or a single model when onlyModel != ""), and persists the result.
// It is manually triggered from the UI, never automatic.
func (r *Router) ProbeModels(ctx context.Context, product, onlyModel string) ([]ProbeOutcome, error) {
	product = config.NormalizeProduct(product)

	// Refuse to probe a channel whose credits are exhausted: every request would
	// fail with 14018 and pollute the status table.
	var usableAccounts []config.Account
	for _, acc := range r.Store.Accounts() {
		if !acc.Enabled || acc.Product != product {
			continue
		}
		if acc.Credits.Remaining != nil && *acc.Credits.Remaining <= 0 && !acc.Credits.Unlimited {
			continue
		}
		usableAccounts = append(usableAccounts, acc)
	}
	if len(usableAccounts) == 0 {
		return nil, fmt.Errorf("该渠道额度已耗尽或没有可用账号，无法探测；请充值后再试")
	}

	var targets []struct {
		acc   config.Account
		model config.ModelInfo
	}
	for _, acc := range usableAccounts {
		for _, m := range acc.Models {
			if IsMediaModel(m) || IsExcludedForProduct(product, m) {
				continue
			}
			if onlyModel != "" && !strings.EqualFold(m.ID, onlyModel) {
				continue
			}
			targets = append(targets, struct {
				acc   config.Account
				model config.ModelInfo
			}{acc, m})
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("no candidate models to probe for %s", product)
	}

	out := make([]ProbeOutcome, 0, len(targets))
	for i, t := range targets {
		if ctx.Err() != nil {
			break
		}
		// Throttle: avoid hammering the upstream and tripping rate limits.
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(400 * time.Millisecond):
			}
		}
		acc := r.ensureFreshToken(ctx, t.acc)
		started := time.Now()

		effort := r.DefaultEffort(acc.ID, t.model.ID)
		st, err := r.probeOne(ctx, acc, t.model.ID, effort)
		// Some models reject the implicit/default reasoning effort with 11150;
		// retry with a supported explicit effort before declaring them unusable.
		if err != nil && strings.Contains(err.Error(), "11150") {
			for _, alt := range []string{"high", "low"} {
				if alt == effort {
					continue
				}
				if st2, err2 := r.probeOne(ctx, acc, t.model.ID, alt); err2 == nil {
					st, err = st2, nil
					break
				}
			}
		}

		if err != nil {
			st = config.ModelStatus{
				Available: false,
				Reason:    classifyProbeError(err),
				CheckedAt: time.Now().UnixMilli(),
				Detail:    truncateStr(err.Error(), 200),
			}
		}
		_ = r.Store.SetModelStatus(acc.ID, t.model.ID, st)

		status, text := probeDisplay(st)
		out = append(out, ProbeOutcome{
			AccountID:  acc.ID,
			ModelID:    t.model.ID,
			Status:     status,
			StatusText: text,
			LatencyMs:  time.Since(started).Milliseconds(),
		})
	}
	return out, nil
}

func (r *Router) probeOne(ctx context.Context, acc config.Account, modelID, effort string) (config.ModelStatus, error) {
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := r.Upstream.Chat(pctx, upstream.ChatRequest{
		Account:         acc,
		Model:           modelID,
		Messages:        []map[string]any{{"role": "user", "content": "Reply with just: OK"}},
		MaxTokens:       16,
		ReasoningEffort: effort,
		Desensitize:     r.Store.Config().Desensitize,
	}, nil)
	if err != nil {
		return config.ModelStatus{}, err
	}
	return config.ModelStatus{
		Available: true,
		Reason:    "ok",
		CheckedAt: time.Now().UnixMilli(),
	}, nil
}

// classifyProbeError separates permanent unavailability (model gone / no access)
// from transient conditions (rate limit, network, provider hiccup). Only the
// former should hide a model from the usable list.
func classifyProbeError(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "11102") || strings.Contains(msg, "service info not found") ||
		strings.Contains(msg, "not_found") || strings.Contains(msg, "model not") ||
		strings.Contains(msg, "unsupported"):
		return "unsupported"
	case strings.Contains(msg, "11150") || strings.Contains(msg, "reasoning effort"):
		return "unsupported"
	// 11158: the model exists but the account's plan/user type cannot use it.
	case strings.Contains(msg, "11158") || strings.Contains(msg, "not allowed for user"):
		return "unsupported"
	// QwenWork reports a tier that the current plan does not include with this
	// message (HTTP 403 or an in-stream error).
	case strings.Contains(msg, "model is not available for this user"):
		return "unsupported"
	case strings.Contains(msg, "14018") || strings.Contains(msg, "credits exhausted") ||
		strings.Contains(msg, "quota") || strings.Contains(msg, "insufficient") || strings.Contains(msg, "402"):
		return "quota"
	case strings.Contains(msg, "429") || strings.Contains(msg, "rate") || strings.Contains(msg, "6004"):
		return "rate_limited"
	case strings.Contains(msg, "11134") || strings.Contains(msg, "temporarily unavailable") ||
		strings.Contains(msg, "500") || strings.Contains(msg, "502") || strings.Contains(msg, "503"):
		return "network"
	case strings.Contains(msg, "transport") || strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "network") || strings.Contains(msg, "eof") || strings.Contains(msg, "canceled"):
		return "network"
	default:
		// Unknown failures are treated as transient so we never hide a model by accident.
		return "network"
	}
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
