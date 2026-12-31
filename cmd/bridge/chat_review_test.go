package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChatReview(t *testing.T) {
	for _, decision := range []string{"pass", "revise", "invalid"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request struct{ Model string }
			if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "glm-5.3" {
				t.Error("invalid request")
			}
			text, _ := json.Marshal(verdict{decision, "test"})
			json.NewEncoder(w).Encode(params{"choices": []params{{"finish_reason": "stop", "message": params{"content": string(text)}}}})
		}))
		got := chatReview(context.Background(), srv.URL, "test", "glm-5.3", "review", "answer")
		srv.Close()
		if decision == "invalid" {
			decision = "blocked"
		}
		if got.Decision != decision {
			t.Fatal(got.Decision)
		}
	}
}
