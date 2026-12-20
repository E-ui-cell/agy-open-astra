package gemini

import "context"

type thoughtSinkKey struct{}

// WithThoughtSink attaches a separate callback for streamed thought
// summaries. When present, streaming adapters route thought deltas to the
// sink instead of prefixing "[thought] " into the ordinary text stream, so
// thought summaries never mix into the answer text.
func WithThoughtSink(ctx context.Context, sink func(string)) context.Context {
	if ctx == nil || sink == nil {
		return ctx
	}
	return context.WithValue(ctx, thoughtSinkKey{}, sink)
}

// EmitThought delivers a thought-summary delta to the context's thought sink
// when one is attached. It reports whether the delta was consumed.
func EmitThought(ctx context.Context, text string) bool {
	if ctx == nil || text == "" {
		return false
	}
	sink, ok := ctx.Value(thoughtSinkKey{}).(func(string))
	if !ok || sink == nil {
		return false
	}
	sink(text)
	return true
}
