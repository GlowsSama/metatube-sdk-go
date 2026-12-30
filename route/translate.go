package route

import (
	goerr "errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/schema"

	"github.com/metatube-community/metatube-sdk-go/translate"
	_ "github.com/metatube-community/metatube-sdk-go/translate/baidu"
	_ "github.com/metatube-community/metatube-sdk-go/translate/deepl"
	_ "github.com/metatube-community/metatube-sdk-go/translate/google"
	_ "github.com/metatube-community/metatube-sdk-go/translate/googlefree"
	_ "github.com/metatube-community/metatube-sdk-go/translate/openai"
)

type translateQuery struct {
	Q      string `form:"q"`
	From   string `form:"from"`
	To     string `form:"to"`
	Engine string `form:"engine"`
}

type translateResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"translated_text"`
}

type translateOptionDecodeError struct {
	err error
}

func (e *translateOptionDecodeError) Error() string {
	return e.err.Error()
}

func (e *translateOptionDecodeError) Unwrap() error {
	return e.err
}

func translateWithValues(c *gin.Context, decoder *schema.Decoder, query *translateQuery, values url.Values) {
	if query.From == "" {
		query.From = "auto"
	}
	if query.Q == "" || query.To == "" || query.Engine == "" {
		abortWithStatusMessage(c, http.StatusBadRequest, "missing required parameters: q, to, engine")
		return
	}
	if !translate.Supported(query.Engine) {
		abortWithStatusMessage(c, http.StatusBadRequest, translate.ErrTranslator)
		return
	}
	decode := func(v any) error {
		if err := decoder.Decode(v, values); err != nil {
			return &translateOptionDecodeError{err: err}
		}
		return nil
	}
	result, err := translate.
		New(query.Engine, decode).
		Translate(query.Q, query.From, query.To)
	if err != nil {
		var decodeErr *translateOptionDecodeError
		if goerr.As(err, &decodeErr) {
			abortWithStatusMessage(c, http.StatusBadRequest, "invalid translate options: "+decodeErr.Error())
			return
		}
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "invalid api url") ||
			strings.Contains(msg, "must not contain query") ||
			strings.Contains(msg, "blocked address") ||
			strings.Contains(msg, "empty api key") ||
			strings.Contains(msg, "unsupported api format") {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, &responseMessage{
		Data: &translateResponse{
			From: query.From,
			To:   query.To,
			Text: result,
		},
	})
}

func getTranslate() gin.HandlerFunc {
	decoder := schema.NewDecoder()
	decoder.SetAliasTag("json")
	decoder.IgnoreUnknownKeys(true)

	return func(c *gin.Context) {
		query := &translateQuery{}
		if err := c.ShouldBindQuery(query); err != nil {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		translateWithValues(c, decoder, query, c.Request.URL.Query())
	}
}

func postTranslate() gin.HandlerFunc {
	decoder := schema.NewDecoder()
	decoder.SetAliasTag("json")
	decoder.IgnoreUnknownKeys(true)

	return func(c *gin.Context) {
		body := make(map[string]any)
		if err := c.ShouldBindJSON(&body); err != nil {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		values := make(url.Values, len(body))
		for key, raw := range body {
			if raw == nil {
				continue
			}
			value, ok := raw.(string)
			if !ok {
				abortWithStatusMessage(c, http.StatusBadRequest, "invalid parameter type: "+key)
				return
			}
			values.Set(key, value)
		}
		query := &translateQuery{
			Q:      values.Get("q"),
			From:   values.Get("from"),
			To:     values.Get("to"),
			Engine: values.Get("engine"),
		}
		translateWithValues(c, decoder, query, values)
	}
}
