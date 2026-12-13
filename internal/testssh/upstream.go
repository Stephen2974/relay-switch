package testssh

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ChatUpstream is a deterministic, local Chat Completions fixture. It never
// contacts an external network or reflects any part of the input prompt.
func ChatUpstream(key string) http.Handler {
	type object = map[string]any
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "Demo API key required", http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/unavailable")
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && path == "/v1/models" {
			json.NewEncoder(w).Encode(object{"object": "list", "data": []object{{"id": "demo-model", "object": "model"}}})
			return
		}
		if r.Method != http.MethodPost || path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if path != r.URL.Path {
			http.Error(w, "Simulated outage", http.StatusServiceUnavailable)
			return
		}
		var body struct {
			Model  string
			Stream bool
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, "Invalid demo request", http.StatusBadRequest)
			return
		}
		answer := object{"role": "assistant", "content": "Relay demo OK"}
		usage := object{"prompt_tokens": 8, "completion_tokens": 3, "total_tokens": 11}
		reply := object{"id": "chatcmpl-demo", "model": body.Model, "created": 1}
		if !body.Stream {
			reply["object"] = "chat.completion"
			reply["choices"] = []object{{"index": 0, "message": answer, "finish_reason": "stop"}}
			reply["usage"] = usage
			json.NewEncoder(w).Encode(reply)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		reply["object"] = "chat.completion.chunk"
		emit := func() {
			data, _ := json.Marshal(reply)
			fmt.Fprintf(w, "data: %s\n\n", data)
			http.NewResponseController(w).Flush()
		}
		reply["choices"] = []object{{"index": 0, "delta": answer, "finish_reason": nil}}
		emit()
		reply["choices"] = []object{{"index": 0, "delta": object{}, "finish_reason": "stop"}}
		emit()
		reply["choices"], reply["usage"] = []object{}, usage
		emit()
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
}
