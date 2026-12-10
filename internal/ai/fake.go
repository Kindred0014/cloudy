package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"unicode/utf8"
)

// FakeReply specifies text fragments and tool calls for one response.
type FakeReply struct {
	Text      []string
	ToolCalls []ToolCall
}

const (
	FakeInvalidKey          = "fake-invalid-key"
	FakeRateLimited         = "fake-rate-limited"
	FakeInsufficientBalance = "fake-insufficient-balance"
)

// NewFakeServer starts a loopback OpenAI-compatible service. Successful
// requests consume replies in order. The caller closes the server when done.
func NewFakeServer(replies ...FakeReply) *httptest.Server {
	var mu sync.Mutex
	next := 0
	return NewFakeServerFunc(func(Request) (FakeReply, bool) {
		mu.Lock()
		defer mu.Unlock()
		if next == len(replies) {
			return FakeReply{}, false
		}
		next++
		return replies[next-1], true
	})
}

// NewFakeServerFunc starts a loopback OpenAI-compatible service that answers
// each request with what reply makes of it: what a scripted list can't,
// for a program to be tried by hand. A reply it hasn't is a server error.
func NewFakeServerFunc(reply func(Request) (FakeReply, bool)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body fakeRequest
		if json.NewDecoder(r.Body).Decode(&body) != nil || !body.Stream {
			fakeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
		case FakeInvalidKey:
			fakeError(w, http.StatusUnauthorized, "invalid_api_key")
			return
		case FakeRateLimited:
			fakeError(w, http.StatusTooManyRequests, "rate_limit_exceeded")
			return
		case FakeInsufficientBalance:
			fakeError(w, http.StatusPaymentRequired, "insufficient_balance")
			return
		}
		answer, ok := reply(body.request())
		if !ok {
			fakeError(w, http.StatusInternalServerError, "no_scripted_reply")
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		send := func(delta object, finish any) {
			data, _ := json.Marshal(object{"choices": []object{{
				"index": 0, "delta": delta, "finish_reason": finish,
			}}})
			fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
		for _, text := range answer.Text {
			send(object{"content": text}, nil)
		}
		for index, call := range answer.ToolCalls {
			args := string(toolArguments(call))
			cut := len(args) / 2
			for cut > 0 && !utf8.RuneStart(args[cut]) {
				cut--
			}
			send(object{"tool_calls": []object{{"index": index, "id": call.ID, "type": "function",
				"function": object{"name": call.Name, "arguments": args[:cut]}}}}, nil)
			send(object{"tool_calls": []object{{"index": index,
				"function": object{"arguments": args[cut:]}}}}, nil)
		}
		finish := "stop"
		if len(answer.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		send(object{}, finish)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

// fakeRequest is as much of a chat completion request as a fake reads.
type fakeRequest struct {
	Stream   bool
	Messages []struct {
		Role       Role            `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"tool_call_id"`
		ToolCalls  []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	Tools []struct {
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
}

// request is the fake's request as a Request: its text parts joined, and
// a picture only counted.
func (f fakeRequest) request() Request {
	var r Request
	for _, m := range f.Messages {
		var text string
		var images [][]byte
		if json.Unmarshal(m.Content, &text) != nil {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			_ = json.Unmarshal(m.Content, &parts)
			for _, p := range parts {
				if p.Type == "text" {
					text += p.Text
				} else {
					images = append(images, nil)
				}
			}
		}
		if m.Role == "system" {
			r.System = text
			continue
		}
		msg := Message{Role: m.Role, Text: text, Images: images, ToolCallID: m.ToolCallID}
		for _, call := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
		}
		r.Messages = append(r.Messages, msg)
	}
	for _, t := range f.Tools {
		r.Tools = append(r.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: t.Function.Parameters})
	}
	return r
}

func fakeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(object{"error": object{"code": code}})
}
