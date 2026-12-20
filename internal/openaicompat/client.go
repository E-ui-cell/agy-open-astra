package openaicompat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AmrUser-48/agy-open/internal/auth"
	"github.com/AmrUser-48/agy-open/internal/gemini"
	tokenusage "github.com/AmrUser-48/agy-open/internal/usage"
)

const (
	DefaultBaseURL       = "http://127.0.0.1:11434/v1"
	DefaultOpenRouterURL = "https://openrouter.ai/api/v1"
	DefaultGroqURL       = "https://api.groq.com/openai/v1"
	DefaultNVIDIAURL     = "https://integrate.api.nvidia.com/v1"
	maxErrorBytes        = 1 << 20
	maxBodyBytes         = 32 << 20
)

type Client struct {
	Model         string
	BaseURL       string
	APIKey        string
	HTTP          *http.Client
	Headers       map[string]string
	RequireAPIKey bool
	ModelPrefix   string
	APIKeyError   string
	Provider      string

	modelOptionsMu sync.RWMutex
	modelOptions   map[string]gemini.ModelOption

	rateLimiter      *NVIDIARateLimiter
	groqQuotaLimiter *GroqQuotaLimiter
	maxOutputTokens  int
	retryOn429       bool
	maxBackoff       time.Duration
}

func New(model, baseURL string) (*Client, error) {
	return NewWithAPIKey(model, baseURL, "")
}

// NewWithAPIKey keeps API-key selection outside the transport constructor.
func NewWithAPIKey(model, baseURL, apiKey string) (*Client, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	normalized, err := normalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 16
	transport.MaxIdleConnsPerHost = 8
	// Honor the Windows system proxy (and AGY_* proxy overrides) instead of
	// bypassing it on corporate networks.
	transport.Proxy = auth.ProxyForRequest
	return &Client{
		Model:   strings.TrimSpace(model),
		BaseURL: normalized,
		APIKey:  strings.TrimSpace(apiKey),
		HTTP:    &http.Client{Transport: transport},
	}, nil
}

// NewOpenRouter creates the OpenRouter Chat Completions client and required
// application-identification headers. The credential is supplied separately.
func NewOpenRouter(model, apiKey string) (*Client, error) {
	if strings.TrimSpace(model) == "" {
		model = "openrouter/auto"
	}
	client, err := NewWithAPIKey(model, DefaultOpenRouterURL, apiKey)
	if err != nil {
		return nil, err
	}
	client.RequireAPIKey = true
	client.Provider = "openrouter"
	client.Headers = map[string]string{
		"HTTP-Referer": "https://github.com/AmrUser-48/agy-open",
		"X-Title":      "agy-open",
	}
	return client, nil
}

// NewGroq creates a Groq API client. Model names remain visibly namespaced as
// groq:<provider-model-id> in AGY; only the provider model ID is sent upstream.
func NewGroq(model, apiKey string) (*Client, error) {
	return NewGroqWithSettings(model, apiKey, 0, 0, 2048, true, 30)
}

// NewGroqWithSettings preserves the legacy two-dimensional settings API.
// New integrations should use NewGroqWithQuotaSettings.
func NewGroqWithSettings(model, apiKey string, rpm, tpm, maxOutputTokens int, retryOn429 bool, maxBackoffSeconds int) (*Client, error) {
	return NewGroqWithQuotaSettings(model, apiKey, GroqQuotaLimits{RPM: rpm, TPM: tpm}, maxOutputTokens, retryOn429, maxBackoffSeconds)
}

// NewGroqWithQuotaSettings applies independent Groq request and token budgets.
func NewGroqWithQuotaSettings(model, apiKey string, limits GroqQuotaLimits, maxOutputTokens int, retryOn429 bool, maxBackoffSeconds int) (*Client, error) {
	model = strings.TrimSpace(model)
	model = strings.TrimPrefix(model, "groq:")
	if model == "" {
		model = "qwen/qwen3.8-27b"
	}
	if isGroqSpeechModel(model) {
		return nil, fmt.Errorf("Groq model %q is a speech model, not a chat-completions model; use its documented audio endpoint", model)
	}
	client, err := NewWithAPIKey("groq:"+model, DefaultGroqURL, apiKey)
	if err != nil {
		return nil, err
	}
	if maxOutputTokens < 1 || maxOutputTokens > 131072 {
		return nil, fmt.Errorf("Groq max output tokens must be between 1 and 131072")
	}
	if maxBackoffSeconds < 1 || maxBackoffSeconds > 300 {
		return nil, fmt.Errorf("Groq max backoff must be between 1 and 300 seconds")
	}
	limiter, err := sharedGroqQuotaLimiter(DefaultGroqURL, limits)
	if err != nil {
		return nil, err
	}
	client.RequireAPIKey = true
	client.Provider = "groq"
	client.ModelPrefix = "groq:"
	client.APIKeyError = "Groq requires an API key; run 'agy login groq --with-api-key' or set GROQ_API_KEY"
	client.groqQuotaLimiter = limiter
	client.maxOutputTokens = maxOutputTokens
	client.retryOn429 = retryOn429
	client.maxBackoff = time.Duration(maxBackoffSeconds) * time.Second
	return client, nil
}

// NewNVIDIA creates an NVIDIA API Catalog client. Model IDs keep the
// nvidia: namespace inside AGY; only the upstream NVIDIA model ID is sent.
func NewNVIDIA(model, apiKey string) (*Client, error) {
	return NewNVIDIAWithSettings(model, apiKey, 38, 0, nvidiaDefaultMaxOutput, true, int(nvidiaDefaultMaxBackoff/time.Second))
}

// NewNVIDIAWithLimits creates an NVIDIA client using the configured limits.
// It retains the original constructor contract and uses the default retry policy.
func NewNVIDIAWithLimits(model, apiKey string, rpm, tpm, maxOutputTokens int) (*Client, error) {
	return NewNVIDIAWithSettings(model, apiKey, rpm, tpm, maxOutputTokens, true, int(nvidiaDefaultMaxBackoff/time.Second))
}

// NewNVIDIAWithSettings creates an NVIDIA client with TUI-configurable RPM,
// TPM, completion-token, 429-retry, and fallback-backoff settings.
func NewNVIDIAWithSettings(model, apiKey string, rpm, tpm, maxOutputTokens int, retryOn429 bool, maxBackoffSeconds int) (*Client, error) {
	model = strings.TrimSpace(model)
	model = strings.TrimPrefix(model, "nvidia:")
	if model == "" {
		model = "nvidia/nemotron-3-super-120b-a12b"
	}
	if maxOutputTokens < 1 || maxOutputTokens > 131072 {
		return nil, fmt.Errorf("NVIDIA max output tokens must be between 1 and 131072")
	}
	if maxBackoffSeconds < 1 || maxBackoffSeconds > 300 {
		return nil, fmt.Errorf("NVIDIA max backoff must be between 1 and 300 seconds")
	}
	limiter, err := sharedNVIDIARateLimiter(DefaultNVIDIAURL, rpm, tpm)
	if err != nil {
		return nil, err
	}
	client, err := NewWithAPIKey("nvidia:"+model, DefaultNVIDIAURL, apiKey)
	if err != nil {
		return nil, err
	}
	client.RequireAPIKey = true
	client.Provider = "nvidia"
	client.ModelPrefix = "nvidia:"
	client.APIKeyError = "NVIDIA API Catalog requires an API key; save it in /config → Provider credentials or run 'agy login nvidia --with-api-key', or set NVIDIA_API_KEY"
	client.rateLimiter = limiter
	client.maxOutputTokens = maxOutputTokens
	client.retryOn429 = retryOn429
	client.maxBackoff = time.Duration(maxBackoffSeconds) * time.Second
	return client, nil
}

