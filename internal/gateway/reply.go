package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

func newID(prefix string) string {
	var value [16]byte
	rand.Read(value[:])
	return prefix + "_" + hex.EncodeToString(value[:])
}

type usage struct {
	input, output int64
}

func (u *usage) read(payload object) {
	record := payload
	if v := obj(payload["response"]); v != nil {
		record = v
	}
	if v := obj(payload["message"]); v != nil {
		record = v
	}
	stats := obj(record["usage"])
	if stats == nil {
		stats = obj(record["usageMetadata"])
	}
	// Some streaming APIs send cumulative counters several times.
	for _, k := range []string{"prompt_tokens", "input_tokens", "promptTokenCount"} {
		if n := number(stats[k]); n > u.input && n < 1<<40 {
			u.input = n
		}
	}
	for _, k := range []string{"completion_tokens", "output_tokens", "candidatesTokenCount"} {
		if n := number(stats[k]); n > u.output && n < 1<<40 {
			u.output = n
		}
	}
}

func (u *usage) render(client string) object {
	if client == chat {
		return object{"prompt_tokens": u.input, "completion_tokens": u.output, "total_tokens": u.input + u.output}
	}
	value := object{"input_tokens": u.input, "output_tokens": u.output}
	if client == responses {
		value["total_tokens"] = u.input + u.output
		value["input_tokens_details"] = object{"cached_tokens": 0}
		value["output_tokens_details"] = object{"reasoning_tokens": 0}
	}
	return value
}

type toolCall struct {
	id, name, itemID string
	args             strings.Builder
}

func (c *toolCall) replaceArguments(raw string) {
	c.args.Reset()
	c.args.WriteString(raw)
}

func (c *toolCall) render(b *bridge) (object, error) {
	if c.name == "" || c.id == "" {
		return nil, errData
	}
	args := c.args.String()
	if args == "" {
		args = "{}"
	}
	parsed, err := parseObject([]byte(args))
	if err != nil {
		return nil, err
	}
	switch b.client {
	case chat:
		return chatCall(c.id, c.name, args), nil
	case messages:
		return object{"type": "tool_use", "id": c.id, "name": c.name, "input": parsed}, nil
	default:
		value := object{"id": c.itemID, "call_id": c.id, "name": c.name, "status": "completed"}
		if b.custom[c.name] {
			input, ok := parsed["input"].(string)
			if !ok {
				return nil, errData
			}
			value["type"], value["input"] = "custom_tool_call", input
		} else {
			value["type"], value["arguments"] = "function_call", args
		}
		return value, nil
	}
}

// Text is delivered immediately. Parallel calls can have interleaved argument
// fragments. Keep them separate and expose only complete, valid calls.
type reply struct {
	*bridge
	model, id, messageID, reason string
	created                      int64
	usage                        *usage
	content                      strings.Builder
	calls                        map[int]*toolCall
	sequence                     int
}

func newReply(b *bridge, model string, stats *usage) *reply {
	prefix := map[string]string{chat: "chatcmpl", messages: "msg", responses: "resp"}[b.client]
	return &reply{bridge: b, model: model, id: newID(prefix), messageID: newID("msg"),
		created: time.Now().Unix(), usage: stats, calls: make(map[int]*toolCall)}
}

func (r *reply) call(index int, id, name string) *toolCall {
	call := r.calls[index]
	if call == nil {
		call = &toolCall{itemID: newID("fc")}
		r.calls[index] = call
	}
	if id != "" {
		call.id = id
	}
	if name != "" {
		call.name = name
	}
	return call
}

func (r *reply) chatItem(item object) error {
	if item == nil {
		return errData
	}
	if item["content"] != nil {
		s, ok := item["content"].(string)
		if !ok {
			return errData
		}
		r.content.WriteString(s)
	} else if s := text(item["refusal"]); s != "" {
		r.content.WriteString(s)
	}
	for i, v := range items(item["tool_calls"]) {
		part := obj(v)
		if has(part, "index") {
			i = int(number(part["index"]))
		}
		fn := obj(part["function"])
		call := r.call(i, text(part["id"]), text(fn["name"]))
		call.args.WriteString(text(fn["arguments"]))
	}
	return nil
}

func (r *reply) anthropicItem(index int, part object) {
	switch text(part["type"]) {
	case "text":
		r.content.WriteString(text(part["text"]))
	case "tool_use":
		call := r.call(index, text(part["id"]), text(part["name"]))
		if input := obj(part["input"]); len(input) > 0 {
			call.replaceArguments(compact(input))
		}
	}
}

func (r *reply) responseItem(index int, item object) error {
	switch text(item["type"]) {
	case "function_call":
		call := r.call(index, text(item["call_id"]), text(item["name"]))
		if args := text(item["arguments"]); args != "" {
			call.replaceArguments(args)
		}
	case "message", "reasoning":
		// Text deltas are carried by separate events.
	default:
		return errData
	}
	return nil
}

func (r *reply) responseDone(record object) error {
	switch text(record["status"]) {
	case "completed":
		r.reason = "stop"
	case "incomplete":
		r.reason = text(obj(record["incomplete_details"])["reason"])
		if r.reason == "" {
			r.reason = "max_output_tokens"
		}
	default:
		return errData
	}
	needText := r.content.Len() == 0
	for i, v := range items(record["output"]) {
		item := obj(v)
		if err := r.responseItem(i, item); err != nil {
			return err
		}
		if needText && item["type"] == "message" {
			for _, block := range items(item["content"]) {
				p := obj(block)
				r.content.WriteString(text(p["text"]))
				r.content.WriteString(text(p["refusal"]))
			}
		}
	}
	return nil
}

