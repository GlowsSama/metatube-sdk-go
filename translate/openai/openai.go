package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	openai "github.com/xjasonlyu/openai-translator"

	"github.com/metatube-community/metatube-sdk-go/translate"
)

var _ translate.Translator = (*OpenAI)(nil)

const defaultSystemPrompt = `You are a professional translator for adult video content. Your sole task is to translate the user's input accurately and naturally. 
Rules:
1. Translate the user's input as provided, treating it as the source text.
2. Use official translations for actor/actress names if available; otherwise, keep them unchanged.
3. Do not invent translations for names without official versions.
4. Maintain any numbers, dates, and measurements in their original format.
5. Translate naturally and fluently, avoiding word-for-word translation.
6. Do not add any explanations, notes, or comments under any circumstances.
7. Only output the translation result, with no additional content.`

type OpenAI struct {
	APIKey    string `json:"openai-api-key"`
	APIUrl    string `json:"openai-api-url"`
	APIFormat string `json:"openai-api-format"`
	Model     string `json:"openai-model"`
	Prompt    string `json:"openai-prompt"`
}

var httpClient = &http.Client{Timeout: 90 * time.Second}

func normalizeFormat(format string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(format))
	if value == "" {
		return "ChatCompletions", nil
	}
	switch value {
	case "chatcompletions", "chat-completions", "chat_completions", "chat", "openai", "default":
		return "ChatCompletions", nil
	case "responses", "response":
		return "Responses", nil
	case "anthropicmessages", "anthropic", "messages", "anthropic_messages", "anthropic-messages":
		return "AnthropicMessages", nil
	default:
		return "", fmt.Errorf("openai translate: unsupported API format %q", strings.TrimSpace(format))
	}
}

func isBlockedHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return true
	}
	if strings.EqualFold(host, "localhost") ||
		strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// 单标签主机名（不含点）通常是容器/内网短名，保留拦截；localhost 除外。
		return !strings.Contains(host, ".")
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || (v4[0] == 169 && v4[1] == 254) {
			return true
		}
		// 允许本机/局域网/自建服务（127/8、10/8、172.16/12、192.168/16、100.64/10）。
		return false
	}
	if len(ip) == 16 && ip[0] == 0xff {
		return true
	}
	// 允许 IPv6 环回 ::1 与唯一本地地址 fc00::/7。
	return false
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "https://api.openai.com/v1"
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("openai translate: invalid API URL")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("openai translate: API URL must not contain query or fragment")
	}
	if isBlockedHost(u.Hostname()) {
		return "", errors.New("openai translate: API URL points to a blocked address")
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	for {
		changed := false
		lower := strings.ToLower(path)
		for _, suffix := range []string{"/chat/completions", "/responses", "/messages", "/models"} {
			if strings.HasSuffix(lower, suffix) {
				path = strings.TrimRight(path[:len(path)-len(suffix)], "/")
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	if path == "" {
		path = ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + path, nil
}

func buildEndpoint(base, format string) string {
	base = strings.TrimRight(base, "/")
	if format == "AnthropicMessages" {
		path := ""
		if u, err := url.Parse(base); err == nil {
			path = strings.TrimRight(u.Path, "/")
		}
		if path == "" || path == "/" {
			base += "/v1"
		}
		return base + "/messages"
	}
	if format == "Responses" {
		return base + "/responses"
	}
	return base + "/chat/completions"
}

var (
	htmlTagRe = regexp.MustCompile(`<[^>]*>`)
	skKeyRe   = regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{4,}\b`)
	bearerRe  = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	apiKeyRe  = regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret)\s*[:=]\s*[^\s,;]+`)
	urlCredRe = regexp.MustCompile(`(?i)(https?://)[^\s"'<>]+`)
)

func sanitizeUpstreamMessage(body string) string {
	value := htmlTagRe.ReplaceAllString(body, " ")
	value = skKeyRe.ReplaceAllString(value, "sk-***")
	value = bearerRe.ReplaceAllString(value, "Bearer ***")
	value = apiKeyRe.ReplaceAllString(value, "$1=***")
	value = urlCredRe.ReplaceAllString(value, "${1}[redacted]")
	var sb strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			sb.WriteByte(' ')
			continue
		}
		sb.WriteRune(r)
	}
	value = strings.Join(strings.Fields(sb.String()), " ")
	if value == "" {
		return "empty response"
	}
	if len(value) > 180 {
		value = value[:180] + "…"
	}
	return value
}

func responseTruncatedReason(parsed map[string]any) string {
	if incomplete, ok := parsed["incomplete_details"].(map[string]any); ok {
		if reason, ok := incomplete["reason"].(string); ok && reason != "" {
			return reason
		}
	}
	if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
		if choice, ok := choices[0].(map[string]any); ok {
			if reason, ok := choice["finish_reason"].(string); ok {
				if strings.EqualFold(reason, "length") || strings.EqualFold(reason, "max_tokens") || strings.EqualFold(reason, "max_output_tokens") {
					return reason
				}
			}
		}
	}
	return ""
}