func (c *Client) requestModel() string {
	if c == nil || c.ModelPrefix == "" {
		if c == nil {
			return ""
		}
		return c.Model
	}
	return strings.TrimPrefix(c.Model, c.ModelPrefix)
}

func normalizeBaseURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid local model base URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", errors.New("local model base URL must be an absolute http:// or https:// URL")
	}
	if parsed.User != nil {
		return "", errors.New("local model base URL must not contain embedded credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("local model base URL must not contain a query string or fragment")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if parsed.Path == "" {
		parsed.Path = "/v1"
	}
	if strings.HasSuffix(parsed.Path, "/chat/completions") || strings.HasSuffix(parsed.Path, "/models") {
		return "", errors.New("local model base URL must be the API prefix (usually ending in /v1), not an endpoint URL")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// ModelReasoningOption returns statically documented reasoning capabilities
// for an API model. It is used at startup before a catalogue has been loaded.
func ModelReasoningOption(provider, model string) gemini.ModelOption {
	option := gemini.ModelOption{ID: model}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "groq":
		return groqModelOption(option)
	case "nvidia":
		return nvidiaModelOption(option)
	default:
		return option
	}
}

func (c *Client) ModelName() string { return c.Model }

func (c *Client) Generate(ctx context.Context, request gemini.Request) (gemini.Content, error) {
	return c.GenerateStream(ctx, request, nil)
}

func (c *Client) GenerateStream(ctx context.Context, request gemini.Request, onText func(string)) (gemini.Content, error) {
	if c.HTTP == nil {
		return gemini.Content{}, errors.New("model HTTP client is not configured")
	}
	if c.RequireAPIKey && strings.TrimSpace(c.APIKey) == "" {
		if c.APIKeyError != "" {
			return gemini.Content{}, errors.New(c.APIKeyError)
		}
		return gemini.Content{}, errors.New("OpenRouter API key is not loaded; save it in /config → Provider credentials or use 'agy login openrouter --with-api-key'")
	}
	if c.Model == "" {
		return gemini.Content{}, errors.New("no local model is selected; run 'agy models' and choose a model ID")
	}

	level := requestEffort(request)
	if level != "" && level != "default" {
		switch c.Provider {
		case "groq":
			option := groqModelOption(gemini.ModelOption{ID: c.requestModel()})
			if !option.ReasoningKnown {
				return gemini.Content{}, fmt.Errorf("no verified reasoning-effort mapping for Groq model %q; use /effort default", c.requestModel())
			}
			if !containsEffort(option.SupportedEfforts, level) {
				return gemini.Content{}, fmt.Errorf("reasoning effort %q is not supported by Groq model %q (supported: %s)", level, c.requestModel(), strings.Join(option.SupportedEfforts, ", "))
			}
		case "nvidia":
			option := nvidiaModelOption(gemini.ModelOption{ID: c.requestModel()})
			if !option.ReasoningKnown {
				return gemini.Content{}, fmt.Errorf("no verified reasoning-effort mapping for NVIDIA model %q; use /effort default", c.requestModel())
			}
			if !containsEffort(option.SupportedEfforts, level) {
				return gemini.Content{}, fmt.Errorf("reasoning effort %q is not supported by NVIDIA model %q (supported: %s)", level, c.requestModel(), strings.Join(option.SupportedEfforts, ", "))
			}
		}
	}
	var reasoningOption *gemini.ModelOption
	if c.Provider == "openrouter" {
		level := requestEffort(request)
		if level != "" && level != "default" {
			option, ok := c.cachedModelOption(c.requestModel())
			if !ok {
				if _, listErr := c.ListModelOptions(ctx); listErr != nil {
					return gemini.Content{}, fmt.Errorf("load OpenRouter reasoning capabilities: %w", listErr)
				}
				option, ok = c.cachedModelOption(c.requestModel())
			}
			if !ok || !option.ReasoningKnown {
				return gemini.Content{}, fmt.Errorf("OpenRouter model %q does not expose reasoning capability metadata; use /effort default or choose another model", c.requestModel())
			}
			if !containsEffort(option.SupportedEfforts, level) {
				return gemini.Content{}, fmt.Errorf("reasoning effort %q is not supported by OpenRouter model %q (supported: %s)", level, c.requestModel(), strings.Join(option.SupportedEfforts, ", "))
			}
			reasoningOption = &option
		}
	}
	payload, err := buildProviderRequest(c.Provider, c.requestModel(), request, reasoningOption)
	if err != nil {
		return gemini.Content{}, err
	}
	requestUsage := c.Provider == "groq" || c.Provider == "nvidia"
	if requestUsage {
		payload["stream_options"] = map[string]any{"include_usage": true}
	}
	if (c.rateLimiter != nil || c.groqQuotaLimiter != nil) && c.maxOutputTokens > 0 {
		if c.Provider == "groq" {
			payload["max_completion_tokens"] = c.maxOutputTokens
		} else {
			payload["max_tokens"] = c.maxOutputTokens
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return gemini.Content{}, fmt.Errorf("encode local model request: %w", err)
	}
	if request.Diagnostics != nil {
		request.Diagnostics.ProviderPayloadBytes = len(raw)
		request.Diagnostics.ProviderPayloadKind = "OpenAI-compatible Chat Completions JSON body"
		request.Diagnostics.ProviderPayloadMeasured = true
	}
	tokenEstimate := 0
	if c.rateLimiter != nil {
		tokenEstimate = estimateNVIDIATokens(len(raw), c.maxOutputTokens)
	}

	// 429 and transient 5xx are different failure classes. Sharing one counter
	// made a single 429 plus one 503 exhaust the transient budget after a
	// single retry and misreport the number of retries attempted.
	rateLimitAttempts := 0
	transientAttempts := 0
	for attempt := 0; ; attempt++ {
		var groqReservation *GroqQuotaReservation
		if c.groqQuotaLimiter != nil {
			var err error
			groqReservation, err = c.groqQuotaLimiter.Reserve(ctx, estimateGroqInputTokens(len(raw)), int64(c.maxOutputTokens))
			if err != nil {
				return gemini.Content{}, fmt.Errorf("Groq request was not sent: %w", err)
			}
		}
		if c.rateLimiter != nil {
			if err := c.rateLimiter.Wait(ctx, tokenEstimate); err != nil {
				if groqReservation != nil {
					groqReservation.Release()
				}
				return gemini.Content{}, fmt.Errorf("%s request was not sent: %w", strings.ToUpper(c.Provider), err)
			}
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(raw))
		if err != nil {
			if groqReservation != nil {
				groqReservation.Release()
			}
			return gemini.Content{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if c.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
		}
		for name, value := range c.Headers {
			httpReq.Header.Set(name, value)
		}

		resp, err := c.HTTP.Do(httpReq)
		if err != nil {
			return gemini.Content{}, fmt.Errorf("local model request to %s failed: %w", c.BaseURL, err)
		}

		if c.groqQuotaLimiter != nil {
			c.groqQuotaLimiter.ObserveHeaders(resp.Header)
		}

		if resp.StatusCode == http.StatusTooManyRequests && (c.rateLimiter != nil || c.groqQuotaLimiter != nil) {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
			retryAfter := resp.Header.Get("Retry-After")
			resp.Body.Close()
			var delay time.Duration
			if c.groqQuotaLimiter != nil {
				if groqReservation != nil {
					zero := int64(0)
					groqReservation.Reconcile(&zero, &zero)
				}
				delay = groqRetryDelayForResponse(attempt, resp.Header, body, time.Now(), c.maxBackoff)
				delay = c.groqQuotaLimiter.RecordRateLimit(delay)
			} else {
				delay = nvidiaRetryDelay(attempt, retryAfter, time.Now(), c.maxBackoff)
				delay = c.rateLimiter.RecordRateLimit(delay)
			}
			providerName := c.providerLabel()
			if !c.retryOn429 {
				return gemini.Content{}, fmt.Errorf("%s API returned 429 and automatic retry is disabled (Retry-After=%q): %s", providerName, retryAfter, strings.TrimSpace(string(body)))
			}
			if rateLimitAttempts >= nvidiaMaxRetries {
				return gemini.Content{}, fmt.Errorf("%s API remained rate limited after %d retries (Retry-After=%q): %s", providerName, nvidiaMaxRetries, retryAfter, strings.TrimSpace(string(body)))
			}
			rateLimitAttempts++
			// The reservation counts this request attempt but releases its
			// token estimate because a 429 did not generate a completion.
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
			if requestUsage && unsupportedStreamUsage(resp.StatusCode, body) {
				resp.Body.Close()
				if groqReservation != nil {
					zero := int64(0)
					groqReservation.Reconcile(&zero, &zero)
				}
				requestUsage = false
				delete(payload, "stream_options")
				raw, err = json.Marshal(payload)
				if err != nil {
					return gemini.Content{}, fmt.Errorf("encode local model request without stream usage: %w", err)
				}
				if request.Diagnostics != nil {
					request.Diagnostics.ProviderPayloadBytes = len(raw)
				}
				tokenEstimate = 0
				if c.rateLimiter != nil {
					tokenEstimate = estimateNVIDIATokens(len(raw), c.maxOutputTokens)
				}
				continue
			}
			if transientHTTPStatus(resp.StatusCode) {
				resp.Body.Close()
				if groqReservation != nil {
					zero := int64(0)
					groqReservation.Reconcile(&zero, &zero)
				}
				if transientAttempts < transientMaxRetries {
					delay := transientRetryDelay(transientAttempts, resp.Header.Get("Retry-After"), time.Now())
					transientAttempts++
					select {
					case <-ctx.Done():
						return gemini.Content{}, ctx.Err()
					case <-time.After(delay):
					}
					continue
				}
				return gemini.Content{}, fmt.Errorf("%s API stayed unavailable after %d retries (%s): %s%s",
					c.providerLabel(), transientAttempts, resp.Status,
					strings.TrimSpace(string(body)), providerTransientHint(c.Provider, body))
			}
			if friendly := providerStatusError(c.Provider, c.requestModel(), resp.StatusCode, body); friendly != "" {
				return gemini.Content{}, errors.New(friendly)
			}
			if groqReservation != nil {
				zero := int64(0)
				groqReservation.Reconcile(&zero, &zero)
			}
			if c.Provider == "groq" && resp.StatusCode == http.StatusRequestEntityTooLarge {
				inputEstimate := estimateGroqInputTokens(len(raw))
				return gemini.Content{}, fmt.Errorf("Groq API returned 413 Request Entity Too Large: serialized request body is %d bytes; estimated input is about %d tokens (4 bytes/token heuristic) and reserved output is %d tokens. Reduce active context/history or tool schemas, or lower the Groq max output token setting. Local quota caps: %s. Provider quota headers: %s",
					len(raw), inputEstimate, c.maxOutputTokens, c.groqQuotaLimiter.Limits().String(), c.groqQuotaLimiter.HeaderSnapshot().String())
			}
			return gemini.Content{}, fmt.Errorf("%s API returned %s: %s", c.providerLabel(), resp.Status, strings.TrimSpace(string(body)))
		}
		if c.rateLimiter != nil {
			c.rateLimiter.RecordSuccess()
		}
		if c.groqQuotaLimiter != nil {
			c.groqQuotaLimiter.RecordSuccess()
		}

		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(contentType, "application/json") {
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
			if err != nil {
				return gemini.Content{}, fmt.Errorf("read local model response: %w", err)
			}
			result, err := decodeCompletion(body, gemini.RequestIncludesThoughts(request))
			if err != nil {
				return gemini.Content{}, err
			}
			if result.Usage != nil {
				result.Usage.Provider = c.Provider
				result.Usage.Model = c.requestModel()
			}
			if groqReservation != nil {
				groqReservation.ReconcileUsage(result.Usage)
			}
			if onText != nil {
				for _, part := range result.Parts {
					if part.Text != "" {
						if part.Thought && gemini.EmitThought(ctx, part.Text) {
							continue
						}
						if part.Thought {
							onText("[thought] ")
						}
						onText(part.Text)
					}
				}
			}
			return result, nil
		}
		result, err := c.readStream(ctx, resp.Body, onText, gemini.RequestIncludesThoughts(request))
		if err != nil {
			return gemini.Content{}, err
		}
		if groqReservation != nil {
			groqReservation.ReconcileUsage(result.Usage)
		}
		return result, nil
	}
}

func unsupportedStreamUsage(status int, body []byte) bool {
	if status != http.StatusBadRequest {
		return false
	}
	message := strings.ToLower(string(body))
	return strings.Contains(message, "stream_options") || strings.Contains(message, "include_usage")
}

// providerLabel names the provider in user-facing errors without leaking the
// internal empty-provider default into the message.
func (c *Client) providerLabel() string {
	if c.Provider != "" {
		return strings.ToUpper(c.Provider)
	}
	return "LOCAL MODEL"
}

// transientHTTPStatus reports whether a response status is a short-lived
// server-side failure worth retrying. NVIDIA's hosted catalog intermittently
// answers 500/502/503/504 - for example "content safety screening is
// temporarily unavailable" right after an image attachment - while the model
// itself stays healthy, and retrying the same request succeeds.
func transientHTTPStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// transientMaxRetries bounds automatic retries of transient 5xx responses so a
// persistently broken endpoint cannot stall an agent run for minutes.
const transientMaxRetries = 2

// transientRetryDelay keeps transient-failure backoff short and bounded; a
// Retry-After hint from the provider, when present, is honored as a minimum.
func transientRetryDelay(attempt int, retryAfter string, now time.Time) time.Duration {
	delay := nvidiaRetryDelay(attempt, retryAfter, now, 8*time.Second)
	if delay < 250*time.Millisecond {
		delay = 250 * time.Millisecond
	}
	return delay
}

// providerStatusError maps provider-side failures with a known cause to an
// actionable message. The NVIDIA catalog serves some model endpoints through
// hosted functions that can be degraded or retired server-side; surfacing the
// raw JSON hides the practical next step (choose another model).
func providerStatusError(provider, model string, status int, body []byte) string {
	if provider != "nvidia" {
		return ""
	}
	switch status {
	case http.StatusBadRequest:
		if strings.Contains(strings.ToLower(string(body)), "degraded function cannot be invoked") {
			return fmt.Sprintf("NVIDIA model %q is degraded on NVIDIA's servers right now (their hosted endpoint refused to serve it: %s). This is an NVIDIA-side outage, not your setup: switch to another model with /model and try again later.",
				model, truncateProviderBody(body))
		}
	case http.StatusGone:
		return fmt.Sprintf("NVIDIA model %q was removed from the NVIDIA API catalog (HTTP 410). Pick a different model with /model.", model)
	}
	return ""
}

// providerTransientHint appends a provider-specific explanation once transient
// retries are exhausted.
func providerTransientHint(provider string, body []byte) string {
	if provider == "nvidia" && strings.Contains(strings.ToLower(string(body)), "content safety screening") {
		return " (NVIDIA's image content-safety screening was unavailable; retry in a moment or resend without the most recent image)"
	}
	return ""
}

// providerAcceptsModalityImages reports whether an architecture
// input-modalities list includes images.
func providerAcceptsModalityImages(modalities []string) bool {
	for _, modality := range modalities {
		if strings.EqualFold(strings.TrimSpace(modality), "image") {
			return true
		}
	}
	return false
}

// ModelAcceptsImages reports whether the cached catalogue entry for the
// model advertises image input. known is false when no metadata is available
// for the model, so callers can distinguish "no" from "unknown".
func (c *Client) ModelAcceptsImages(model string) (supported, known bool) {
	if c.Provider != "nvidia" && c.Provider != "groq" && c.Provider != "openrouter" {
		return false, false
	}
	option, ok := c.cachedModelOption(model)
	if !ok {
		return false, false
	}
	return option.Vision, true
}

// LookupModelOption returns the cached catalogue metadata for a model after
// a successful /models listing. The bool reports whether metadata exists.
func (c *Client) LookupModelOption(model string) (gemini.ModelOption, bool) {
	return c.cachedModelOption(model)
}

func truncateProviderBody(body []byte) string {
	text := strings.TrimSpace(string(body))
	const limit = 220
	if len(text) > limit {
		return text[:limit] + "..."
	}
	return text
}

func (c *Client) readStream(ctx context.Context, body io.Reader, onText func(string), includeThoughts bool) (gemini.Content, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	var text strings.Builder
	var thought strings.Builder
	var thinkSplitter thinkContentSplitter
	lastDeltaWasThought := false
	emitDelta := func(value string, isThought bool) {
		if value == "" {
			return
		}
		if isThought {
			thought.WriteString(value)
		} else {
			text.WriteString(value)
		}
		if onText != nil {
			if isThought {
				if gemini.EmitThought(ctx, value) {
					lastDeltaWasThought = true
					return
				}
				if !lastDeltaWasThought {
					onText("[thought] ")
				}
			}
			onText(value)
		}
		lastDeltaWasThought = isThought
	}
	toolCalls := make(map[int]*streamedToolCall)
	var providerUsage *tokenusage.TokenUsage
	finished := false
	finishReason := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			finished = true
			break
		}

		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Model   string          `json:"model"`
			Usage   map[string]any  `json:"usage"`
			Choices []struct {
				Index int `json:"index"`
				Delta struct {
					Content          string            `json:"content"`
					Reasoning        string            `json:"reasoning"`
					ReasoningContent string            `json:"reasoning_content"`
					ReasoningDetails []reasoningDetail `json:"reasoning_details"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return gemini.Content{}, fmt.Errorf("decode local model stream chunk: %w", err)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return gemini.Content{}, fmt.Errorf("local model stream error: %s", decodeError(chunk.Error))
		}
		if parsed := tokenusage.FromOpenAIChatCompletion(c.Provider, c.requestModel(), chunk.Usage); parsed != nil {
			providerUsage = parsed
			if chunk.Model != "" {
				providerUsage.Model = chunk.Model
			}
		}

		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil {
				finished = true
				finishReason = strings.ToLower(strings.TrimSpace(*choice.FinishReason))
			}
			if includeThoughts {
				reasoningDelta := choice.Delta.Reasoning
				if reasoningDelta == "" {
					reasoningDelta = choice.Delta.ReasoningContent
				}
				if reasoningDelta == "" {
					reasoningDelta = reasoningDetailText(choice.Delta.ReasoningDetails)
				}
				emitDelta(reasoningDelta, true)
			}
			if delta := choice.Delta.Content; delta != "" {
				// Some models embed reasoning in the content stream as
				// <think>...</think>. Split it so it follows the same
				// visibility preference as dedicated reasoning fields.
				answer, thoughtPart := thinkSplitter.Split(delta)
				if includeThoughts {
					emitDelta(thoughtPart, true)
				}
				emitDelta(answer, false)
			}
			for _, update := range choice.Delta.ToolCalls {
				call := toolCalls[update.Index]
				if call == nil {
					call = &streamedToolCall{}
					toolCalls[update.Index] = call
				}
				// OpenAI-compatible providers send call IDs and function names as
				// complete fields; later chunks may repeat them. Set rather than
				// concatenate so repeated metadata cannot corrupt the call.
				if update.ID != "" {
					call.ID = update.ID
				}
				if update.Function.Name != "" {
					call.Name = update.Function.Name
				}
				if update.Function.Arguments != "" {
					call.Arguments.WriteString(update.Function.Arguments)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return gemini.Content{}, fmt.Errorf("read local model stream: %w", err)
	}
	if !finished {
		return gemini.Content{}, errors.New("local model stream ended before [DONE] or finish_reason")
	}
	if finishReason == "length" || finishReason == "max_tokens" {
		return gemini.Content{}, fmt.Errorf("%s completion reached max_tokens; response was truncated", strings.ToUpper(c.Provider))
	}

	result := gemini.Content{Role: "model", Usage: providerUsage}
	if answer, thoughtPart := thinkSplitter.Finish(); answer != "" || thoughtPart != "" {
		if includeThoughts {
			emitDelta(thoughtPart, true)
		}
		emitDelta(answer, false)
	}
	if value := thought.String(); value != "" && includeThoughts {
		result.Parts = append(result.Parts, gemini.Part{Text: value, Thought: true})
	}
	if value := text.String(); value != "" {
		result.Parts = append(result.Parts, gemini.Part{Text: value})
	}
	indices := make([]int, 0, len(toolCalls))
	for index := range toolCalls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		call := toolCalls[index]
		decoded, err := decodeToolArguments(call.Arguments.String())
		if err != nil {
			return gemini.Content{}, fmt.Errorf("decode local model tool call %q: %w", call.Name, err)
		}
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("local-tool-%d", index)
		}
		if strings.TrimSpace(call.Name) == "" {
			return gemini.Content{}, fmt.Errorf("local model returned a tool call without a function name")
		}
		result.Parts = append(result.Parts, gemini.Part{FunctionCall: &gemini.FunctionCall{
			ID: id, Name: call.Name, Args: decoded,
		}})
	}
	if len(result.Parts) == 0 {
		return gemini.Content{}, errors.New("local model returned an empty completion")
	}
	return result, nil
}

type streamedToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	options, err := c.ListModelOptions(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]string, 0, len(options))
	for _, option := range options {
		models = append(models, option.ID)
	}
	return models, nil
}

func (c *Client) ListModelOptions(ctx context.Context) ([]gemini.ModelOption, error) {
	if c.HTTP == nil {
		return nil, errors.New("model HTTP client is not configured")
	}
	if c.RequireAPIKey && strings.TrimSpace(c.APIKey) == "" {
		if c.APIKeyError != "" {
			return nil, errors.New(c.APIKeyError)
		}
		return nil, errors.New("OpenRouter API key is not loaded; save it in /config → Provider credentials or use 'agy login openrouter --with-api-key'")
	}
	modelListURL := c.BaseURL + "/models"
	if c.Provider == "openrouter" {
		// OpenRouter defaults this endpoint to text outputs; request all
		// modalities so audio/embedding entries can be tagged and filtered.
		modelListURL += "?output_modalities=all"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelListURL, nil)
	if err != nil {
		return nil, err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	for name, value := range c.Headers {
		req.Header.Set(name, value)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list local models from %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		return nil, fmt.Errorf("local models API returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var catalog struct {
		Data []struct {
			ID                  string   `json:"id"`
			Name                string   `json:"name"`
			Object              string   `json:"object"`
			SupportedParameters []string `json:"supported_parameters"`
			Architecture        struct {
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
			ContextLength int `json:"context_length"`
			ContextWindow int `json:"context_window"`
			Pricing       struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
			Reasoning *openRouterCatalogReasoning `json:"reasoning"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&catalog); err != nil {
		return nil, fmt.Errorf("decode local model catalog: %w", err)
	}
	seen := make(map[string]bool)
	options := make([]gemini.ModelOption, 0, len(catalog.Data))
	for _, item := range catalog.Data {
		providerID := strings.TrimSpace(item.ID)
		if providerID == "" {
			continue
		}
		id := providerID
		if c.ModelPrefix != "" && !strings.HasPrefix(id, c.ModelPrefix) {
			id = c.ModelPrefix + id
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(item.Name)
		if label == "" || c.ModelPrefix != "" {
			label = id
		}
		option := gemini.ModelOption{ID: id, DisplayName: label}
		if c.Provider == "openrouter" && item.ContextLength > 0 {
			option.ContextWindowTokens = item.ContextLength
		} else if item.ContextWindow > 0 {
			// Groq documents context_window in its model list. Other
			// compatible APIs are accepted only when they return this field.
			option.ContextWindowTokens = item.ContextWindow
		}
		switch c.Provider {
		case "openrouter":
			option = openRouterModelOption(option, item.SupportedParameters, item.Reasoning)
			if providerAcceptsModalityImages(item.Architecture.InputModalities) {
				option.Vision = true
			}
			option.FilterTerms = appendUniqueTerms(option.FilterTerms, openRouterFilterTerms(
				item.Architecture.InputModalities,
				item.Architecture.OutputModalities,
				item.ContextLength,
				item.Pricing.Prompt,
				item.Pricing.Completion,
			)...)
		case "groq":
			option = groqModelOption(option)
		case "nvidia":
			option = nvidiaModelOption(option)
			option.FilterTerms = appendUniqueTerms(option.FilterTerms, "task:chat", "api:chat-completions")
		}
		options = append(options, option)
	}
	if c.Provider == "groq" {
		options = appendGroqSpeechModels(options)
	}
	c.rememberModelOptions(options)
	if len(options) == 0 {
		return nil, errors.New("local model server returned no models from /models")
	}
	sort.Slice(options, func(i, j int) bool { return options[i].ID < options[j].ID })
	return options, nil
}

func buildRequest(model string, request gemini.Request) (map[string]any, error) {
	return buildProviderRequest("", model, request, nil)
}

func buildProviderRequest(provider, model string, request gemini.Request, reasoningOption *gemini.ModelOption) (map[string]any, error) {
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("model ID is required")
	}
	messages := make([]chatMessage, 0, len(request.Contents)+1)
	instructions := contentText(request.SystemInstruction.Parts)
	if strings.TrimSpace(instructions) != "" {
		messages = append(messages, chatMessage{Role: "system", Content: instructions})
	}
	for _, content := range request.Contents {
		role := "user"
		if content.Role == "model" || content.Role == "assistant" {
			role = "assistant"
		}

		var textParts []string
		var calls []chatToolCall
		var responses []chatMessage
		var imageParts []map[string]any
		for _, part := range content.Parts {
			switch {
			case part.Text != "":
				textParts = append(textParts, part.Text)
			case part.InlineData != nil:
				imageParts = append(imageParts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": part.InlineData.DataURL()},
				})
			case part.FunctionCall != nil:
				args, err := json.Marshal(part.FunctionCall.Args)
				if err != nil {
					return nil, fmt.Errorf("encode tool call %q arguments: %w", part.FunctionCall.Name, err)
				}
				id := part.FunctionCall.ID
				if id == "" {
					id = fmt.Sprintf("agy-tool-%d", len(calls))
				}
				calls = append(calls, chatToolCall{
					ID: id, Type: "function",
					Function: chatFunctionCall{Name: part.FunctionCall.Name, Arguments: string(args)},
				})
			case part.FunctionResponse != nil:
				value, ok := part.FunctionResponse.Response["output"]
				if !ok {
					value = part.FunctionResponse.Response
				}
				output, err := stringify(value)
				if err != nil {
					return nil, fmt.Errorf("encode tool response %q: %w", part.FunctionResponse.Name, err)
				}
				responses = append(responses, chatMessage{
					Role: "tool", ToolCallID: part.FunctionResponse.ID, Content: output,
				})
			}
		}
		if len(calls) > 0 {
			message := chatMessage{Role: "assistant", ToolCalls: calls}
			if len(textParts) > 0 {
				message.Content = strings.Join(textParts, "\n")
			}
			messages = append(messages, message)
		} else if len(textParts) > 0 || len(imageParts) > 0 {
			text := strings.Join(textParts, "\n")
			if len(imageParts) == 0 {
				messages = append(messages, chatMessage{Role: role, Content: text})
			} else {
				// Multimodal message: OpenAI-compatible content-parts array
				// carrying text plus image_url data URLs.
				parts := make([]map[string]any, 0, len(imageParts)+1)
				if strings.TrimSpace(text) != "" {
					parts = append(parts, map[string]any{"type": "text", "text": text})
				}
				parts = append(parts, imageParts...)
				messages = append(messages, chatMessage{Role: role, Content: parts})
			}
		}
		messages = append(messages, responses...)
	}

	// sanitizeToolCallMessages repairs histories left inconsistent by an
	// interrupted run: an assistant message with tool_calls whose results
	// were never recorded. Providers such as NVIDIA reject the entire
	// request in that case ("DEGRADED function cannot be invoked"), which
	// would make the session permanently unusable. Drop the unanswered
	// calls, and tool results without a matching call. If sanitizing
	// removes every message, keep the original history so the request
	// still reaches the provider and fails there with a clear error
	// instead of silently dropping the conversation.
	if sanitized := sanitizeToolCallMessages(messages); len(sanitized) > 0 {
		messages = sanitized
	}

	if len(messages) == 0 {
		return nil, errors.New("chat request has no messages")
	}

	payload := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if request.GenerationConfig != nil {
		if temperature, ok := request.GenerationConfig["temperature"]; ok {
			payload["temperature"] = temperature
		}
		if mime, _ := request.GenerationConfig["responseMimeType"].(string); strings.EqualFold(strings.TrimSpace(mime), "application/json") {
			payload["response_format"] = map[string]any{"type": "json_object"}
		}
		level := requestEffort(request)
		if provider == "nvidia" {
			// NVIDIA exposes model-specific reasoning controls. Thought-summary
			// visibility is handled only when decoding the returned content.
			applyNVIDIAReasoning(payload, model, level)
		} else if level != "" && level != "default" {
			switch provider {
			case "groq":
				option := groqModelOption(gemini.ModelOption{ID: model})
				if containsEffort(option.SupportedEfforts, level) {
					mappedLevel := level
					if mappedLevel == "xhigh" {
						mappedLevel = "high"
					}
					payload["reasoning_effort"] = mappedLevel
				}
			case "openrouter":
				if reasoningOption != nil && containsEffort(reasoningOption.SupportedEfforts, level) {
					payload["reasoning"] = map[string]any{"effort": level}
				}
			}
		}
	}
	if provider == "groq" {
		// Groq exposes reasoning separately from final content. This flag
		// controls response visibility; reasoning_effort remains independent.
		payload["include_reasoning"] = gemini.RequestIncludesThoughts(request)
	}
	if tools := chatTools(request.Tools); len(tools) > 0 {
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
		// Groq documents local tool use but not parallel calls for GPT-OSS.
		if provider == "groq" && strings.HasPrefix(strings.ToLower(model), "openai/gpt-oss-") {
			payload["parallel_tool_calls"] = false
		}
	}
	return payload, nil
}

// requestEffort extracts Agy's provider-neutral effort setting from the
// Gemini-shaped internal request.
func requestEffort(request gemini.Request) string {
	if request.GenerationConfig == nil {
		return ""
	}
	thinking, ok := request.GenerationConfig["thinkingConfig"].(map[string]any)
	if !ok {
		return ""
	}
	level, _ := thinking["thinkingLevel"].(string)
	return strings.ToLower(strings.TrimSpace(level))
}

func containsEffort(levels []string, level string) bool {
	for _, candidate := range levels {
		if strings.EqualFold(candidate, level) {
			return true
		}
	}
	return false
}

var openRouterEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

func normalizeEffortList(levels []string) []string {
	out := make([]string, 0, len(levels))
	for _, level := range levels {
		level = strings.ToLower(strings.TrimSpace(level))
		if containsEffort(openRouterEfforts, level) && !containsEffort(out, level) {
			out = append(out, level)
		}
	}
	return out
}

type openRouterCatalogReasoning struct {
	SupportedEfforts []string `json:"supported_efforts"`
	DefaultEffort    string   `json:"default_effort"`
	Mandatory        bool     `json:"mandatory"`
}

func openRouterModelOption(option gemini.ModelOption, parameters []string, reasoning *openRouterCatalogReasoning) gemini.ModelOption {
	hasReasoningParameter := false
	for _, parameter := range parameters {
		if strings.EqualFold(strings.TrimSpace(parameter), "reasoning") {
			hasReasoningParameter = true
			break
		}
	}
	if parameters != nil || reasoning != nil {
		option.ReasoningKnown = true
	}
	if !hasReasoningParameter && reasoning == nil {
		return option
	}
	if reasoning == nil {
		return option
	}
	if reasoning.SupportedEfforts == nil {
		option.SupportedEfforts = append([]string(nil), openRouterEfforts...)
	} else {
		option.SupportedEfforts = normalizeEffortList(reasoning.SupportedEfforts)
	}
	if reasoning != nil {
		option.DefaultEffort = strings.ToLower(strings.TrimSpace(reasoning.DefaultEffort))
		if reasoning.Mandatory {
			filtered := option.SupportedEfforts[:0]
			for _, effort := range option.SupportedEfforts {
				if effort != "none" {
					filtered = append(filtered, effort)
				}
			}
			option.SupportedEfforts = filtered
		}
	}
	if option.DefaultEffort == "" && len(option.SupportedEfforts) > 0 {
		option.DefaultEffort = "medium"
	}
	return option
}

func groqModelOption(option gemini.ModelOption) gemini.ModelOption {
	id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(option.ID), "groq:"))
	// Groq's catalogue has no modality metadata; the Llama 4 chat models are
	// the documented vision-capable entries.
	if strings.HasPrefix(id, "meta/llama-4-scout") || strings.HasPrefix(id, "meta/llama-4-maverick") {
		option.Vision = true
		option.FilterTerms = appendUniqueTerms(option.FilterTerms, "input:image")
	}
	switch id {
	case "whisper-large-v3", "whisper-large-v3-turbo":
		option.NonChat = true
		option.FilterTerms = appendUniqueTerms(option.FilterTerms, "task:stt", "input:audio", "output:text", "price:paid", "api:audio-transcriptions")
	case "canopylabs/orpheus-v1-english", "canopylabs/orpheus-arabic-saudi":
		option.NonChat = true
		option.FilterTerms = appendUniqueTerms(option.FilterTerms, "task:tts", "input:text", "output:audio", "price:paid", "api:audio-speech")
	default:
		option.FilterTerms = appendUniqueTerms(option.FilterTerms, "task:chat", "api:chat-completions")
	}
	switch {
	case strings.HasPrefix(id, "qwen/qwen3.8-27b"):
		option.ReasoningKnown = true
		option.SupportedEfforts = []string{"none", "low", "medium", "high"}
		option.DefaultEffort = "none"
	case strings.HasPrefix(id, "openai/gpt-oss-20b"), strings.HasPrefix(id, "openai/gpt-oss-120b"):
		option.ReasoningKnown = true
		option.SupportedEfforts = []string{"low", "medium", "high"}
		option.DefaultEffort = "medium"
	case strings.Contains(id, "muse-spark-open"):
		option.ReasoningKnown = true
		option.SupportedEfforts = []string{"low", "medium", "high", "xhigh"}
		option.DefaultEffort = "xhigh"
	}
	return option
}

