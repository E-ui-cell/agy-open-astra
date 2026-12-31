package agent

import (
	"encoding/base64"

	"github.com/AmrUser-48/agy-open/internal/gemini"
)

// maxInlineImagesPerRequest bounds how many image parts stay attached to the
// request. Older images are replaced by a short placeholder so long
// sessions with many screenshots do not bloat every subsequent payload.
const maxInlineImagesPerRequest = 3

// inlineImagePart converts raw image bytes into an inline-data part.
func inlineImagePart(mime string, data []byte) gemini.Part {
	return gemini.Part{
		InlineData: &gemini.Blob{
			MimeType: mime,
			Data:     base64.StdEncoding.EncodeToString(data),
		},
	}
}

// trimOldInlineImages keeps the newest inline images and replaces older ones
// with a text placeholder. Nothing is removed from canonical history: only
// the request payload is trimmed.
func trimOldInlineImages(contents []gemini.Content, keep int) []gemini.Content {
	if keep < 0 {
		keep = 0
	}
	seen := 0
	changed := false
	for i := len(contents) - 1; i >= 0; i-- {
		for j := len(contents[i].Parts) - 1; j >= 0; j-- {
			if contents[i].Parts[j].InlineData == nil {
				continue
			}
			seen++
			if seen <= keep {
				continue
			}
			if !changed {
				contents = cloneContentsForImageTrim(contents)
				changed = true
			}
			contents[i].Parts[j] = gemini.Part{
				Text: "[older image removed from this request to bound payload size]",
			}
		}
	}
	return contents
}

func cloneContentsForImageTrim(contents []gemini.Content) []gemini.Content {
	out := make([]gemini.Content, len(contents))
	copy(out, contents)
	for i := range out {
		out[i].Parts = append([]gemini.Part(nil), out[i].Parts...)
	}
	return out
}
