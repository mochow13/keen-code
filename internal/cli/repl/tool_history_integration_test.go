package repl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/mochow13/keen-code/internal/agentcore"
	"github.com/mochow13/keen-code/internal/app"
	reploutput "github.com/mochow13/keen-code/internal/cli/repl/output"
	replstream "github.com/mochow13/keen-code/internal/cli/repl/stream"
	"github.com/mochow13/keen-code/internal/config"
	"github.com/mochow13/keen-code/internal/llm"
	"github.com/mochow13/keen-code/internal/llm/providerconfig"
)

func TestInteractiveFailedToolPreservesNextTurnPrefix(t *testing.T) {
	var requests []struct {
		Messages []json.RawMessage `json:"messages"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(400)
			return
		}
		requests = append(requests, request)
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requests) == 1 {
			fmt.Fprint(w, "data: {\"id\":\"chunk\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_missing\",\"type\":\"function\",\"function\":{\"name\":\"missing_tool\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"id\":\"chunk\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := llm.NewOpenAICompatibleClient(&providerconfig.ClientConfig{Provider: providerconfig.Provider(config.ProviderDeepSeek), Model: "test", APIKey: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	workingDir := t.TempDir()
	handler := replstream.NewStreamHandler(nil)
	handler.Start(make(<-chan agentcore.StreamEvent), "")
	m := replModel{stream: streamState{handler: handler}, width: 80, agentCore: newAgentCore(client, workingDir), output: reploutput.NewOutputBuilder(80, "")}
	m.turn = &app.Turn{}
	m.turn.ConfigureMemory(workingDir, true)
	events, err := m.agentCore.Submit(context.Background(), "", "first", nil)
	if err != nil {
		t.Fatal(err)
	}
	for event := range events {
		switch event.Type {
		case agentcore.StreamEventTypeToolEnd:
			m.handleToolEnd(event.ToolCall)
		case agentcore.StreamEventTypeChunk:
			handler.HandleChunk(event.Content)
		case agentcore.StreamEventTypeError:
			t.Fatalf("first turn: %v", event.Error)
		}
	}
	m.handleLLMDone()
	events, err = m.agentCore.Submit(context.Background(), "", "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	for event := range events {
		if event.Type == agentcore.StreamEventTypeError {
			t.Fatalf("second turn: %v", event.Error)
		}
	}
	if len(requests) != 3 {
		t.Fatalf("got %d requests, want 3", len(requests))
	}
	continuation, next := requests[1].Messages, requests[2].Messages
	if len(next) != len(continuation)+2 {
		t.Fatalf("message counts: continuation=%d next=%d", len(continuation), len(next))
	}
	for i := range continuation {
		var want, got any
		if err := json.Unmarshal(continuation[i], &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(next[i], &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("prefix message %d differs:\ncontinuation: %s\nnext: %s", i, continuation[i], next[i])
		}
	}
	if !json.Valid(continuation[len(continuation)-1]) {
		t.Fatal("invalid tool result")
	}
	t.Logf("retained tool result: %s", continuation[len(continuation)-1])
}