func isGroqSpeechModel(id string) bool {
	id = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(id), "groq:"))
	switch id {
	case "whisper-large-v3", "whisper-large-v3-turbo",
		"canopylabs/orpheus-v1-english", "canopylabs/orpheus-arabic-saudi":
		return true
	default:
		return false
	}
}

func appendGroqSpeechModels(options []gemini.ModelOption) []gemini.ModelOption {
	seen := make(map[string]bool, len(options))
	for _, option := range options {
		seen[strings.ToLower(option.ID)] = true
	}
	official := []gemini.ModelOption{
		{ID: "groq:canopylabs/orpheus-v1-english", DisplayName: "Orpheus V1 English · TTS", NonChat: true,
			FilterTerms: []string{"task:tts", "input:text", "output:audio", "price:paid", "api:audio-speech"}},
		{ID: "groq:canopylabs/orpheus-arabic-saudi", DisplayName: "Orpheus Arabic Saudi · TTS", NonChat: true,
			FilterTerms: []string{"task:tts", "input:text", "output:audio", "price:paid", "api:audio-speech"}},
		{ID: "groq:whisper-large-v3", DisplayName: "Whisper Large V3 · STT", NonChat: true,
			FilterTerms: []string{"task:stt", "input:audio", "output:text", "price:paid", "api:audio-transcriptions"}},
		{ID: "groq:whisper-large-v3-turbo", DisplayName: "Whisper Large V3 Turbo · STT", NonChat: true,
			FilterTerms: []string{"task:stt", "input:audio", "output:text", "price:paid", "api:audio-transcriptions"}},
	}
	for _, option := range official {
		if !seen[strings.ToLower(option.ID)] {
			options = append(options, option)
		}
	}
	return options
}

