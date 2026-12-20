package openai

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AmrUser-48/agy-open/internal/gemini"
)

func TestOpenAIResponsesSerializesInputImage(t *testing.T) {
	request := gemini.Request{
		Contents: []gemini.Content{
			{Role: "user", Parts: []gemini.Part{
				{InlineData: &gemini.Blob{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString([]byte("jpg"))}},
			}},
		},
	}
	payload, err := buildAPIRequest("gpt-4.1", request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(payload["input"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "input_image") ||
		!strings.Contains(string(raw), "data:image/jpeg;base64,") {
		t.Fatalf("input_image missing from responses payload: %s", string(raw))
	}
}