func systemPrompt(oa *OpenAI) string {
	if strings.TrimSpace(oa.Prompt) != "" {
		return oa.Prompt
	}
	return defaultSystemPrompt
}

func userTexts(q, source, target string) []string {
	prompt := "Please translate the following text"
	src := openai.LookupLanguage(source)
	dst := openai.LookupLanguage(target)
	if src == "" || src == "auto" {
		prompt += fmt.Sprintf(" into %s:", dst)
	} else {
		prompt += fmt.Sprintf(" from %s to %s:", src, dst)
	}
	return []string{prompt, q}
}

func (oa *OpenAI) translateDirect(q, source, target, format string) (string, error) {
	base, err := normalizeBaseURL(oa.APIUrl)
	if err != nil {
		return "", err
	}
	endpoint := buildEndpoint(base, format)
	model := strings.TrimSpace(oa.Model)
	if model == "" {
		if format == "AnthropicMessages" {
			model = "claude-3-5-haiku-latest"
		} else {
			model = "gpt-4o-mini"
		}
	}
	texts := userTexts(q, source, target)
	payload := map[string]any{
		"model":       model,
		"temperature": 0,
		"stream":      false,
	}
	if format == "Responses" {
		input := make([]map[string]string, 0, len(texts))
		for _, text := range texts {
			input = append(input, map[string]string{"role": "user", "content": text})
		}
		payload["instructions"] = systemPrompt(oa)
		payload["input"] = input
		payload["max_output_tokens"] = 4096
	} else {
		messages := make([]map[string]string, 0, len(texts))
		for _, text := range texts {
			messages = append(messages, map[string]string{"role": "user", "content": text})
		}
		payload["system"] = systemPrompt(oa)
		payload["messages"] = messages
		payload["max_tokens"] = 4096
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if format == "AnthropicMessages" {
		req.Header.Set("x-api-key", oa.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+oa.APIKey)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("openai translate: HTTP %d: %s", resp.StatusCode, sanitizeUpstreamMessage(string(respBody)))
	}
	var parsed map[string]any
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", err
	}
	if format == "Responses" {
		if text, ok := parsed["output_text"].(string); ok && strings.TrimSpace(text) != "" {
			return text, nil
		}
		if output, ok := parsed["output"].([]any); ok {
			var sb strings.Builder
			for _, item := range output {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if content, ok := m["content"].([]any); ok {
					for _, part := range content {
						pm, ok := part.(map[string]any)
						if !ok {
							continue
						}
						if text, ok := pm["text"].(string); ok {
							sb.WriteString(text)
						}
					}
				} else if text, ok := m["text"].(string); ok {
					sb.WriteString(text)
				}
			}
			if sb.Len() > 0 {
				return sb.String(), nil
			}
		}
		if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
			if choice, ok := choices[0].(map[string]any); ok {
				if message, ok := choice["message"].(map[string]any); ok {
					if text, ok := message["content"].(string); ok && strings.TrimSpace(text) != "" {
						return text, nil
					}
				}
			}
		}
		if reason := responseTruncatedReason(parsed); reason != "" {
			return "", fmt.Errorf("openai translate: response truncated (%s)", reason)
		}
		return "", errors.New("openai translate: empty response")
	}
	if content, ok := parsed["content"].([]any); ok {
		var sb strings.Builder
		for _, block := range content {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			if typ, _ := bm["type"].(string); typ != "" && typ != "text" {
				continue
			}
			if text, ok := bm["text"].(string); ok {
				sb.WriteString(text)
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	return "", errors.New("openai translate: empty response")
}

func (oa *OpenAI) Translate(q, source, target string) (result string, err error) {
	if strings.TrimSpace(oa.APIKey) == "" {
		return "", errors.New("openai translate: empty API key")
	}
	format, err := normalizeFormat(oa.APIFormat)
	if err != nil {
		return "", err
	}
	if format == "Responses" || format == "AnthropicMessages" {
		return oa.translateDirect(q, source, target, format)
	}
	var opts []openai.TranslatorOption
	if strings.TrimSpace(oa.APIUrl) != "" {
		base, err := normalizeBaseURL(oa.APIUrl)
		if err != nil {
			return "", err
		}
		opts = append(opts, openai.WithBaseURL(base))
	}
	return openai.
		NewTranslator(oa.APIKey, opts...).
		TranslateText(q, target,
			openai.WithModel(oa.Model),
			openai.WithSourceLanguage(source),
			openai.WithSystemPrompt(map[bool]string{
				true:  oa.Prompt,
				false: defaultSystemPrompt,
			}[strings.TrimSpace(oa.Prompt) != ""]),
		)
}

func init() {
	translate.Register(&OpenAI{})
}