func appendUniqueTerms(existing []string, terms ...string) []string {
	seen := make(map[string]bool, len(existing)+len(terms))
	out := make([]string, 0, len(existing)+len(terms))
	for _, term := range append(append([]string(nil), existing...), terms...) {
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

func openRouterFilterTerms(input, output []string, contextLength int, promptPrice, completionPrice string) []string {
	var terms []string
	for _, modality := range input {
		terms = append(terms, "input:"+strings.ToLower(strings.TrimSpace(modality)))
	}
	for _, modality := range output {
		terms = append(terms, "output:"+strings.ToLower(strings.TrimSpace(modality)))
	}
	if contextLength > 0 {
		terms = append(terms, fmt.Sprintf("context:%d", contextLength))
		for _, bucket := range []int{8, 16, 32, 64, 128, 256, 512, 1024} {
			if contextLength >= bucket*1024 {
				terms = append(terms, fmt.Sprintf("context:%dk", bucket))
			}
		}
	}
	prompt, promptErr := strconv.ParseFloat(strings.TrimSpace(promptPrice), 64)
	completion, completionErr := strconv.ParseFloat(strings.TrimSpace(completionPrice), 64)
	if promptPrice != "" && completionPrice != "" && promptErr == nil && completionErr == nil {
		if prompt == 0 && completion == 0 {
			terms = append(terms, "price:free")
		} else if prompt > 0 || completion > 0 {
			terms = append(terms, "price:paid")
		}
	}
	return appendUniqueTerms(nil, terms...)
}

func nvidiaModelOption(option gemini.ModelOption) gemini.ModelOption {
	id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(option.ID), "nvidia:"))
	known := true
	// NVIDIA's /models list has no modality metadata; vision variants are
	// identifiable by the -vl suffix and explicit vision markers in IDs.
	if nvidiaModelAcceptsImages(id) {
		option.Vision = true
		option.FilterTerms = appendUniqueTerms(option.FilterTerms, "input:image")
	}
	switch id {
	case "nvidia/nemotron-3.5-super-vl-120b-a12b":
		option.SupportedEfforts = []string{"none", "low", "high"}
		option.DefaultEffort = "high"
	case "nvidia/nemotron-3.5-bolt-e4b",
		"nvidia/nemotron-3-nano-omni-30b-a3b-reasoning",
		"google/gemma-4-31b-it":
		// These models expose a thinking switch rather than a graded effort
		// enum. Every non-none level is accepted and translates to on, so
		// /effort low..max never errors and still controls thinking.
		option.SupportedEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
		option.DefaultEffort = "high"
	case "nvidia/nemotron-3-super-120b-a12b":
		option.SupportedEfforts = []string{"none", "low", "high"}
		option.DefaultEffort = "high"
	case "nvidia/nemotron-3-ultra-550b-a55b":
		option.SupportedEfforts = []string{"none", "medium", "high"}
		option.DefaultEffort = "high"
	case "nvidia/nemotron-3.5-lightning-30b-a3b":
		option.SupportedEfforts = []string{"high"}
		option.DefaultEffort = "high"
	case "z-ai/glm-5.3-flash":
		option.SupportedEfforts = []string{"low", "high", "max"}
		option.DefaultEffort = "max"
	case "minimaxai/minimax-m3.1-flash":
		option.SupportedEfforts = []string{"low", "medium", "high", "xhigh", "max"}
		option.DefaultEffort = "max"
	case "mistralai/mistral-large-4-1t-a52b":
		option.SupportedEfforts = []string{"high"}
		option.DefaultEffort = "high"
	case "openai/gpt-oss-20b", "openai/gpt-oss-120b":
		option.SupportedEfforts = []string{"low", "medium", "high"}
		option.DefaultEffort = "medium"
	case "stepfun-ai/step-5-preview", "meta/llama-3.2-90b-vision-instruct":
		option.SupportedEfforts = nil
		option.DefaultEffort = ""
	default:
		// Qwen3/Qwen4 chat models on the NVIDIA API Catalog expose a thinking
		// switch (chat_template_kwargs.enable_thinking), not a graded effort
		// enum: every non-none effort level enables thinking, none disables it.
		if strings.HasPrefix(id, "qwen/qwen3") || strings.HasPrefix(id, "qwen/qwen4") {
			option.SupportedEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
			option.DefaultEffort = "high"
		} else {
			known = false
		}
	}
	option.ReasoningKnown = known
	return option
}

