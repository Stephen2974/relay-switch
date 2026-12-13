package gateway

// Translation uses Chat messages as the common representation. Native calls
// bypass it so unsupported provider-specific fields and signatures survive.
import (
	"encoding/json"
	"maps"
	"strings"
)

type object = map[string]any
type array = []any
type bridge struct {
	client, upstream string
	custom           map[string]bool
}

func clone(m object) object       { return maps.Clone(m) }
func has(m object, k string) bool { _, ok := m[k]; return ok }
func obj(v any) object            { x, _ := v.(object); return x }
func items(v any) array           { x, _ := v.(array); return x }
func text(v any) string           { x, _ := v.(string); return x }
func flag(v any) bool             { x, _ := v.(bool); return x }
func number(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case int:
		return int64(n)
	case int64:
		return n
	default:
		return 0
	}
}
func compact(v any) string { data, _ := json.Marshal(v); return string(data) }
func pick(m object, keys ...string) object {
	out := make(object)
	for _, key := range keys {
		if m[key] != nil {
			out[key] = m[key]
		}
	}
	return out
}

func (b *bridge) request(body object, model string) (object, error) {
	if b.client == b.upstream {
		result := clone(body)
		if b.client == gemini {
			delete(result, "model")
			if nested := obj(body["generateContentRequest"]); nested != nil {
				request := clone(nested)
				request["model"] = "models/" + strings.TrimPrefix(model, "models/")
				result["generateContentRequest"] = request
			}
		} else {
			result["model"] = model
		}
		return result, nil
	}
	data, err := b.asChat(body)
	if err != nil {
		return nil, err
	}
	if b.upstream != chat {
		data, err = fromChat(data, b.upstream)
		if err != nil {
			return nil, err
		}
	} else if flag(data["stream"]) {
		data["stream_options"] = object{"include_usage": true}
	}
	data["model"] = model
	return data, nil
}

func parts(value any) (array, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case string:
		return array{object{"type": "text", "text": v}}, nil
	case array:
		return v, nil
	default:
		return nil, errData
	}
}

func chatPart(p object) (object, error) {
	var image object
	switch text(p["type"]) {
	case "text", "input_text", "output_text":
		if _, ok := p["text"].(string); !ok {
			return nil, errData
		}
		return object{"type": "text", "text": p["text"]}, nil
	case "input_image":
		if text(p["image_url"]) == "" {
			return nil, errData
		}
		image = pick(p, "detail")
		image["url"] = p["image_url"]
	case "image":
		src := obj(p["source"])
		switch text(src["type"]) {
		case "url":
			image = pick(src, "url")
		case "base64":
			image = object{"url": "data:" + text(src["media_type"]) + ";base64," + text(src["data"])}
		default:
			return nil, errData
		}
	default:
		return nil, errData
	}
	return object{"type": "image_url", "image_url": image}, nil
}

func chatContent(blocks array) any {
	texts := make([]string, 0, len(blocks))
	for _, v := range blocks {
		p := obj(v)
		if p["type"] != "text" {
			return blocks
		}
		texts = append(texts, text(p["text"]))
	}
	return strings.Join(texts, "\n")
}

func normalizeContent(content any, isError bool) (any, error) {
	list, err := parts(content)
	if err != nil {
		return nil, err
	}
	blocks := array{}
	if isError {
		blocks = append(blocks, object{"type": "text", "text": "Tool error:"})
	}
	for _, v := range list {
		part, err := chatPart(obj(v))
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, part)
	}
	return chatContent(blocks), nil
}

func chatCall(id, name, args string) object {
	return object{"type": "function", "id": id, "function": object{"name": name, "arguments": args}}
}

