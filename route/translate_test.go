package route

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metatube-community/metatube-sdk-go/translate"
)

type fakeTranslate struct {
	Key string `json:"openai-api-key"`
}

func (f *fakeTranslate) Translate(text, from, to string) (string, error) {
	return text + "|" + from + "|" + to + "|" + f.Key, nil
}

func init() {
	translate.Register(&fakeTranslate{})
}

func TestTranslatePostAndGet(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/translate", getTranslate())
	r.POST("/v1/translate", postTranslate())

	body, _ := json.Marshal(map[string]any{
		"q":              "hello",
		"to":             "zh-CN",
		"engine":         "fakeTranslate",
		"openai-api-key": "secret",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/translate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Data translateResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "hello|auto|zh-CN|secret", resp.Data.Text)

	req = httptest.NewRequest(http.MethodGet, "/v1/translate?q=hello&to=zh-CN&engine=fakeTranslate&openai-api-key=secret", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "hello|auto|zh-CN|secret", resp.Data.Text)

	req = httptest.NewRequest(http.MethodPost, "/v1/translate", bytes.NewReader([]byte(`{"q":"hello"}`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/v1/translate", bytes.NewReader([]byte(`{bad`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/v1/translate", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "missing required parameters")

	req = httptest.NewRequest(http.MethodPost, "/v1/translate",
		bytes.NewReader([]byte(`{"q":123,"to":"zh-CN","engine":"fakeTranslate"}`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid parameter type: q")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

func TestSanitizeErrorMessageNetwork(t *testing.T) {
	msg := sanitizeErrorMessage(`Post "http://127.0.0.1:7863/v1/chat/completions": dial tcp 127.0.0.1:7863: connect: connection refused`)
	assert.NotContains(t, msg, "127.0.0.1")
	assert.Contains(t, msg, "[url]")
	assert.Contains(t, msg, "dial tcp [host]")

	msg = sanitizeErrorMessage(`dial tcp [::1]:7863: connect: connection refused`)
	assert.NotContains(t, msg, "::1")
	assert.Contains(t, msg, "dial tcp [host]")
}
