package gemini

import "testing"

func TestPrepareGeminiRequestDoesNotMutateCallerContents(t *testing.T) {
	original := []Content{{
		Role:  "user",
		Parts: []Part{{Text: "hello"}, {InlineData: &Blob{MimeType: "image/png", Data: "eA=="}}},
	}}
	req := Request{Contents: original}
	_ = prepareGeminiRequest(req)
	if len(original) != 1 || len(original[0].Parts) != 2 || original[0].Parts[0].Text != "hello" {
		t.Fatalf("caller contents were mutated: %#v", original)
	}
	if original[0].Parts[1].InlineData == nil {
		t.Fatalf("caller inline data was dropped: %#v", original[0].Parts)
	}
}