func anthropicMessages(body object) (array, error) {
	result := array{}
	if system := body["system"]; system != nil {
		content, err := normalizeContent(system, false)
		if err != nil {
			return nil, err
		}
		result = append(result, object{"role": "system", "content": content})
	}
	if items(body["messages"]) == nil {
		return nil, errData
	}
	for _, msg := range items(body["messages"]) {
		m := obj(msg)
		if !has(m, "content") {
			return nil, errData
		}
		list, err := parts(m["content"])
		if err != nil {
			return nil, err
		}
		calls, blocks := array{}, array{}
		for _, v := range list {
			p := obj(v)
			switch text(p["type"]) {
			case "tool_use":
				if text(p["id"]) == "" || text(p["name"]) == "" || !has(p, "input") {
					return nil, errData
				}
				calls = append(calls, chatCall(text(p["id"]), text(p["name"]), compact(p["input"])))
			case "tool_result":
				content, err := normalizeContent(p["content"], flag(p["is_error"]))
				if err != nil || text(p["tool_use_id"]) == "" {
					return nil, errData
				}
				result = append(result, object{"role": "tool", "tool_call_id": p["tool_use_id"], "content": content})
			case "thinking", "redacted_thinking":
				// These signatures cannot be transferred between providers.
			default:
				part, err := chatPart(p)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, part)
			}
		}
		if len(calls)+len(blocks) > 0 {
			item := object{"role": m["role"], "content": nil}
			if len(blocks) > 0 {
				item["content"] = chatContent(blocks)
			}
			if len(calls) > 0 {
				item["tool_calls"] = calls
			}
			result = append(result, item)
		}
	}
	return result, nil
}

func responseMessages(body object) (array, error) {
	if text(body["previous_response_id"]) != "" || body["conversation"] != nil || flag(body["background"]) || body["prompt"] != nil {
		return nil, errData
	}
	result := array{}
	if s := text(body["instructions"]); s != "" {
		result = append(result, object{"role": "system", "content": s})
	}
	if s, ok := body["input"].(string); ok {
		return append(result, object{"role": "user", "content": s}), nil
	}
	if items(body["input"]) == nil {
		return nil, errData
	}
	for _, v := range items(body["input"]) {
		item := obj(v)
		kind := text(item["type"])
		switch kind {
		case "function_call", "custom_tool_call":
			if text(item["call_id"]) == "" || text(item["name"]) == "" {
				return nil, errData
			}
			args := text(item["arguments"])
			if kind == "custom_tool_call" {
				args = compact(object{"input": item["input"]})
			}
			if len(result) == 0 || obj(result[len(result)-1])["role"] != "assistant" {
				result = append(result, object{"role": "assistant", "content": nil})
			}
			last := obj(result[len(result)-1])
			last["tool_calls"] = append(items(last["tool_calls"]), chatCall(text(item["call_id"]), text(item["name"]), args))
		case "function_call_output", "custom_tool_call_output":
			value, err := normalizeContent(item["output"], false)
			if err != nil || text(item["call_id"]) == "" || !has(item, "output") {
				return nil, errData
			}
			result = append(result, object{"role": "tool", "tool_call_id": item["call_id"], "content": value})
		case "", "message":
			value, err := normalizeContent(item["content"], false)
			role := text(item["role"])
			if err != nil || role == "" || !has(item, "content") {
				return nil, errData
			}
			if role == "developer" {
				role = "system"
			}
			result = append(result, object{"role": role, "content": value})
		case "reasoning":
			continue
		default:
			return nil, errData
		}
	}
	return result, nil
}

