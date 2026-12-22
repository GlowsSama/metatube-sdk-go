package route

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/metatube-community/metatube-sdk-go/engine"
)

//go:embed genre_page.html
var genrePageHTML []byte

// getGenrePage 提供流派总览页（浏览器打开 /genres），不依赖 Jellyfin/Emby 客户端。
func getGenrePage() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", genrePageHTML)
	}
}

type genreDecisionBody struct {
	Source string `json:"source" binding:"required"`
	Tag    string `json:"tag"`
}

func getGenres(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		stats, err := app.GenreStats()
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		unmapped, err := app.ListGenreUnmapped()
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		decisions, err := app.ListGenreDecisions()
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		customTags, err := app.CustomGenreStats()
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, &responseMessage{
			Data: gin.H{
				"tags":        stats,
				"custom_tags": customTags,
				"unmapped":    unmapped,
				"decisions":   decisions,
			},
		})
	}
}

func setGenreDecision(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		body := &genreDecisionBody{}
		if err := c.ShouldBindJSON(body); err != nil {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		row, err := app.SetGenreDecision(body.Source, body.Tag)
		if err != nil {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusOK, &responseMessage{Data: row})
	}
}

func deleteGenreDecision(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		source := c.Query("source")
		if source == "" {
			abortWithStatusMessage(c, http.StatusBadRequest, "source is required")
			return
		}
		if err := app.DeleteGenreDecision(source); err != nil {
			abortWithStatusMessage(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusOK, &responseMessage{Data: gin.H{"source": source}})
	}
}
