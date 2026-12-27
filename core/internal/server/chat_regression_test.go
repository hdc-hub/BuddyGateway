package server_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/server"
)

const part = "data: " + `{"choices":[{"delta":{"content":"first"}}]}` + "\n\n"
const end = "data: [DONE]\n\n"
const chatBody = `{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`
const searchBody = `{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search"}],"stream":true}`

func requestFor(path, body string) *http.Request {
	req := httptest.NewRequest("POST", "/workbuddy/v1/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer sk-test-wb")
	return req
}
func addBackup(t *testing.T, p *server.ProxyServer, id string) {
	t.Helper()
	_, err := p.Router.Store.UpsertAccount(config.Account{ID: id, Product: config.ProductWorkBuddy, Enabled: true, BearerToken: id, Models: []config.ModelInfo{{ID: "glm-5.4"}}})
	if err != nil {
		t.Fatal(err)
	}
}
func TestFailoverOnlyBeforeOutput(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		first                      string
		status, wantCalls, wantLog int
	}{
		{"limited", "", 429, 2, 200}, {"busy", "", 503, 2, 200}, {"bad request", "", 400, 1, 400},
		{"truncated", part, 200, 1, 502},
		{"midstream limit", part + "data: {\"code\":6004}\n", 200, 1, 400},
		{"midstream rejection", part + "data: {\"code\":11128}\n", 200, 1, 400},
		{"both limited", "", 429, 2, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			p, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n == 1 || tc.name == "both limited" {
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.first)
					return
				}
				if r.Header.Get("Authorization") != "Bearer backup" {
					t.Errorf("unexpected alternate")
				}
				io.WriteString(w, part+end)
			})
			defer cleanup()
			addBackup(t, p, "backup")
			addBackup(t, p, "third")
			w := httptest.NewRecorder()
			p.BuildHandler().ServeHTTP(w, requestFor("chat/completions", chatBody))
			entries := p.Logs.Snapshot()
			if int(calls.Load()) != tc.wantCalls || len(entries) != 1 || entries[0].Status != tc.wantLog {
				t.Fatalf("calls=%d logs=%+v body=%s", calls.Load(), entries, w.Body.String())
			}
			if entries[0].Attempts != tc.wantCalls || entries[0].Initial == "" || (entries[0].SwitchReason != "") != (tc.wantCalls == 2) {
				t.Fatalf("trace: %+v", entries[0].DispatchTrace)
			}
			if tc.wantCalls == 2 && entries[0].AccountID != "backup" {
				t.Error("logged original account after switch")
			}
			if tc.wantLog != 200 && strings.Contains(w.Body.String(), `"finish_reason":"stop"`) {
				t.Error("unexpected successful stop")
			}
		})
	}
}

func TestSearchStreamsBeforeUpstreamFinishes(t *testing.T) {
	release := make(chan struct{})
	p, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, part)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, end)
	})
	defer cleanup()
	ts := httptest.NewServer(p.BuildHandler())
	defer ts.Close()
	defer close(release)
	client := &http.Client{Timeout: 3 * time.Second}
	req, _ := http.NewRequest("POST", ts.URL+"/workbuddy/v1/chat/completions", strings.NewReader(searchBody))
	req.Header.Set("Authorization", "Bearer sk-test-wb")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"content":"first"`) {
			return
		}
	}
	t.Fatalf("no early content: %v", sc.Err())
}

func TestSearchHidesIntermediateCalls(t *testing.T) {
	var rounds, queries atomic.Int32
	p, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agenttool/v1/search" {
			queries.Add(1)
			io.WriteString(w, `{"code":0,"results":[]}`)
			return
		}
		if rounds.Add(1) == 1 {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"internal","function":{"name":"__buddy_web_search__","arguments":"{\"query\":\"hello\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3}}`)
		} else {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4}}`)
		}
		io.WriteString(w, end)
	})
	defer cleanup()
	w := httptest.NewRecorder()
	p.BuildHandler().ServeHTTP(w, requestFor("chat/completions", searchBody))
	s := w.Body.String()
	if rounds.Load() != 2 || queries.Load() != 1 || strings.Contains(s, "__buddy") || !strings.Contains(s, "answer") || strings.Count(s, "[DONE]") != 1 || !strings.Contains(s, `"prompt_tokens":7`) {
		t.Fatalf("bad search stream %s", s)
	}
}

func TestInterleavedToolEvents(t *testing.T) {
	p, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, part)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"a\":"}},{"index":1,"id":"b","function":{"name":"write","arguments":"{\"b\":"}}]}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}},{"index":1,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`)
		io.WriteString(w, end)
	})
	defer cleanup()
	for _, path := range []string{"messages", "responses"} {
		body := chatBody
		if path == "responses" {
			body = `{"model":"glm-5.4","input":"hi","stream":true}`
		}
		w := httptest.NewRecorder()
		p.BuildHandler().ServeHTTP(w, requestFor(path, body))
		open := -1
		var args []string
		var done []any
		completed := false
		for _, line := range strings.Split(w.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var ev map[string]any
			if err := json.Unmarshal([]byte(line[6:]), &ev); err != nil {
				t.Fatal(err)
			}
			switch ev["type"] {
			case "content_block_start":
				if open != -1 {
					t.Fatal("overlapping blocks")
				}
				open = int(ev["index"].(float64))
			case "content_block_delta", "content_block_stop":
				if open != int(ev["index"].(float64)) {
					t.Fatal("write into closed block")
				}
				if ev["type"] == "content_block_stop" {
					open = -1
					continue
				}
				if arg, ok := ev["delta"].(map[string]any)["partial_json"].(string); ok {
					args = append(args, arg)
				}
			case "response.output_item.done":
				done = append(done, ev["item"])
			case "response.completed":
				completed = true
				if !reflect.DeepEqual(done, ev["response"].(map[string]any)["output"]) {
					t.Fatal("completed output differs from streamed items")
				}
			}
		}
		if path == "messages" && (open != -1 || !reflect.DeepEqual(args, []string{`{"a":1}`, `{"b":2}`})) {
			t.Fatalf("bad tool blocks %s", w.Body.String())
		}
		if path == "responses" && (!completed || len(done) != 3) {
			t.Fatalf("missing final items %s", w.Body.String())
		}
	}
}

func TestFailedSecondSearchRoundPreservesUsage(t *testing.T) {
	var rounds, queries atomic.Int32
	p, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agenttool/v1/search" {
			queries.Add(1)
			io.WriteString(w, `{"code":0,"results":[]}`)
			return
		}
		if rounds.Add(1) == 1 {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"internal","function":{"name":"__buddy_web_search__","arguments":"{\"query\":\"hello\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3}}`)
		} else {
			w.WriteHeader(502)
			return
		}
		io.WriteString(w, end)
	})
	defer cleanup()
	w := httptest.NewRecorder()
	p.BuildHandler().ServeHTTP(w, requestFor("chat/completions", searchBody))
	entries := p.Logs.Snapshot()
	if len(entries) != 1 || entries[0].PromptTokens != 3 || entries[0].Status != 502 {
		t.Fatal(entries)
	}
}