func (r *reply) translate(body object) (object, error) {
	switch r.upstream {
	case messages:
		r.reason = text(body["stop_reason"])
		for i, v := range items(body["content"]) {
			r.anthropicItem(i, obj(v))
		}
	case responses:
		if err := r.responseDone(body); err != nil {
			return nil, err
		}
	case chat:
		list := items(body["choices"])
		if len(list) == 0 {
			return nil, errData
		}
		choice := obj(list[0])
		r.reason = text(choice["finish_reason"])
		if err := r.chatItem(obj(choice["message"])); err != nil {
			return nil, err
		}
	default:
		return nil, errData
	}
	return r.render(false)
}

func (r *reply) feed(payload object) error {
	kind := text(payload["type"])
	switch r.upstream {
	case messages:
		delta := obj(payload["delta"])
		i := int(number(payload["index"]))
		switch kind {
		case "content_block_start":
			r.anthropicItem(i, obj(payload["content_block"]))
		case "content_block_delta":
			switch text(delta["type"]) {
			case "text_delta":
				r.content.WriteString(text(delta["text"]))
			case "input_json_delta":
				if r.calls[i] == nil {
					return errData
				}
				r.calls[i].args.WriteString(text(delta["partial_json"]))
			}
		case "message_delta":
			if reason := text(delta["stop_reason"]); reason != "" {
				r.reason = reason
			}
		}
	case responses:
		i := int(number(payload["output_index"]))
		switch kind {
		case "response.output_item.added", "response.output_item.done":
			return r.responseItem(i, obj(payload["item"]))
		case "response.output_text.delta", "response.refusal.delta":
			r.content.WriteString(text(payload["delta"]))
		case "response.function_call_arguments.delta":
			if r.calls[i] == nil {
				return errData
			}
			r.calls[i].args.WriteString(text(payload["delta"]))
		case "response.function_call_arguments.done":
			if r.calls[i] == nil {
				return errData
			}
			r.calls[i].replaceArguments(text(payload["arguments"]))
		case "response.completed", "response.incomplete":
			return r.responseDone(obj(payload["response"]))
		}
	case chat:
		if list := items(payload["choices"]); len(list) > 0 {
			choice := obj(list[0])
			if reason := text(choice["finish_reason"]); reason != "" {
				r.reason = reason
			}
			if delta := obj(choice["delta"]); delta != nil {
				return r.chatItem(delta)
			}
		}
	}
	return nil
}

func (r *reply) message(status string, content array) object {
	return object{"id": r.messageID, "type": "message", "role": "assistant", "status": status, "content": content}
}

func (r *reply) render(started bool) (object, error) {
	if !started && r.reason == "" {
		return nil, errData
	}
	truncated := r.reason == "length" || r.reason == "max_tokens" || r.reason == "max_output_tokens" || r.reason == "content_filter"
	tools := array{}
	body := ""
	if !started {
		body = r.content.String()
		if !truncated {
			indexes := make([]int, 0, len(r.calls))
			for i := range r.calls {
				indexes = append(indexes, i)
			}
			slices.Sort(indexes)
			for _, i := range indexes {
				tool, err := r.calls[i].render(r.bridge)
				if err != nil {
					return nil, err
				}
				tools = append(tools, tool)
			}
		}
	}
	usage := r.usage.render(r.client)
	switch r.client {
	case chat:
		reason := "stop"
		item := object{"role": "assistant", "content": nil}
		if body != "" {
			item["content"] = body
		}
		if len(tools) > 0 {
			reason = "tool_calls"
			item["tool_calls"] = tools
		}
		if truncated {
			reason = "length"
			if r.reason == "content_filter" {
				reason = "content_filter"
			}
		}
		return object{"id": r.id, "model": r.model, "object": "chat.completion", "created": r.created,
			"choices": array{object{"index": 0, "message": item, "finish_reason": reason}}, "usage": usage}, nil
	case messages:
		var reason any = "end_turn"
		switch {
		case started:
			reason = nil
		case len(tools) > 0:
			reason = "tool_use"
		case r.reason == "content_filter":
			reason = "refusal"
		case truncated:
			reason = "max_tokens"
		}
		content := array{}
		if body != "" {
			content = append(content, object{"type": "text", "text": body})
		}
		return object{"id": r.id, "model": r.model, "type": "message", "role": "assistant",
			"stop_reason": reason, "stop_sequence": nil, "content": append(content, tools...), "usage": usage}, nil
	default:
		status := "completed"
		var details any
		if started {
			status = "in_progress"
			usage = nil
		} else if truncated {
			status = "incomplete"
			reason := "max_output_tokens"
			if r.reason == "content_filter" {
				reason = "content_filter"
			}
			details = object{"reason": reason}
		}
		output := array{}
		if body != "" {
			output = append(output, r.message(status, array{object{"type": "output_text", "text": body, "annotations": array{}}}))
		}
		return object{"id": r.id, "model": r.model, "object": "response", "created_at": r.created,
			"status": status, "output": append(output, tools...), "usage": usage, "error": nil,
			"incomplete_details": details, "parallel_tool_calls": true, "tool_choice": "auto", "tools": array{}}, nil
	}
}
