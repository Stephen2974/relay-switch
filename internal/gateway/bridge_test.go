package gateway

import (
	"reflect"
	"strings"
	"testing"
)

func TestEmbeddedImageRoundTrip(t *testing.T) {
	original := object{"type": "image", "source": object{"type": "base64", "media_type": "image/png", "data": "YQ=="}}
	body := object{
		"messages":   array{object{"role": "user", "content": array{object{"type": "text", "text": "photo"}, original}}},
		"max_tokens": 45,
	}
	first := bridge{client: messages, upstream: responses}
	result, err := first.request(body, "vision")
	if err != nil {
		t.Fatal(err)
	}
	blocks := items(obj(items(result["input"])[0])["content"])
	if obj(blocks[1])["image_url"] != "data:image/png;base64,YQ==" || result["max_output_tokens"] != 45 {
		t.Fatal(result)
	}
	second := bridge{client: responses, upstream: messages, custom: map[string]bool{}}
	back, err := second.request(result, "vision")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body["messages"], back["messages"]) {
		t.Error(back)
	}
}

func TestInterleavedFreeFormAndFunctionTools(t *testing.T) {
	b := bridge{client: responses, upstream: chat, custom: map[string]bool{}}
	body := object{
		"input": "hello",
		"tools": array{
			object{"type": "custom", "name": "patch"},
			object{"type": "function", "name": "inspect", "parameters": object{"type": "object"}},
		},
		"tool_choice": object{"type": "custom", "name": "patch"},
	}
	request, err := b.request(body, "coder")
	if err != nil || !b.custom["patch"] || !strings.Contains(compact(request["tools"]), "additionalProperties") {
		t.Fatal(err, request)
	}
	r := newReply(&b, "primary", &usage{})
	// Parallel tool calls can deliver fragments in different orders.
	for _, chunk := range []object{
		{"index": 1, "id": "id1", "function": object{"name": "inspect", "arguments": `{"n":`}},
		{"index": 0, "id": "id0", "function": object{"name": "patch", "arguments": `{"input":`}},
		{"index": 1, "function": object{"arguments": "7}"}},
		{"index": 0, "function": object{"arguments": `"line\nbreak"}`}},
	} {
		if err := r.chatItem(object{"tool_calls": array{chunk}}); err != nil {
			t.Fatal(err)
		}
	}
	r.reason = "tool_calls"
	finished, err := r.render(false)
	if err != nil {
		t.Fatal(err)
	}
	output := items(finished["output"])
	if len(output) != 2 || obj(output[0])["type"] != "custom_tool_call" || obj(output[0])["input"] != "line\nbreak" ||
		obj(output[1])["call_id"] != "id1" || obj(output[1])["arguments"] != `{"n":7}` {
		t.Fatal(output)
	}
	body["input"] = append(output, object{"type": "custom_tool_call_output", "call_id": "id0", "output": "done"})
	history, err := b.request(body, "coder")
	if err != nil {
		t.Fatal(err)
	}
	if len(items(history["messages"])) != 2 || obj(items(history["messages"])[1])["tool_call_id"] != "id0" {
		t.Fatal(history)
	}
}

func TestInterruptedArgumentsAreNotExecutable(t *testing.T) {
	for _, client := range []string{responses, messages} {
		r := newReply(&bridge{client: client, upstream: chat}, "primary", &usage{})
		r.call(0, "id0", "write_file").args.WriteString(`{"name":`)
		r.reason = "tool_calls"
		if _, err := r.render(false); err == nil {
			t.Error("accepted malformed tool call")
		}
		r.reason = "length"
		result, err := r.render(false)
		if err != nil || strings.Contains(compact(result), "write_file") {
			t.Error("partial tool escaped")
		}
		if client == responses && result["status"] != "incomplete" {
			t.Error("missing incomplete marker")
		}
		if client == messages && result["stop_reason"] != "max_tokens" {
			t.Error("missing length marker")
		}
	}
}

func TestURLHandling(t *testing.T) {
	for _, tc := range []struct{ protocol, base, want string }{
		{chat, "https://example.org", "https://example.org/v1/chat/completions"},
		{chat, "https://example.org/api/v3/", "https://example.org/api/v3/chat/completions"},
		{responses, "https://example.org/v1/", "https://example.org/v1/responses"},
		{messages, "https://example.org/compat", "https://example.org/compat/v1/messages"},
		{messages, "http://localhost:4000/v1", "http://localhost:4000/v1/messages"},
		{chat, "http://example.org", ""},
		{chat, "https://user:pass@example.org", ""},
		{chat, "https://example.org/v1?key=hidden", ""},
		{chat, "https://example.org/v1#fragment", ""},
		{chat, "file:///path", ""},
	} {
		u := upstream{Provider: Provider{Protocol: tc.protocol, BaseURL: tc.base}}
		got, err := targetURL(u, "")
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s -> %s, error %v", tc.base, got, err)
		}
	}
}
