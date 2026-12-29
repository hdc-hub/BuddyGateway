package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
)

// FetchCredits queries the official billing endpoint for an account's remaining credits.
func (c *Client) FetchCredits(ctx context.Context, acc config.Account) config.CreditsSnapshot {
	snap := config.CreditsSnapshot{UpdatedAt: time.Now().UnixMilli()}
	if acc.BearerToken == "" {
		snap.LastError = "missing token"
		return snap
	}
	if p := config.NormalizeProduct(acc.Product); p == config.ProductQwenWork || p == config.ProductQwenWorkIntl {
		return c.FetchQwenCredits(ctx, acc)
	}
	endpoint := auth.PortalBaseURL(acc.Site) + "/billing/meter/get-user-resource"
	body := map[string]any{
		"PageNumber":      1,
		"PageSize":        200,
		"ProductCode":     "p_tcaca",
		"Status":          []int{0, 3},
		"OnlyValidPeriod": true,
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+acc.BearerToken)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if acc.EnterpriseID != "" {
		req.Header.Set("X-Enterprise-Id", acc.EnterpriseID)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		snap.LastError = err.Error()
		return snap
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, msg := parseResponseError(resp, raw)
		snap.LastError = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg)
		return snap
	}

	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		snap.LastError = "invalid json"
		return snap
	}
	if code := int(asFloat(payload["code"])); code != 0 {
		snap.LastError = firstNonEmpty(fmtString(payload["msg"]), fmtString(payload["message"]), fmt.Sprintf("code %d", code))
		return snap
	}

	return parseCredits(payload, snap)
}

func parseCredits(payload map[string]any, snap config.CreditsSnapshot) config.CreditsSnapshot {
	data, _ := payload["data"].(map[string]any)
	response, _ := data["Response"].(map[string]any)
	nested, _ := response["Data"].(map[string]any)
	var items []any
	for _, container := range []map[string]any{nested, data, payload} {
		if items = digSlice(container, "Accounts"); items != nil {
			count := container["TotalCount"]
			snap.Incomplete = asFloat(count) > float64(len(items)) || (count == nil && len(items) >= 200)
			break
		}
	}
	var remaining, total, used float64
	unlimited := false
	hasBalance := false
	for _, rawItem := range items {
		item, _ := rawItem.(map[string]any)
		if item == nil {
			snap.Incomplete = true
			continue
		}
		capType := int(asFloat(firstKey(item, "CapacityType", "capacityType")))
		var left, size, usedAmt *float64
		if capType == 4 {
			if details, ok := item["SlicePeriodUsageDetails"].([]any); ok && len(details) > 0 {
				if sl, ok := details[0].(map[string]any); ok {
					left = optFloat(firstKey(sl, "SlicePeriodCapacityRemainPrecise", "SlicePeriodCapacityRemain"))
					size = optFloat(firstKey(sl, "SlicePeriodCapacitySizePrecise", "SlicePeriodCapacitySize"))
					usedAmt = optFloat(firstKey(sl, "SlicePeriodCapacityUsedPrecise", "SlicePeriodCapacityUsed"))
				}
			}
		}
		if left == nil && size == nil && usedAmt == nil {
			left = optFloat(firstKey(item, "CycleCapacityRemainPrecise", "CycleCapacityRemain", "CapacityRemainPrecise", "CapacityRemain"))
			size = optFloat(firstKey(item, "CycleCapacitySizePrecise", "CycleCapacitySize", "CapacitySizePrecise", "CapacitySize"))
			usedAmt = optFloat(firstKey(item, "CycleCapacityUsedPrecise", "CycleCapacityUsed", "CapacityUsedPrecise", "CapacityUsed"))
		}
		if (size != nil && *size == -1) || (left != nil && *left == -1) {
			unlimited = true
		}
		if left == nil {
			snap.Incomplete = true
		}
		if left != nil && *left >= 0 {
			hasBalance = true
			remaining += *left
			if *left > 0 {
				snap.Lots = append(snap.Lots, creditLot(item, *left, capType))
			}
		}
		if size != nil && *size >= 0 {
			total += *size
		}
		if usedAmt != nil && *usedAmt >= 0 {
			used += *usedAmt
		} else if left != nil && size != nil && *size >= 0 && *left >= 0 {
			used += math.Max(0, *size-*left)
		}
	}

	sort.SliceStable(snap.Lots, func(i, j int) bool {
		a, b := snap.Lots[i].ExpiresAt, snap.Lots[j].ExpiresAt
		return a > 0 && (b == 0 || a < b)
	})
	snap.Unlimited = unlimited
	snap.PackageNum = len(items)
	if !unlimited {
		r := math.Round(remaining*100) / 100
		t := math.Round(total*100) / 100
		u := math.Round(used*100) / 100
		// Missing balances must not disable every paid model.
		if hasBalance {
			snap.Remaining = &r
		}
		snap.Total = &t
		snap.Used = &u
	}
	return snap
}

func digSlice(m map[string]any, keys ...string) []any {
	var cur any = m
	for _, k := range keys {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = cm[k]
	}
	arr, _ := cur.([]any)
	return arr
}

func firstKey(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func optFloat(v any) *float64 {
	if v == nil {
		return nil
	}
	f := asFloat(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// DeductionEndTime is an absolute timestamp. A subscription's cycle boundary
// describes its current allowance, not the end of the subscription.
func creditLot(item map[string]any, remaining float64, capacityType int) config.CreditLot {
	lot := config.CreditLot{Remaining: remaining, Source: "来源未知"}
	name, _ := item["PackageName"].(string)
	switch strings.TrimSpace(name) {
	case "Bonus Pack":
		lot.Source = "赠送包"
	case "Free Plan Subscription", "Buddy AI个人体验版":
		lot.Source = "体验版套餐"
	default:
		if name != "" && len([]rune(name)) <= 48 && !strings.ContainsAny(name, "\r\n\t") {
			lot.Source = name
		}
	}
	for _, attr := range digSlice(item, "AccountAttributes") {
		kv, _ := attr.(map[string]any)
		if kv["Key"] != "grantSource" {
			continue
		}
		src, _ := kv["Value"].(string)
		switch {
		case src == "daily_checkin":
			lot.Source = "每日签到"
		case strings.HasPrefix(src, "workbuddy_invite_"):
			lot.Source = "邀请奖励"
		}
	}
	if capacityType == 1 {
		lot.ExpiresAt = creditTime(item["DeductionEndTime"])
		if end := creditTime(item["ExpiredTime"]); end > 0 && (lot.ExpiresAt == 0 || end < lot.ExpiresAt) {
			lot.ExpiresAt = end
		}
	} else {
		lot.CycleEnd = creditTime(item["CycleEndTime"])
	}
	return lot
}

// Both portals' unzoned cycle times correspond to UTC+8 in the billing response.
func creditTime(v any) int64 {
	if s, ok := v.(string); ok {
		if d, err := time.Parse(time.RFC3339, s); err == nil {
			v = d.UnixMilli()
		} else if d, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.FixedZone("UTC+8", 8*3600)); err == nil {
			v = d.UnixMilli()
		}
	}
	n := int64(asFloat(v))
	if n >= 946684800 && n < 4102444800 {
		n *= 1000
	}
	if n < 946684800000 || n >= 4102444800000 {
		return 0
	}
	return n
}
