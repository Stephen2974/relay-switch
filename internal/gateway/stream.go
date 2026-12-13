package gateway

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

// SSE permits LF, CRLF and bare CR. Only those delimiters end a line;
// Unicode line separators can occur inside JSON strings.
func splitLine(data []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		end := i + 1
		if data[i] == '\r' {
			if end == len(data) && !eof {
				return 0, nil, nil
			}
			if end < len(data) && data[end] == '\n' {
				end++
			}
		}
		return end, data[:i], nil
	}
	if eof && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func readEvents(source io.Reader, accept func(string, string) (bool, error)) error {
	bounded := &io.LimitedReader{R: source, N: replyLimit + 1}
	scanner := bufio.NewScanner(bounded)
	scanner.Buffer(make([]byte, 32<<10), replyLimit)
	scanner.Split(splitLine)
	var name string
	var data strings.Builder
	var hasData bool
	for scanner.Scan() {
		if bounded.N <= 0 {
			return errSize
		}
		line := scanner.Text()
		if line == "" {
			if hasData {
				stop, err := accept(name, data.String())
				if err != nil || stop {
					return err
				}
			}
			name, hasData = "", false
			data.Reset()
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			name = value
		case "data":
			if hasData {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			hasData = true
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if bounded.N <= 0 {
		return errSize
	}
	if hasData {
		_, err := accept(name, data.String())
		return err
	}
	return nil
}

type sink struct {
	w         http.ResponseWriter
	committed bool
	err       error
}

func (s *sink) send(name, data string) {
	if s.err != nil {
		return
	}
	if !s.committed {
		s.w.Header().Set("Content-Type", "text/event-stream")
		s.w.Header().Set("X-Accel-Buffering", "no")
		s.w.WriteHeader(http.StatusOK)
		s.committed = true
	}
	prefix := ""
	if name != "" {
		prefix = "event: " + name + "\n"
	}
	_, s.err = io.WriteString(s.w, prefix+"data: "+strings.ReplaceAll(data, "\n", "\ndata: ")+"\n\n")
	if s.err == nil {
		if f, ok := s.w.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (s *sink) interrupt(client string) {
	const message = "上游流式响应中断"
	payload := problem{502, message}.payload(client)
	eventName := "error"
	if client == chat {
		eventName = ""
	}
	if client == responses {
		payload = object{"type": "error", "code": "server_error", "message": message}
	}
	s.send(eventName, compact(payload))
}

func streamReply(ctx context.Context, w http.ResponseWriter, source io.Reader, call invocation, u upstream, b *bridge) outcome {
	out := outcome{status: 502, retry: 5}
	s := sink{w: w}
	var converted *reply
	if b.client != b.upstream {
		converted = newReply(b, call.ep.alias, &out.usage)
	}
	seen, finished := false, false
	err := readEvents(source, func(name, data string) (bool, error) {
		if ctx.Err() != nil || call.state.ctx.Err() != nil {
			return true, context.Canceled
		}
		if data == "[DONE]" {
			if converted == nil && seen {
				s.send(name, data)
			}
			finished = seen
			return true, s.err
		}
		objData, err := parseObject([]byte(data))
		kind := text(objData["type"])
		if err != nil || objData["error"] != nil || name == "error" || kind == "error" || kind == "response.failed" {
			return true, errData
		}
		out.usage.read(objData)
		if converted == nil {
			if kind == "response.completed" || kind == "response.incomplete" {
				call.state.remember(call.token, u, obj(objData["response"]))
			}
			s.send(name, data)
		} else {
			before := converted.content.Len()
			if err := converted.feed(objData); err != nil {
				return true, err
			}
			if !seen {
				converted.start(&s)
			}
			if converted.content.Len() > before {
				converted.delta(&s, converted.content.String()[before:], before == 0)
			}
		}
		if s.err != nil {
			return true, s.err
		}
		seen = true
		if kind == "message_stop" || kind == "response.completed" || kind == "response.incomplete" {
			finished = true
			return true, nil
		}
		// Chat and Gemini can append a separate usage event after finishing.
		if b.upstream == chat {
			for _, v := range items(objData["choices"]) {
				if text(obj(v)["finish_reason"]) != "" {
					finished = true
				}
			}
		}
		if b.upstream == gemini {
			if objData["promptFeedback"] != nil {
				finished = true
			}
			for _, v := range items(objData["candidates"]) {
				if text(obj(v)["finishReason"]) != "" {
					finished = true
				}
			}
		}
		return false, nil
	})
	if err == nil && finished && converted != nil {
		err = converted.finish(&s, flag(obj(call.body["stream_options"])["include_usage"]))
	}
	// Upstream errors before the first emitted frame are safe to fail over.
	// A partial stream must never be replayed on another model.
	out.committed = s.committed
	switch {
	case s.err != nil || call.state.ctx.Err() != nil:
		out.status, out.retry = 499, 0
	case err != nil || !finished:
		if s.committed {
			s.interrupt(b.client)
		}
	case s.committed:
		out.status, out.retry = 200, 0
	}
	return out
}

func (r *reply) named(s *sink, kind string, fields object) {
	if r.client == responses {
		fields["sequence_number"] = r.sequence
		r.sequence++
	}
	fields["type"] = kind
	s.send(kind, compact(fields))
}

func (r *reply) chatChunk(s *sink, delta object, reason any, usage object) {
	data := object{"id": r.id, "model": r.model, "object": "chat.completion.chunk", "created": r.created}
	if usage != nil {
		data["choices"], data["usage"] = array{}, usage
	} else {
		data["choices"] = array{object{"index": 0, "delta": delta, "finish_reason": reason}}
	}
	s.send("", compact(data))
}

func (r *reply) start(s *sink) {
	switch r.client {
	case messages:
		value, _ := r.render(true)
		r.named(s, "message_start", object{"message": value})
	case responses:
		value, _ := r.render(true)
		r.named(s, "response.created", object{"response": value})
		r.named(s, "response.in_progress", object{"response": value})
	case chat:
		r.chatChunk(s, object{"role": "assistant", "content": ""}, nil, nil)
	}
}

func (r *reply) delta(s *sink, value string, first bool) {
	switch r.client {
	case messages:
		if first {
			r.named(s, "content_block_start", object{"index": 0, "content_block": object{"type": "text", "text": ""}})
		}
		r.named(s, "content_block_delta", object{"index": 0, "delta": object{"type": "text_delta", "text": value}})
	case responses:
		if first {
			r.named(s, "response.output_item.added", object{"output_index": 0, "item": r.message("in_progress", array{})})
			r.named(s, "response.content_part.added", object{"output_index": 0, "content_index": 0, "item_id": r.messageID,
				"part": object{"type": "output_text", "text": "", "annotations": array{}}})
		}
		r.named(s, "response.output_text.delta", object{"output_index": 0, "content_index": 0, "item_id": r.messageID, "delta": value, "logprobs": array{}})
	case chat:
		r.chatChunk(s, object{"content": value}, nil, nil)
	}
}

func (r *reply) finish(s *sink, includeUsage bool) error {
	final, err := r.render(false)
	if err != nil {
		return err
	}
	switch r.client {
	case chat:
		choice := obj(items(final["choices"])[0])
		for i, v := range items(obj(choice["message"])["tool_calls"]) {
			tool := obj(v)
			tool["index"] = i
			r.chatChunk(s, object{"tool_calls": array{tool}}, nil, nil)
		}
		r.chatChunk(s, object{}, choice["finish_reason"], nil)
		if includeUsage {
			r.chatChunk(s, nil, nil, obj(final["usage"]))
		}
		s.send("", "[DONE]")
	case messages:
		for i, v := range items(final["content"]) {
			block := obj(v)
			if block["type"] == "tool_use" {
				initial := clone(block)
				initial["input"] = object{}
				r.named(s, "content_block_start", object{"index": i, "content_block": initial})
				r.named(s, "content_block_delta", object{"index": i, "delta": object{"type": "input_json_delta", "partial_json": compact(block["input"])}})
			}
			r.named(s, "content_block_stop", object{"index": i})
		}
		r.named(s, "message_delta", object{"delta": object{"stop_reason": final["stop_reason"], "stop_sequence": nil}, "usage": final["usage"]})
		r.named(s, "message_stop", object{})
	case responses:
		for i, v := range items(final["output"]) {
			item := obj(v)
			if item["type"] == "message" {
				part := obj(items(item["content"])[0])
				r.named(s, "response.output_text.done", object{"output_index": i, "content_index": 0, "item_id": item["id"], "text": part["text"], "logprobs": array{}})
				r.named(s, "response.content_part.done", object{"output_index": i, "content_index": 0, "item_id": item["id"], "part": part})
			} else {
				field := "arguments"
				if item["type"] == "custom_tool_call" {
					field = "input"
				}
				topic := "response." + text(item["type"]) + "_" + field
				initial := clone(item)
				initial["status"], initial[field] = "in_progress", ""
				r.named(s, "response.output_item.added", object{"output_index": i, "item": initial})
				r.named(s, topic+".delta", object{"output_index": i, "item_id": item["id"], "delta": item[field]})
				r.named(s, topic+".done", object{"output_index": i, "item_id": item["id"], field: item[field]})
			}
			r.named(s, "response.output_item.done", object{"output_index": i, "item": item})
		}
		r.named(s, "response."+text(final["status"]), object{"response": final})
	}
	return s.err
}