// nvidiaModelAcceptsImages reports whether a NVIDIA catalog ID advertises
// image input: -vl variants (nemotron super-vl), the qwen-vl family, and
// explicit vision instruct models.
func nvidiaModelAcceptsImages(id string) bool {
	return strings.Contains(id, "-vl") ||
		strings.Contains(id, "vision-instruct") ||
		strings.Contains(id, "qwen-vl")
}

func applyNVIDIAReasoning(payload map[string]any, model, level string) {
	option := nvidiaModelOption(gemini.ModelOption{ID: model})
	if !option.ReasoningKnown {
		return
	}
	if level == "" || level == "default" {
		level = option.DefaultEffort
	}
	if level != "" && len(option.SupportedEfforts) > 0 && !containsEffort(option.SupportedEfforts, level) {
		return
	}
	kwargs := map[string]any{}
	id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(model), "nvidia:"))
	switch {
	case strings.HasPrefix(id, "qwen/qwen3") || strings.HasPrefix(id, "qwen/qwen4"):
		// Qwen thinking is an on/off switch; graded effort levels translate
		// to enabled thinking, none turns it off.
		kwargs["enable_thinking"] = level != "none"
	case strings.HasPrefix(id, "openai/gpt-oss-"):
		if level != "" {
			payload["reasoning_effort"] = level
		}
	default:
		applyNVIDIAReasoningByID(payload, kwargs, id, level)
	}
	if len(kwargs) > 0 {
		payload["chat_template_kwargs"] = kwargs
	}
}

