package openaicompat

import (
	"encoding/base64"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/gemini"
)

func imageRequest(mime string, data []byte, text string) gemini.Request {
	return gemini.Request{
		Contents: []gemini.Content{
			{Role: "user", Parts: []gemini.Part{
				{Text: text},
				{InlineData: &gemini.Blob{MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}},
			}},
		},
	}
}

func TestOpenAICompatSerializesInlineImagesAsDataURLParts(t *testing.T) {
	request := imageRequest("image/png", []byte("fakepng"), "inspect this screenshot")
	payload, err := buildProviderRequest("", "qwen2.5-coder:7b", request, nil)
	if err != nil {
		t.Fatal(err)
	}
	messages, ok := payload["messages"].([]chatMessage)
	if !ok {
		t.Fatalf("messages type %T", payload["messages"])
	}
	if len(messages) != 1 {
		t.Fatalf("messages = %#v", messages)
	}
	multimodal, ok := messages[0].Content.([]map[string]any)
	if !ok {
		t.Fatalf("multimodal content type %T", messages[1].Content)
	}
	if len(multimodal) != 2 {
		t.Fatalf("content parts = %#v", multimodal)
	}
	if multimodal[0]["type"] != "text" || multimodal[0]["text"] != "inspect this screenshot" {
		t.Fatalf("text part = %#v", multimodal[0])
	}
	image, ok := multimodal[1]["image_url"].(map[string]any)
	if !ok {
		t.Fatalf("image part = %#v", multimodal[1])
	}
	url, _ := image["url"].(string)
	if url != "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte("fakepng")) {
		t.Fatalf("data URL = %q", url)
	}
}
