package protocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQwenSearchRejectedBeforeSelection(t *testing.T) {
	h := Handler{}
	for _, ch := range []string{"qwenwork", "qwenwork-intl"} {
		for path, fn := range map[string]http.HandlerFunc{"messages": h.HandleAnthropicMessages, "responses": h.HandleOpenAIResponses, "chat/completions": h.HandleOpenAIChat} {
			req := httptest.NewRequest("POST", "/"+ch+"/v1/"+path, strings.NewReader(`{"model":"demo","input":"hi","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search","name":"web_search"}],"web_search_options":{}}`))
			w := httptest.NewRecorder()
			fn(w, req)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "unsupported_feature") {
				t.Fatalf("%s %s %d %s", ch, path, w.Code, w.Body.String())
			}
		}
	}
}
