package upstream

import (
	"buddy-gateway/internal/config"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkBuddyCreditLots(t *testing.T) {
	// Same fields as domestic and global billing responses, no real account data.
	var input map[string]any
	err := json.Unmarshal([]byte(`{"data":{"Response":{"Data":{"TotalCount":5,"Accounts":[
    {"PackageName":"Free Plan Subscription","CapacityType":4,"CycleCapacityRemainPrecise":445,"DeductionEndTime":2057998357000,"CycleEndTime":"2026-12-31 23:59:59","SlicePeriodUsageDetails":[{"SlicePeriodCapacityRemainPrecise":"12.12","SlicePeriodCapacitySize":20}]},
    {"CapacityType":1,"PackageName":"Bonus Pack","CapacityRemain":5,"DeductionEndTime":1798971157000},
    {"CapacityType":1,"CycleCapacityRemainPrecise":0.75,"AccountAttributes":[{"Key":"grantSource","Value":"daily_checkin"},{"Key":"payerUin","Value":"sensitive"}],"DeductionEndTime":1798511609},
    {"CapacityType":1,"CapacityRemain":0,"ExpiredTime":"2026-10-01 00:00:00"},
    {"CapacityType":1,"CapacityRemain":2,"AccountAttributes":[{"Key":"grantSource","Value":"workbuddy_invite_test"}],"DeductionEndTime":"9999-99-99 99:99:99"}
    ]}}}}`), &input)
	if err != nil {
		t.Fatal(err)
	}
	c := parseCredits(input, config.CreditsSnapshot{UpdatedAt: 1})
	if c.Incomplete || c.PackageNum != 5 || len(c.Lots) != 4 || c.Remaining == nil || *c.Remaining != 19.87 || c.UpdatedAt != 1 {
		t.Fatalf("%+v", c)
	}
	a, b, d, e := c.Lots[0], c.Lots[1], c.Lots[2], c.Lots[3]
	if a.Source != "每日签到" || a.ExpiresAt != 1798511609000 || b.Source != "赠送包" || b.ExpiresAt != 1798971157000 || d.ExpiresAt != 0 || d.CycleEnd != creditTime("2026-12-31T15:59:59Z") || d.CycleEnd == 0 || e.Source != "邀请奖励" || e.ExpiresAt != 0 {
		t.Fatal(c.Lots)
	}
	raw, _ := json.Marshal(c)
	if strings.Contains(string(raw), "sensitive") {
		t.Error("leaked upstream attributes")
	}
}
func TestCreditLotsIncompleteAndLegacy(t *testing.T) {
	data := map[string]any{"Accounts": []any{map[string]any{"CapacityType": 1, "CapacityRemain": 100, "CycleEndTime": "2027-03-01 00:00:00"}}, "TotalCount": 3}
	for _, p := range []map[string]any{data, {"data": data}} {
		c := parseCredits(p, config.CreditsSnapshot{})
		if !c.Incomplete || len(c.Lots) != 1 || c.Lots[0].Source != "来源未知" || c.Lots[0].ExpiresAt != 0 {
			t.Fatal(c)
		}
	}
	if c := parseCredits(nil, config.CreditsSnapshot{}); c.Remaining != nil || len(c.Lots) != 0 {
		t.Fatal(c)
	}
	data["Accounts"] = []any{map[string]any{"CapacityRemain": -1}}
	if c := parseCredits(data, config.CreditsSnapshot{}); !c.Unlimited || c.Remaining != nil {
		t.Fatal(c)
	}
}