func applyNVIDIAReasoningByID(payload map[string]any, kwargs map[string]any, id, level string) {
	switch id {
	case "nvidia/nemotron-3.5-super-vl-120b-a12b",
		"nvidia/nemotron-3-super-120b-a12b",
		"nvidia/nemotron-3-ultra-550b-a55b":
		// NVIDIA exposes these as model-specific top-level reasoning_effort enums.
		if level != "" {
			payload["reasoning_effort"] = level
		}
	case "nvidia/nemotron-3.5-bolt-e4b",
		"nvidia/nemotron-3-nano-omni-30b-a3b-reasoning",
		"google/gemma-4-31b-it":
		// The model's thinking switch follows the explicit reasoning-effort
		// setting, never the separate thought-summary visibility preference.
		kwargs["enable_thinking"] = level != "none"
	case "nvidia/nemotron-3.5-lightning-30b-a3b":
		// Keep model reasoning enabled. The UI preference only controls whether
		// returned thought text is displayed.
		kwargs["enable_thinking"] = true
		payload["reasoning_budget"] = 16384
	case "z-ai/glm-5.3-flash", "mistralai/mistral-large-4-1t-a52b", "openai/gpt-oss-20b":
		if level != "" {
			payload["reasoning_effort"] = level
		}
	case "minimaxai/minimax-m3.1-flash":
		if level != "" {
			kwargs["reasoning_effort"] = level
		}
	}
}