func (b *bridge) chatTools(data, body object) error {
	tools := array{}
	names := map[string]bool{}
	for _, v := range items(body["tools"]) {
		t := obj(v)
		var fn object
		switch {
		case b.client == messages && t["input_schema"] != nil:
			fn = pick(t, "name", "description", "strict")
			fn["parameters"] = t["input_schema"]
		case b.client == responses && t["type"] == "function":
			fn = pick(t, "name", "description", "parameters", "strict")
		case b.client == responses && t["type"] == "custom":
			// A free-form Codex tool gets a single JSON field. Unwrap the
			// string on the return path before exposing it to the agent.
			b.custom[text(t["name"])] = true
			fn = object{"name": t["name"], "description": text(t["description"]) + "\nUse the input string as the raw tool input.",
				"parameters": object{"type": "object", "properties": object{"input": object{"type": "string"}}, "required": []string{"input"}, "additionalProperties": false}}
		default:
			// Provider-hosted features such as web search are optional only.
			continue
		}
		if text(fn["name"]) == "" {
			return errData
		}
		names[text(fn["name"])] = true
		tools = append(tools, object{"type": "function", "function": fn})
	}
	choice := body["tool_choice"]
	if t := obj(choice); t != nil {
		if flag(t["disable_parallel_tool_use"]) {
			data["parallel_tool_calls"] = false
		}
		switch text(t["type"]) {
		case "function", "custom", "tool":
			if !names[text(t["name"])] {
				return errData
			}
			choice = object{"type": "function", "function": object{"name": t["name"]}}
		case "any":
			choice = "required"
		case "auto", "none":
			choice = t["type"]
		default:
			return errData
		}
	}
	if len(tools) > 0 {
		data["tools"] = tools
		if choice != nil {
			data["tool_choice"] = choice
		}
	} else if choice == "required" {
		return errData
	}
	return nil
}

func (b *bridge) asChat(body object) (object, error) {
	if b.client == chat {
		if (body["n"] != nil && number(body["n"]) != 1) || body["functions"] != nil || items(body["messages"]) == nil {
			return nil, errData
		}
		return body, nil
	}
	data := pick(body, "stream", "top_p", "temperature", "parallel_tool_calls")
	var err error
	switch b.client {
	case messages:
		data["messages"], err = anthropicMessages(body)
		if body["stop_sequences"] != nil {
			data["stop"] = body["stop_sequences"]
		}
		if body["max_tokens"] != nil {
			data["max_tokens"] = body["max_tokens"]
		}
	case responses:
		data["messages"], err = responseMessages(body)
		if body["max_output_tokens"] != nil {
			data["max_tokens"] = body["max_output_tokens"]
		}
		format := obj(obj(body["text"])["format"])
		switch text(format["type"]) {
		case "json_schema":
			data["response_format"] = object{"type": "json_schema", "json_schema": pick(format, "name", "schema", "strict", "description")}
		case "json_object":
			data["response_format"] = format
		}
	default:
		return nil, errData
	}
	if err != nil {
		return nil, err
	}
	if err = b.chatTools(data, body); err != nil {
		return nil, err
	}
	return data, nil
}

func convertPart(p object, target, role string) (object, error) {
	switch text(p["type"]) {
	case "text":
		part := pick(p, "text")
		switch {
		case target == messages:
			part["type"] = "text"
		case role == "assistant":
			part["type"] = "output_text"
			part["annotations"] = array{}
		default:
			part["type"] = "input_text"
		}
		return part, nil
	case "image_url":
		image := obj(p["image_url"])
		link := text(image["url"])
		if link == "" {
			return nil, errData
		}
		if target == responses {
			converted := pick(image, "detail")
			converted["type"], converted["image_url"] = "input_image", link
			return converted, nil
		}
		src := object{"type": "url", "url": link}
		if value, ok := strings.CutPrefix(link, "data:"); ok {
			media, data, valid := strings.Cut(value, ";base64,")
			if !valid {
				return nil, errData
			}
			src = object{"type": "base64", "media_type": media, "data": data}
		}
		return object{"type": "image", "source": src}, nil
	default:
		return nil, errData
	}
}

