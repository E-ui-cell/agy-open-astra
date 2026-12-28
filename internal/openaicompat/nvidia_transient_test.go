package openaicompat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AmrUser-48/agy-open/internal/gemini"
)

// nvidiaTestClient builds a client wired to a test server without the shared
// process-wide rate limiter so retry behavior is deterministic in tests.
func nvidiaTestClient(model, baseURL string, h *http.Client) *Client {
	return &Client{
		Model:    model,
		BaseURL:  baseURL,
		APIKey:   "test-key",
		HTTP:     h,
		Provider: "nvidia",
	}
}

func TestTransient5xxRetriesThenSucceeds(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"content safety screening is temporarily unavailable"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"recovered\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	client := nvidiaTestClient("nvidia/nemotron-3.5-super-vl-120b-a12b", server.URL+"/v1", server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := client.GenerateStream(ctx, gemini.Request{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
	}, nil)
	if err != nil {
		t.Fatalf("expected recovery after transient 503s, got: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3 (original + 2 retries)", attempts)
	}
	if len(result.Parts) != 1 || result.Parts[0].Text != "recovered" {
		t.Fatalf("result parts = %#v", result.Parts)
	}
}

func TestTransient5xxExhaustedReportsContentSafetyHint(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"content safety screening is temporarily unavailable"}}`))
	}))
	defer server.Close()

	client := nvidiaTestClient("nvidia/nemotron-3.5-super-vl-120b-a12b", server.URL+"/v1", server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := client.GenerateStream(ctx, gemini.Request{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
	}, nil)
	if err == nil {
		t.Fatal("expected an error when every attempt returns 503")
	}
	if attempts != transientMaxRetries+1 {
		t.Fatalf("attempts = %d, want %d", attempts, transientMaxRetries+1)
	}
	message := err.Error()
	if !strings.Contains(message, "NVIDIA API stayed unavailable after 2 retries") {
		t.Fatalf("error should name the provider and retry budget: %q", message)
	}
	if !strings.Contains(message, "content-safety screening") {
		t.Fatalf("error should include the NVIDIA content-safety hint: %q", message)
	}
}

func TestNVIDIADegradedFunctionIsActionableAndNotRetried(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":400,"title":"Bad Request","detail":"Function id '948fe171-ce7a-4332-8bc0-5e14e90259f9': DEGRADED function cannot be invoked"}`))
	}))
	defer server.Close()

	client := nvidiaTestClient("nvidia/nemotron-3-ultra-550b-a55b", server.URL+"/v1", server.Client())
	_, err := client.GenerateStream(context.Background(), gemini.Request{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
	}, nil)
	if err == nil {
		t.Fatal("expected an error for a degraded hosted function")
	}
	if attempts != 1 {
		t.Fatalf("a degraded function must not be retried, attempts = %d", attempts)
	}
	message := err.Error()
	if !strings.Contains(message, "degraded on NVIDIA's servers") {
		t.Fatalf("error should explain the NVIDIA-side outage: %q", message)
	}
	if !strings.Contains(message, "switch to another model with /model") {
		t.Fatalf("error should suggest switching models: %q", message)
	}
}

func TestNVIDIAGoneModelIsActionable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"error":{"message":"model decommissioned"}}`))
	}))
	defer server.Close()

	client := nvidiaTestClient("nvidia/nemotron-3-super-120b-a12b", server.URL+"/v1", server.Client())
	_, err := client.GenerateStream(context.Background(), gemini.Request{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
	}, nil)
	if err == nil {
		t.Fatal("expected an error for a retired model")
	}
	if !strings.Contains(err.Error(), "removed from the NVIDIA API catalog") {
		t.Fatalf("error should explain the retirement: %q", err.Error())
	}
}

func TestProviderErrorsCarryProviderLabel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad tool schema"}}`))
	}))
	defer server.Close()

	client := nvidiaTestClient("nvidia/nemotron-3-ultra-550b-a55b", server.URL+"/v1", server.Client())
	_, err := client.GenerateStream(context.Background(), gemini.Request{
		Contents: []gemini.Content{{Role: "user", Parts: []gemini.Part{{Text: "hello"}}}},
	}, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.HasPrefix(err.Error(), "NVIDIA API returned 400") {
		t.Fatalf("generic provider errors should be labeled, got: %q", err.Error())
	}
}
