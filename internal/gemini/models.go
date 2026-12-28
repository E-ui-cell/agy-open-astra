package gemini

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type ModelOption struct {
	ID          string
	DisplayName string
	// ContextWindowTokens is a provider-advertised input/context limit.
	// Zero means that the catalogue did not provide a reliable numeric value.
	ContextWindowTokens  int
	CountTokensSupported bool
	SupportedEfforts     []string
	DefaultEffort        string
	FilterTerms          []string
	NonChat              bool
	// ReasoningKnown distinguishes models with a documented fixed/no-effort
	// mode from providers that do not expose capability metadata.
	ReasoningKnown bool
	// Vision reports that the catalogue advertises image input for this
	// model. Attachments degrade honestly when it is false while metadata
	// exists.
	Vision bool
}

func (m ModelOption) Label() string {
	if m.DisplayName == "" || strings.EqualFold(m.DisplayName, m.ID) {
		return m.ID
	}
	return m.DisplayName
}

func (m ModelOption) Description() string {
	label := m.Label()
	if m.Vision {
		label += " · vision"
	}
	if m.NonChat {
		label += " · not a chat model"
	}
	if m.DefaultEffort != "" && len(m.SupportedEfforts) > 0 {
		return fmt.Sprintf("%s · default %s · %s", label, m.DefaultEffort, strings.Join(m.SupportedEfforts, "/"))
	}
	if len(m.SupportedEfforts) > 0 {
		return fmt.Sprintf("%s · %s", label, strings.Join(m.SupportedEfforts, "/"))
	}
	return label
}

func appendUniqueFilterTerms(existing []string, additions ...string) []string {
	seen := make(map[string]bool, len(existing)+len(additions))
	out := make([]string, 0, len(existing)+len(additions))
	for _, term := range append(append([]string(nil), existing...), additions...) {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" || seen[term] {
			continue
		}
		seen[term] = true
		out = append(out, term)
	}
	sort.Strings(out)
	return out
}

func catalogueContextTerms(inputLimit, outputLimit int) []string {
	var terms []string
	for _, value := range []int{inputLimit, outputLimit} {
		if value <= 0 {
			continue
		}
		terms = append(terms, fmt.Sprintf("context:%d", value))
		for _, bucket := range []int{8, 16, 32, 64, 128, 256, 512, 1024} {
			if value >= bucket*1024 {
				terms = append(terms, fmt.Sprintf("context:%dk", bucket))
			}
		}
	}
	return appendUniqueFilterTerms(nil, terms...)
}

