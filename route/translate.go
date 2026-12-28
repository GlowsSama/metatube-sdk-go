package route

import (
	"fmt"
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
	Q      string `form:"q" binding:"required"`
	From   string `form:"from"`
	To     string `form:"to" binding:"required"`
	Engine string `form:"engine" binding:"required"`
}

type translateResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"translated_text"`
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
		return decoder.Decode(v, values)
	}
	result, err := translate.
		New(query.Engine, decode).
		Translate(query.Q, query.From, query.To)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "invalid api url") ||
			strings.Contains(msg, "must not contain query") ||
			strings.Contains(msg, "blocked address") ||
			strings.Contains(msg, "empty api key") {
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
			switch v := raw.(type) {
			case string:
				values.Set(key, v)
			case []any:
				parts := make([]string, 0, len(v))
				for _, item := range v {
					if item != nil {
						parts = append(parts, fmt.Sprint(item))
					}
				}
				values.Set(key, strings.Join(parts, ","))
			default:
				values.Set(key, fmt.Sprint(v))
			}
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
