package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/gemini"
)

func TestNVIDIAVisionMetadata(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"nvidia/nemotron-3.5-super-vl-120b-a12b", true},
		{"nvidia/nvidia/nemotron-3.5-super-vl-120b-a12b", true},
		{"meta/llama-3.2-90b-vision-instruct", true},
		{"nvidia:z-ai/glm-5.3-flash", false},
		{"nvidia/nemotron-3-ultra-550b-a55b", false},
		{"nvidia:nvidia/nemotron-3-ultra-550b-a55b", false},
		{"qwen/qwen4-72b-instruct", false},
	} {
		option := nvidiaModelOption(gemini.ModelOption{ID: tc.model})
		if option.Vision != tc.want {
			t.Errorf("nvidiaModelOption(%q).Vision = %v, want %v", tc.model, option.Vision, tc.want)
		}
	}
}

func TestGroqVisionMetadata(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"groq:meta/llama-4-scout-17b-16e-instruct", true},
		{"groq:meta/llama-4-maverick-17b-128e-instruct", true},
		{"groq:openai/gpt-oss-20b", false},
	} {
		option := groqModelOption(gemini.ModelOption{ID: tc.model})
		if option.Vision != tc.want {
			t.Errorf("groqModelOption(%q).Vision = %v, want %v", tc.model, option.Vision, tc.want)
		}
	}
}

func TestOpenRouterVisionMetadataAndModelAcceptsImages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id": "openai/gpt-5.2",
					"architecture": map[string]any{
						"input_modalities":  []string{"text", "image"},
						"output_modalities": []string{"text"},
					},
				},
				{
					"id": "deepseek/deepseek-r2",
					"architecture": map[string]any{
						"input_modalities":  []string{"text"},
						"output_modalities": []string{"text"},
					},
				},
			},
		})
	}))
	defer server.Close()

	client := &Client{
		Model: "openai/gpt-5.2", BaseURL: server.URL + "/v1",
		APIKey: "test-key", HTTP: server.Client(), Provider: "openrouter",
	}
	options, err := client.ListModelOptions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	vision := map[string]bool{}
	for _, option := range options {
		vision[option.ID] = option.Vision
		if option.Vision {
			found := false
			for _, term := range option.FilterTerms {
				if term == "input:image" {
					found = true
				}
			}
			if !found {
				t.Errorf("vision model %s lacks the input:image filter term", option.ID)
			}
		}
	}
	if !vision["openai/gpt-5.2"] {
		t.Error("image-capable OpenRouter model was not flagged as vision")
	}
	if vision["deepseek/deepseek-r2"] {
		t.Error("text-only OpenRouter model was flagged as vision")
	}

	if supported, known := client.ModelAcceptsImages("openai/gpt-5.2"); !known || !supported {
		t.Errorf("ModelAcceptsImages(gpt-5.2) = supported=%v known=%v, want true/true", supported, known)
	}
	if supported, known := client.ModelAcceptsImages("deepseek/deepseek-r2"); !known || supported {
		t.Errorf("ModelAcceptsImages(deepseek-r2) = supported=%v known=%v, want false/true", supported, known)
	}
	if _, known := client.ModelAcceptsImages("never/listed/model"); known {
		t.Error("ModelAcceptsImages(unknown model) reported known, want false")
	}
	local := &Client{Model: "x", Provider: "", BaseURL: server.URL + "/v1", HTTP: server.Client()}
	if _, known := local.ModelAcceptsImages("x"); known {
		t.Error("local providers have no capability metadata; known must be false")
	}
}
