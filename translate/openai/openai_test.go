package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenaiTranslate(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) == "" {
		t.Skip("OPENAI_API_KEY not set; skipping live translation test")
	}
	for _, unit := range []struct {
		text, from, to string
	}{
		{`Oh yeah! I'm a translator!`, "", "zh-CN"},
		{`Oh yeah! I'm a translator!`, "", "zh-TW"},
		{`Oh yeah! I'm a translator!`, "", "ja"},
		{`Oh yeah! I'm a translator!`, "", "de"},
		{`Oh yeah! I'm a translator!`, "", "fr"},
	} {
		result, err := (&OpenAI{
			APIKey: os.Getenv("OPENAI_API_KEY"),
			APIUrl: os.Getenv("OPENAI_API_URL"),
			Model:  openai.GPT4o,
		}).Translate(unit.text, unit.from, unit.to)
		if assert.NoError(t, err) {
			t.Log(result)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestOpenAIFormatsOffline(t *testing.T) {
	originalClient := httpClient
	defer func() { httpClient = originalClient }()

	var gotPath, gotAuth, gotAPIKey, gotVersion, gotBody string
	httpClient = &http.Client{
		Timeout: 5 * time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotPath = req.URL.Path
			gotAuth = req.Header.Get("Authorization")
			gotAPIKey = req.Header.Get("x-api-key")
			gotVersion = req.Header.Get("anthropic-version")
			body, _ := io.ReadAll(req.Body)
			gotBody = string(body)
			var payload string
			if strings.HasSuffix(req.URL.Path, "/responses") {
				payload = `{"output_text":"ok-responses"}`
			} else {
				payload = `{"content":[{"type":"text","text":"ok-anthropic"}]}`
			}
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(strings.NewReader(payload)),
				Header:     make(http.Header),
				Request:    req,
			}, nil
		}),
	}

	oa := &OpenAI{APIKey: "test-key", APIUrl: "https://api.openai.com/v1", APIFormat: "Responses", Model: "gpt-test"}
	out, err := oa.Translate("hello", "en", "zh-CN")
	require.NoError(t, err)
	assert.Equal(t, "ok-responses", out)
	assert.Equal(t, "/v1/responses", gotPath)
	assert.Equal(t, "Bearer test-key", gotAuth)
	var reqBody map[string]any
	require.NoError(t, json.Unmarshal([]byte(gotBody), &reqBody))
	assert.Equal(t, "gpt-test", reqBody["model"])

	oa = &OpenAI{APIKey: "test-key", APIUrl: "https://api.anthropic.com", APIFormat: "AnthropicMessages", Model: "claude-test"}
	out, err = oa.Translate("hello", "en", "zh-CN")
	require.NoError(t, err)
	assert.Equal(t, "ok-anthropic", out)
	assert.Equal(t, "/v1/messages", gotPath)
	assert.Equal(t, "test-key", gotAPIKey)
	assert.Equal(t, "2023-06-01", gotVersion)

	// Custom proxy path must not have /v1 force-appended.
	oa = &OpenAI{APIKey: "test-key", APIUrl: "https://proxy.example.com/anthropic", APIFormat: "AnthropicMessages"}
	_, err = oa.Translate("hello", "en", "zh-CN")
	require.NoError(t, err)
	assert.Equal(t, "/anthropic/messages", gotPath)
}

func TestOpenAIValidation(t *testing.T) {
	oa := &OpenAI{APIKey: "", APIUrl: "https://api.openai.com/v1", APIFormat: "Responses"}
	_, err := oa.Translate("hello", "en", "zh-CN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty API key")

	oa = &OpenAI{APIKey: "k", APIUrl: "http://169.254.169.254/v1", APIFormat: "Responses"}
	_, err = oa.Translate("hello", "en", "zh-CN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocked")

	// 本地自建/局域网 AI 服务允许访问；单标签主机名仍拒绝。
	for _, local := range []string{
		"http://192.168.2.3:7863/v1",
		"http://127.0.0.1:7863/v1",
		"http://localhost:7863/v1",
		"http://[::1]:7863/v1",
	} {
		base, err := normalizeBaseURL(local)
		require.NoError(t, err, local)
		assert.Contains(t, base, "7863/v1")
	}
	for _, blocked := range []string{
		"http://0.0.0.0:7863/v1",
		"http://[::]:7863/v1",
		"http://ai:7863/v1",
	} {
		_, err := normalizeBaseURL(blocked)
		require.Error(t, err, blocked)
		assert.Contains(t, err.Error(), "blocked")
	}

	oa = &OpenAI{APIKey: "k", APIUrl: "https://api.openai.com/v1?foo=bar", APIFormat: "Responses"}
	_, err = oa.Translate("hello", "en", "zh-CN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query")

	oa = &OpenAI{APIKey: "k", APIUrl: "https://api.openai.com/v1", APIFormat: "bogus-format"}
	_, err = oa.Translate("hello", "en", "zh-CN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported API format")

	base, err := normalizeBaseURL("api.deepseek.com/v1/chat/completions/models/")
	require.NoError(t, err)
	assert.Equal(t, "https://api.deepseek.com/v1", base)
	assert.Equal(t, "https://api.deepseek.com/v1/chat/completions", buildEndpoint(base, "ChatCompletions"))
	assert.Equal(t, "https://api.openai.com/v1/responses", buildEndpoint("https://api.openai.com/v1", "Responses"))
}