// decodeGeminiAPICatalog preserves Developer API model IDs. Antigravity's
// model canonicalizer is deliberately not used for this provider.
func decodeGeminiAPICatalog(raw []byte) ([]ModelOption, error) {
	var catalog struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			OutputTokenLimit           int      `json:"outputTokenLimit"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, fmt.Errorf("decode Gemini Developer API catalog: %w", err)
	}
	options := make([]ModelOption, 0, len(catalog.Models))
	seen := make(map[string]bool)
	for _, item := range catalog.Models {
		id := strings.TrimSpace(strings.TrimPrefix(item.Name, "models/"))
		if id == "" || seen[id] {
			continue
		}
		if len(item.SupportedGenerationMethods) > 0 {
			supported := false
			for _, method := range item.SupportedGenerationMethods {
				if strings.EqualFold(method, "generateContent") {
					supported = true
					break
				}
			}
			if !supported {
				continue
			}
		}
		seen[id] = true
		label := strings.TrimSpace(item.DisplayName)
		if label == "" {
			label = id
		}
		countTokensSupported := false
		for _, method := range item.SupportedGenerationMethods {
			if strings.EqualFold(strings.TrimSpace(method), "countTokens") {
				countTokensSupported = true
				break
			}
		}
		option := ModelOption{
			ID: id, DisplayName: label, ContextWindowTokens: item.InputTokenLimit,
			CountTokensSupported: countTokensSupported,
		}
		for _, method := range item.SupportedGenerationMethods {
			method = strings.ToLower(strings.TrimSpace(method))
			if method != "" {
				option.FilterTerms = appendUniqueFilterTerms(option.FilterTerms, "method:"+method)
			}
			if method == "generatecontent" {
				option.FilterTerms = appendUniqueFilterTerms(option.FilterTerms, "task:chat")
			}
		}
		option.FilterTerms = appendUniqueFilterTerms(option.FilterTerms, catalogueContextTerms(item.InputTokenLimit, item.OutputTokenLimit)...)
		options = append(options, option)
	}
	if len(options) == 0 {
		return nil, errors.New("Gemini Developer API returned no selectable generateContent models")
	}
	sort.Slice(options, func(i, j int) bool {
		return strings.ToLower(options[i].ID) < strings.ToLower(options[j].ID)
	})
	return options, nil
}

func decodeModelCatalog(raw []byte) ([]ModelOption, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decode model catalog: %w", err)
	}

	var out []ModelOption
	seenID := map[string]bool{}
	for _, key := range []string{"models", "modelInfos", "availableModels", "availableModelInfos"} {
		payload, ok := envelope[key]
		if !ok {
			continue
		}
		items, err := decodeModelItems(payload)
		if err != nil {
			return nil, fmt.Errorf("decode %s: %w", key, err)
		}
		for _, item := range items {
			item.ID = normalizeDiscoveredModelID(item.ID)
			if item.ID == "" || isClearlyInternalModel(item) || seenID[item.ID] {
				continue
			}
			// Executable IDs are authoritative. Display names are provider-supplied
			// presentation metadata and may be stale, misleading, or duplicated.
			// Keep every distinct ID even when two entries share the same label.
			seenID[item.ID] = true
			item.FilterTerms = appendUniqueFilterTerms(item.FilterTerms, "task:chat")
			item.SupportedEfforts = uniqueLower(item.SupportedEfforts)
			if item.DefaultEffort != "" {
				item.DefaultEffort = strings.ToLower(item.DefaultEffort)
			}
			sort.SliceStable(item.SupportedEfforts, func(i, j int) bool {
				return effortRank(item.SupportedEfforts[i]) < effortRank(item.SupportedEfforts[j])
			})
			out = append(out, item)
		}
		if len(out) > 0 {
			break
		}
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("Antigravity returned no selectable current models")
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := modelRank(out[i].ID), modelRank(out[j].ID)
		if ri != rj {
			return ri < rj
		}
		li, lj := strings.ToLower(out[i].Label()), strings.ToLower(out[j].Label())
		return li < lj
	})
	return out, nil
}

func effortRank(level string) int {
	switch strings.ToLower(level) {
	case "low":
		return 0
	case "medium":
		return 1
	case "high":
		return 2
	default:
		return 3
	}
}

func modelRank(id string) int {
	order := []string{
		"gemini-3.8-flash-high",
		"gemini-3.8-flash-medium",
		"gemini-3.8-flash-low",
		"gemini-3.7-flash-high",
		"gemini-3.7-flash-medium",
		"gemini-3.7-flash-low",
		"gemini-3.6-flash-high",
		"gemini-3.6-flash-medium",
		"gemini-3.6-flash-low",
		"gemini-3.1-pro-high",
		"gemini-3.1-pro-low",
		"claude-opus-5-5-low",
		"claude-opus-5-5-medium",
		"claude-opus-5-5-high",
		"claude-sonnet-5-5-low",
		"claude-sonnet-5-5-medium",
		"claude-sonnet-5-5-high",
		"claude-sonnet-4-6",
		"claude-opus-4-6-thinking",
		"gpt-oss-120b-medium",
	}
	for i, candidate := range order {
		if id == candidate {
			return i
		}
	}
	return len(order) + 1
}

func decodeModelItems(payload json.RawMessage) ([]ModelOption, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(payload, &arr); err == nil {
		out := make([]ModelOption, 0, len(arr))
		for _, item := range arr {
			var s string
			if json.Unmarshal(item, &s) == nil {
				out = append(out, ModelOption{ID: canonicalDiscoveredModelID(s)})
				continue
			}
			var obj map[string]any
			if json.Unmarshal(item, &obj) != nil {
				continue
			}
			out = append(out, modelOptionFromMap(obj))
		}
		return out, nil
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(payload, &obj); err != nil {
		return nil, err
	}
	out := make([]ModelOption, 0, len(obj))
	for key, item := range obj {
		canonicalKey := canonicalDiscoveredModelID(key)
		var nested map[string]any
		if json.Unmarshal(item, &nested) == nil {
			m := modelOptionFromMap(nested)
			if canonicalKey != "" {
				m.ID = canonicalKey
			}
			if m.ID != "" {
				out = append(out, m)
			}
			continue
		}
		if canonicalKey != "" {
			out = append(out, ModelOption{ID: canonicalKey})
		}
	}
	return out, nil
}

func modelOptionFromMap(obj map[string]any) ModelOption {
	m := ModelOption{}
	for _, key := range []string{"displayName", "display_name", "label", "title", "name"} {
		if value, ok := obj[key].(string); ok && strings.TrimSpace(value) != "" {
			m.DisplayName = value
			break
		}
	}
	for _, key := range []string{"catalogId", "catalogID", "modelId", "modelID", "id", "slug", "model", "name"} {
		value, ok := obj[key].(string)
		if !ok {
			continue
		}
		if id := canonicalDiscoveredModelID(value); id != "" {
			m.ID = id
			break
		}
	}
	if m.ID == "" {
		m.ID = canonicalDiscoveredModelID(m.DisplayName)
	}
	// An explicit catalogue ID is authoritative. Only use a recognized display
	// name as a fallback when the provider omitted every executable ID field.
	m.SupportedEfforts = extractReasoningEfforts(obj)
	m.ContextWindowTokens = aiStudioIntValue(obj["inputTokenLimit"])
	if m.ContextWindowTokens < 0 {
		m.ContextWindowTokens = 0
	}
	for _, key := range []string{"defaultReasoningEffort", "defaultReasoningLevel", "defaultThinkingLevel"} {
		if value, ok := obj[key].(string); ok && strings.TrimSpace(value) != "" {
			m.DefaultEffort = value
			break
		}
	}
	if inferred := inferModelEffort(m.ID, m.DisplayName); inferred != "" {
		if len(m.SupportedEfforts) == 0 {
			m.SupportedEfforts = []string{inferred}
		}
		if m.DefaultEffort == "" {
			m.DefaultEffort = inferred
		}
	}
	return m
}

func extractReasoningEfforts(obj map[string]any) []string {
	var out []string
	for _, key := range []string{
		"supportedReasoningEfforts",
		"supportedReasoningLevels",
		"supportedThinkingLevels",
		"reasoningEfforts",
	} {
		value, ok := obj[key]
		if !ok {
			continue
		}
		switch items := value.(type) {
		case []any:
			for _, item := range items {
				switch v := item.(type) {
				case string:
					out = append(out, v)
				case map[string]any:
					for _, name := range []string{"reasoningEffort", "effort", "level", "value"} {
						if s, ok := v[name].(string); ok {
							out = append(out, s)
							break
						}
					}
				}
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func normalizeDiscoveredModelID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "models/")
	if strings.ContainsAny(id, " \t\r\n") || id == "" {
		return ""
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == '/') {
			return ""
		}
	}
	return id
}

func canonicalDiscoveredModelID(value string) string {
	id := normalizeDiscoveredModelID(value)
	lower := strings.ToLower(id)
	if id != "" && !isInternalModelID(lower) {
		switch lower {
		case "gemini-3.8-flash", "gemini-3.8-flash-tiered":
			return "gemini-3.8-flash-medium"
		case "gemini-3.7-flash", "gemini-3.7-flash-tiered":
			return "gemini-3.7-flash-medium"
		case "gemini-3.6-flash", "gemini-3.6-flash-tiered":
			return "gemini-3.6-flash-medium"
		case "gemini-3.1-pro":
			return "gemini-3.1-pro-high"
		case "claude-opus-5-5":
			return "claude-opus-5-5-medium"
		case "claude-sonnet-5-5":
			return "claude-sonnet-5-5-medium"
		case "claude-opus-4-6":
			return "claude-opus-4-6-thinking"
		case "gpt-oss-120b":
			return "gpt-oss-120b-medium"
		default:
			return id
		}
	}

	name := strings.ToLower(strings.TrimSpace(value))
	name = strings.ReplaceAll(name, "–", "-")
	name = strings.ReplaceAll(name, "—", "-")
	name = strings.Join(strings.Fields(name), " ")

	switch name {
	case "gemini 3.8 flash (high)", "gemini 3.8 flash high", "gemini 3.8 flash":
		return "gemini-3.8-flash-high"
	case "gemini 3.8 flash (medium)", "gemini 3.8 flash medium", "gemini 3.8 flash fast":
		return "gemini-3.8-flash-medium"
	case "gemini 3.8 flash (low)", "gemini 3.8 flash low":
		return "gemini-3.8-flash-low"
	case "gemini 3.7 flash (high)", "gemini 3.7 flash high":
		return "gemini-3.7-flash-high"
	case "gemini 3.7 flash (medium)", "gemini 3.7 flash medium", "gemini 3.7 flash fast", "gemini 3.7 flash":
		return "gemini-3.7-flash-medium"
	case "gemini 3.7 flash (low)", "gemini 3.7 flash low":
		return "gemini-3.7-flash-low"
	case "gemini 3.6 flash (high)", "gemini 3.6 flash high":
		return "gemini-3.6-flash-high"
	case "gemini 3.6 flash (medium)", "gemini 3.6 flash medium", "gemini 3.6 flash fast", "gemini 3.6 flash":
		return "gemini-3.6-flash-medium"
	case "gemini 3.6 flash (low)", "gemini 3.6 flash low":
		return "gemini-3.6-flash-low"
	case "gemini 3.1 pro (high)", "gemini 3.1 pro high", "gemini 3.1 pro":
		return "gemini-3.1-pro-high"
	case "gemini 3.1 pro (low)", "gemini 3.1 pro low":
		return "gemini-3.1-pro-low"
	case "claude opus 5.5 (low)", "claude opus 5.5 thinking low":
		return "claude-opus-5-5-low"
	case "claude opus 5.5 (medium)", "claude opus 5.5 thinking medium", "claude opus 5.5 (thinking)":
		return "claude-opus-5-5-medium"
	case "claude opus 5.5 (high)", "claude opus 5.5 thinking high":
		return "claude-opus-5-5-high"
	case "claude sonnet 5.5 (low)", "claude sonnet 5.5 thinking low":
		return "claude-sonnet-5-5-low"
	case "claude sonnet 5.5 (medium)", "claude sonnet 5.5 thinking medium", "claude sonnet 5.5 (thinking)":
		return "claude-sonnet-5-5-medium"
	case "claude sonnet 5.5 (high)", "claude sonnet 5.5 thinking high":
		return "claude-sonnet-5-5-high"
	case "claude sonnet 4.6 (thinking)", "claude sonnet 4.6":
		return "claude-sonnet-4-6"
	case "claude opus 4.6 (thinking)", "claude opus 4.6":
		return "claude-opus-4-6-thinking"
	case "gpt-oss 120b (medium)", "gpt-oss 120b":
		return "gpt-oss-120b-medium"
	}
	return ""
}

func isClearlyInternalModel(m ModelOption) bool {
	id := strings.ToLower(strings.TrimSpace(m.ID))
	// Keep provider IDs opaque. A suffix such as "-disabled" or "-image"
	// is not sufficient evidence that an entry is unusable by this transport.
	if isInternalModelID(id) {
		return true
	}
	label := strings.ToLower(strings.TrimSpace(m.DisplayName))
	for _, marker := range []string{
		"internal", "helper", "embedding", "tab completion", "autocomplete",
		"chat helper", "router", "summarizer",
	} {
		if strings.Contains(label, marker) {
			return true
		}
	}
	return false
}

func isInternalModelID(id string) bool {
	return strings.HasPrefix(id, "model_") ||
		strings.HasPrefix(id, "chat_") ||
		strings.HasPrefix(id, "tab_")
}

func inferModelEffort(id, display string) string {
	id = strings.ToLower(id)
	for _, level := range []string{"low", "medium", "high"} {
		if strings.HasSuffix(id, "-"+level) || strings.Contains(strings.ToLower(display), "("+level+")") {
			return level
		}
	}
	return ""
}

func uniqueLower(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, value := range in {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