func (c *Client) rememberModelOptions(options []gemini.ModelOption) {
	c.modelOptionsMu.Lock()
	defer c.modelOptionsMu.Unlock()
	if c.modelOptions == nil {
		c.modelOptions = make(map[string]gemini.ModelOption, len(options))
	}
	for _, option := range options {
		c.modelOptions[strings.ToLower(option.ID)] = option
	}
}

func (c *Client) cachedModelOption(model string) (gemini.ModelOption, bool) {
	c.modelOptionsMu.RLock()
	defer c.modelOptionsMu.RUnlock()
	option, ok := c.modelOptions[strings.ToLower(strings.TrimSpace(model))]
	return option, ok
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type chatToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function chatFunctionCall `json:"function"`
}

type chatFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func chatTools(groups []map[string]any) []map[string]any {
	var result []map[string]any
	for _, group := range groups {
		switch declarations := group["functionDeclarations"].(type) {
		case []gemini.FunctionDeclaration:
			for _, declaration := range declarations {
				result = append(result, chatTool(declaration.Name, declaration.Description, declaration.Parameters))
			}
		case []any:
			for _, item := range declarations {
				object, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name, _ := object["name"].(string)
				description, _ := object["description"].(string)
				parameters, _ := object["parameters"].(map[string]any)
				if name != "" {
					result = append(result, chatTool(name, description, parameters))
				}
			}
		}
	}
	return result
}