func convertHistory(data, converted object, target string) error {
	result := array{}
	for _, v := range items(data["messages"]) {
		m := obj(v)
		role := text(m["role"])
		if role == "" {
			return errData
		}
		list, err := parts(m["content"])
		if err != nil {
			return err
		}
		content := array{}
		for _, v := range list {
			part, err := convertPart(obj(v), target, role)
			if err != nil {
				return err
			}
			content = append(content, part)
		}
		if target == messages && (role == "system" || role == "developer") {
			converted["system"] = append(items(converted["system"]), content...)
			continue
		}
		if role == "tool" {
			if text(m["tool_call_id"]) == "" {
				return errData
			}
			if target == responses {
				output, ok := m["content"].(string)
				record := object{"type": "function_call_output", "call_id": m["tool_call_id"], "output": output}
				if !ok {
					record["output"] = content
				}
				result = append(result, record)
				continue
			}
			content = array{object{"type": "tool_result", "tool_use_id": m["tool_call_id"], "content": content}}
			role = "user"
		}
		if target == responses && len(content) > 0 {
			result = append(result, object{"role": role, "content": content})
		}
		for _, v := range items(m["tool_calls"]) {
			call := obj(v)
			fn := obj(call["function"])
			if text(fn["name"]) == "" || text(call["id"]) == "" {
				return errData
			}
			if target == messages {
				input, err := parseObject([]byte(text(fn["arguments"])))
				if err != nil {
					return err
				}
				content = append(content, object{"type": "tool_use", "id": call["id"], "name": fn["name"], "input": input})
			} else {
				result = append(result, object{"type": "function_call", "call_id": call["id"], "name": fn["name"], "arguments": fn["arguments"]})
			}
		}
		if target == messages && len(content) > 0 {
			if len(result) > 0 && obj(result[len(result)-1])["role"] == role {
				last := obj(result[len(result)-1])
				last["content"] = append(items(last["content"]), content...)
			} else {
				result = append(result, object{"role": role, "content": content})
			}
		}
	}
	if target == messages {
		converted["messages"] = result
	} else {
		converted["input"] = result
	}
	return nil
}

func fromChat(data object, target string) (object, error) {
	converted := pick(data, "stream", "temperature", "top_p")
	limit := data["max_completion_tokens"]
	if limit == nil {
		limit = data["max_tokens"]
	}
	if target == messages {
		if limit == nil {
			limit = 8192
		}
		converted["max_tokens"] = limit
		if stop := data["stop"]; stop != nil {
			if s, ok := stop.(string); ok {
				stop = array{s}
			}
			converted["stop_sequences"] = stop
		}
	} else {
		converted["store"] = false
		if limit != nil {
			converted["max_output_tokens"] = limit
		}
		if has(data, "parallel_tool_calls") {
			converted["parallel_tool_calls"] = data["parallel_tool_calls"]
		}
	}
	format := obj(data["response_format"])
	switch text(format["type"]) {
	case "json_schema":
		schema := obj(format["json_schema"])
		if schema == nil {
			return nil, errData
		}
		if target == messages {
			converted["output_config"] = object{"format": object{"type": "json_schema", "schema": schema["schema"]}}
		} else {
			spec := clone(schema)
			spec["type"] = "json_schema"
			converted["text"] = object{"format": spec}
		}
	case "json_object":
		if target == messages {
			return nil, errData
		}
		converted["text"] = object{"format": format}
	}
	if err := convertHistory(data, converted, target); err != nil {
		return nil, err
	}
	if len(items(data["tools"])) == 0 {
		return converted, nil
	}
	tools := array{}
	for _, v := range items(data["tools"]) {
		fn := obj(obj(v)["function"])
		if text(fn["name"]) == "" {
			return nil, errData
		}
		tool := clone(fn)
		if target == messages {
			tool = pick(fn, "name", "description")
			tool["input_schema"] = fn["parameters"]
			if tool["input_schema"] == nil {
				tool["input_schema"] = object{"type": "object"}
			}
		} else {
			tool["type"] = "function"
			if !has(tool, "strict") {
				tool["strict"] = false
			}
		}
		tools = append(tools, tool)
	}
	converted["tools"] = tools
	choice := data["tool_choice"]
	if choice == nil {
		choice = "auto"
	}
	if spec := obj(choice); spec != nil {
		name := text(obj(spec["function"])["name"])
		if name == "" {
			return nil, errData
		}
		choice = object{"type": "function", "name": name}
		if target == messages {
			obj(choice)["type"] = "tool"
		}
	} else if target == messages {
		if choice == "required" {
			choice = "any"
		}
		choice = object{"type": choice}
	}
	if target == messages && data["parallel_tool_calls"] == false && obj(choice)["type"] != "none" {
		obj(choice)["disable_parallel_tool_use"] = true
	}
	converted["tool_choice"] = choice
	return converted, nil
}
