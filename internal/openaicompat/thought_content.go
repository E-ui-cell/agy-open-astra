package openaicompat

import "strings"

const (
	thinkOpenTag  = "<think>"
	thinkCloseTag = "</think>"
)

// thinkContentSplitter separates streamed message content into answer text and
// reasoning enclosed in <think>...</think> blocks. Several OpenAI-compatible
// models (DeepSeek, Qwen, and OpenRouter routing to them) embed reasoning in
// the ordinary content stream instead of a dedicated reasoning field, so the
// tags can be split across chunk boundaries.
//
// The splitter is deliberately small and allocation-light: it keeps only a
// possible partial tag between calls and never buffers the whole answer.
type thinkContentSplitter struct {
	inThink bool
	pending string
}

// Split consumes one content delta and returns the answer and thought text it
// contains. A trailing partial tag is held back until the next delta.
func (s *thinkContentSplitter) Split(delta string) (answer, thought string) {
	s.pending += delta
	var answerText, thoughtText strings.Builder
	for {
		if s.inThink {
			idx := strings.Index(s.pending, thinkCloseTag)
			if idx < 0 {
				keep := partialTagSuffix(s.pending, thinkCloseTag)
				if len(s.pending) > keep {
					thoughtText.WriteString(s.pending[:len(s.pending)-keep])
					s.pending = s.pending[len(s.pending)-keep:]
				}
				return answerText.String(), thoughtText.String()
			}
			thoughtText.WriteString(s.pending[:idx])
			s.pending = s.pending[idx+len(thinkCloseTag):]
			s.inThink = false
			continue
		}
		idx := strings.Index(s.pending, thinkOpenTag)
		if idx < 0 {
			keep := partialTagSuffix(s.pending, thinkOpenTag)
			if len(s.pending) > keep {
				answerText.WriteString(s.pending[:len(s.pending)-keep])
				s.pending = s.pending[len(s.pending)-keep:]
			}
			return answerText.String(), thoughtText.String()
		}
		answerText.WriteString(s.pending[:idx])
		s.pending = s.pending[idx+len(thinkOpenTag):]
		s.inThink = true
	}
}

// Finish flushes text still held back at the end of a response. An unterminated
// <think> block is treated as reasoning, matching how the block started.
func (s *thinkContentSplitter) Finish() (answer, thought string) {
	answer, thought = "", ""
	if s.pending == "" {
		return answer, thought
	}
	if s.inThink {
		thought = s.pending
	} else {
		answer = s.pending
	}
	s.pending = ""
	return answer, thought
}

// splitThinkBlocks is the one-shot form used for non-streaming completions.
func splitThinkBlocks(content string) (answer, thought string) {
	var s thinkContentSplitter
	answer, thought = s.Split(content)
	tailAnswer, tailThought := s.Finish()
	return answer + tailAnswer, thought + tailThought
}

// partialTagSuffix reports how many trailing bytes of s could be the start of
// tag. Tags are ASCII, so byte offsets never split a multi-byte rune.
func partialTagSuffix(s, tag string) int {
	for n := len(tag) - 1; n > 0 && n <= len(s); n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}

// reasoningDetailText extracts readable text from OpenRouter's
// reasoning_details entries. Encrypted or signature-only entries carry no
// displayable text and are ignored.
func reasoningDetailText(details []reasoningDetail) string {
	var b strings.Builder
	for _, detail := range details {
		if detail.Text == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(detail.Type)) {
		case "reasoning.text", "reasoning.summary":
			b.WriteString(detail.Text)
		}
	}
	return b.String()
}

type reasoningDetail struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