func chatTool(name, description string, parameters map[string]any) map[string]any {
	if parameters == nil {
		parameters = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name": name, "description": description, "parameters": parameters,
		},
	}
}

func decodeCompletion(raw []byte, includeThoughts bool) (gemini.Content, error) {
	var response struct {
		Error   json.RawMessage `json:"error"`
		Model   string          `json:"model"`
		Usage   map[string]any  `json:"usage"`
		Choices []struct {
			Message struct {
				Content          string            `json:"content"`
				Reasoning        string            `json:"reasoning"`
				ReasoningContent string            `json:"reasoning_content"`
				ReasoningDetails []reasoningDetail `json:"reasoning_details"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return gemini.Content{}, fmt.Errorf("decode local model completion: %w", err)
	}
	if len(response.Error) > 0 && string(response.Error) != "null" {
		return gemini.Content{}, fmt.Errorf("local model API error: %s", decodeError(response.Error))
	}
	if len(response.Choices) == 0 {
		return gemini.Content{}, errors.New("local model returned no completion choices")
	}
	result := gemini.Content{Role: "model"}
	result.Usage = tokenusage.FromOpenAIChatCompletion("", response.Model, response.Usage)
	message := response.Choices[0].Message
	reasoning := message.Reasoning
	if reasoning == "" {
		reasoning = message.ReasoningContent
	}
	if reasoning == "" {
		reasoning = reasoningDetailText(message.ReasoningDetails)
	}
	if reasoning != "" && includeThoughts {
		result.Parts = append(result.Parts, gemini.Part{Text: reasoning, Thought: true})
	}
	answer, embeddedThought := splitThinkBlocks(message.Content)
	if embeddedThought != "" && includeThoughts {
		result.Parts = append(result.Parts, gemini.Part{Text: embeddedThought, Thought: true})
	}
	if answer != "" {
		result.Parts = append(result.Parts, gemini.Part{Text: answer})
	}
	for index, call := range message.ToolCalls {
		args, err := decodeToolArguments(call.Function.Arguments)
		if err != nil {
			return gemini.Content{}, fmt.Errorf("decode local model tool call %q: %w", call.Function.Name, err)
		}
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("local-tool-%d", index)
		}
		if call.Function.Name == "" {
			return gemini.Content{}, errors.New("local model returned a tool call without a function name")
		}
		result.Parts = append(result.Parts, gemini.Part{FunctionCall: &gemini.FunctionCall{ID: id, Name: call.Function.Name, Args: args}})
	}
	if len(result.Parts) == 0 {
		return gemini.Content{}, errors.New("local model returned an empty completion")
	}
	return result, nil
}

func decodeToolArguments(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func stringify(value any) (string, error) {
	if text, ok := value.(string); ok {
		return text, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func contentText(parts []gemini.Part) string {
	var text []string
	for _, part := range parts {
		if part.Text != "" {
			text = append(text, part.Text)
		}
	}
	return strings.Join(text, "\n")
}

func decodeError(raw json.RawMessage) string {
	var value struct {
		Message string `json:"message"`
		Code    string `json:"code"`
		Error   struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &value) == nil {
		if value.Error.Message != "" {
			if value.Error.Code != "" {
				return value.Error.Code + ": " + value.Error.Message
			}
			return value.Error.Message
		}
		if value.Message != "" {
			if value.Code != "" {
				return value.Code + ": " + value.Message
			}
			return value.Message
		}
	}
	return strings.TrimSpace(string(raw))
}

// sanitizeToolCallMessages removes tool_calls entries that have no
// corresponding tool message later in the conversation, and tool
// messages whose tool_call_id is never announced. Both orphan shapes
// cause strict OpenAI-compatible providers to reject the request.
func sanitizeToolCallMessages(messages []chatMessage) []chatMessage {
	answered := make(map[string]bool, len(messages))
	for _, message := range messages {
		if message.Role == "tool" && message.ToolCallID != "" {
			answered[message.ToolCallID] = true
		}
	}
	called := make(map[string]bool, len(messages))
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			called[call.ID] = true
		}
	}
	cleaned := make([]chatMessage, 0, len(messages))
	for _, message := range messages {
		if message.Role == "tool" && message.ToolCallID != "" && !called[message.ToolCallID] {
			continue
		}
		if len(message.ToolCalls) > 0 {
			supported := make([]chatToolCall, 0, len(message.ToolCalls))
			for _, call := range message.ToolCalls {
				if answered[call.ID] {
					supported = append(supported, call)
				}
			}
			if len(supported) == len(message.ToolCalls) {
				cleaned = append(cleaned, message)
				continue
			}
			message.ToolCalls = supported
			if len(supported) == 0 {
				// The assistant message carried nothing but unanswered calls;
				// keeping it with empty tool_calls is also rejected.
				continue
			}
		}
		cleaned = append(cleaned, message)
	}
	return cleaned
}

