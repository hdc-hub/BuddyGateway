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

type ProbeProgress struct {
	Total    int
	Done     int
	Success  int
	Attempts int
	Model    string
}

type ProbeTask struct {
	Model    string
	Accounts []string
}

// Re-probing ignores stale probe outcomes. Live account and model eligibility still apply.
func canProbe(a config.Account, m config.ModelInfo) bool {
	status, _ := availability(a, m, config.ModelStatus{}, time.Now().UnixMilli())
	return !IsMediaModel(m) && !IsExcludedForProduct(a.Product, m) && status != "unavailable"
}

func (r *Router) PlanProbe(product, only string, full bool) []ProbeTask {
	policy := r.Store.Schedule(product)
	ids := policy.Order
	if policy.Mode != config.Balanced {
		first := policy.Current
		if policy.Mode == config.Manual {
			first = policy.Primary
		}
		for i, id := range ids {
			if id != first {
				continue
			}
			if policy.Mode == config.Sequential {
				ids = append(ids[i:], ids[:i]...)
			} else {
				copy(ids[1:i+1], ids[:i])
				ids[0] = first
			}
			break
		}
	}
	var tasks []ProbeTask
	byModel := map[string]int{}
	for _, id := range ids {
		a, ok := r.Store.GetAccount(id)
		if !ok || a.Product != product {
			continue
		}
		seen := map[string]bool{}
		for _, m := range a.Models {
			if seen[m.ID] || !canProbe(a, m) || (only != "" && !strings.EqualFold(only, m.ID)) {
				continue
			}
			seen[m.ID] = true
			idx, exists := byModel[m.ID]
			if !exists || full {
				idx = len(tasks)
				tasks = append(tasks, ProbeTask{Model: m.ID})
				byModel[m.ID] = idx
			}
			tasks[idx].Accounts = append(tasks[idx].Accounts, id)
		}
	}
	return tasks
}

func (r *Router) ProbeModels(ctx context.Context, product, only string) ([]ProbeOutcome, error) {
	return r.RunProbe(ctx, r.PlanProbe(product, only, false), func(ProbeProgress) {})
}
func (r *Router) RunProbe(ctx context.Context, tasks []ProbeTask, progress func(ProbeProgress)) ([]ProbeOutcome, error) {
	if len(tasks) == 0 {
		return nil, fmt.Errorf("当前没有可探测的账号和模型")
	}
	var out []ProbeOutcome
	batch := map[string]map[string]config.ModelStatus{}
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := r.Store.SaveProbes(batch)
		clear(batch)
		return err
	}
	state := ProbeProgress{Total: len(tasks)}
	for _, task := range tasks {
		if ctx.Err() != nil {
			break
		}
		state.Model = task.Model
		progress(state)
		for _, id := range task.Accounts {
			if ctx.Err() != nil {
				break
			}
			a, ok := r.Store.GetAccount(id)
			if !ok {
				continue
			}
			m, ok := findAccountModel(a, task.Model)
			if !ok || !canProbe(a, m) {
				continue
			}
			if state.Attempts > 0 {
				select {
				case <-ctx.Done():
					continue
				case <-time.After(400 * time.Millisecond):
				}
			}
			acc := r.ensureFreshToken(ctx, a)
			start := time.Now()
			effort := r.DefaultEffort(id, task.Model)
			var st config.ModelStatus
			var err error
			for i, e := range []string{effort, "high", "low"} {
				if i > 0 && e == effort {
					continue
				}
				if ctx.Err() != nil {
					break
				}
				state.Attempts++
				progress(state)
				st, err = r.probeOne(ctx, acc, task.Model, e)
				if err == nil || !strings.Contains(err.Error(), "11150") {
					break
				}
			}
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				st = config.ModelStatus{Reason: classifyProbeError(err), CheckedAt: time.Now().UnixMilli()}
			}
			if batch[id] == nil {
				batch[id] = map[string]config.ModelStatus{}
			}
			batch[id][task.Model] = st
			status, label := probeDisplay(st)
			out = append(out, ProbeOutcome{id, task.Model, status, label, time.Since(start).Milliseconds()})
			if len(out)%10 == 0 {
				if err := flush(); err != nil {
					return out, err
				}
			}
			if st.Available {
				state.Success++
				break
			}
		}
		if ctx.Err() == nil {
			state.Done++
			progress(state)
		}
	}
	if err := flush(); err != nil {
		return out, err
	}
	return out, ctx.Err()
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

func (r *Router) CanTest(a config.Account, model string) bool {
	m, ok := findAccountModel(a, model)
	return ok && canProbe(a, m)
}
