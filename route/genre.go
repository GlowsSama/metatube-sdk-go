package route

import (
	_ "embed"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/metatube-community/metatube-sdk-go/engine"
)

//go:embed genre_page.html
var genrePageHTML []byte

// getGenrePage 提供流派总览页（浏览器打开 /genres），不依赖 Jellyfin/Emby 客户端。
func getGenrePage() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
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

func getGenreProjection(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		offset := 0
		limit := 2000
		if raw := c.Query("offset"); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 0 {
				abortWithStatusMessage(c, http.StatusBadRequest, fmt.Errorf("invalid offset: %s", raw))
				return
			}
			offset = value
		}
		if raw := c.Query("limit"); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value <= 0 {
				abortWithStatusMessage(c, http.StatusBadRequest, fmt.Errorf("invalid limit: %s", raw))
				return
			}
			if value > 5000 {
				value = 5000
			}
			limit = value
		}
		items, total, err := app.GenreProjection(offset, limit)
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, &responseMessage{
			Data: gin.H{
				"items": items,
				"total": total,
			},
		})
	}
}

func getGenreDecisions(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		rows, err := app.ListGenreDecisions()
		if err != nil {
			abortWithStatusMessage(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, &responseMessage{Data: rows})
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
