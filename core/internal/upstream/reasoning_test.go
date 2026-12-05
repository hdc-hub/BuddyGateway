package upstream

import "testing"

func TestApplyReasoningPreservesMedium(t *testing.T) {
	body := map[string]any{}
	applyReasoning(body, "", nil, "medium")
	if got := body["reasoning_effort"]; got != "medium" {
		t.Fatalf("default medium: got %v, want medium", got)
	}

	body = map[string]any{}
	applyReasoning(body, "medium", nil, "")
	if got := body["reasoning_effort"]; got != "medium" {
		t.Fatalf("explicit medium: got %v, want medium", got)
	}

	body = map[string]any{}
	applyReasoning(body, "minimal", nil, "")
	if got := body["reasoning_effort"]; got != "low" {
		t.Fatalf("minimal: got %v, want low", got)
	}

	body = map[string]any{}
	applyReasoning(body, "xhigh", nil, "")
	if got := body["reasoning_effort"]; got != "high" {
		t.Fatalf("xhigh: got %v, want high", got)
	}

	body = map[string]any{}
	applyReasoning(body, "none", nil, "")
	if _, ok := body["reasoning_effort"]; ok {
		t.Fatalf("none should not force reasoning_effort")
	}
}
