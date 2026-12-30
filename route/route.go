package route

import (
	goerr "errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"github.com/metatube-community/metatube-sdk-go/engine"
	"github.com/metatube-community/metatube-sdk-go/errors"
	V "github.com/metatube-community/metatube-sdk-go/internal/version"
	"github.com/metatube-community/metatube-sdk-go/route/auth"
)

func New(app *engine.Engine, v auth.Validator) *gin.Engine {
	r := gin.New()
	{
		// support CORS
		r.Use(cors.Default())
		// register middleware
		r.Use(logger(), recovery())
		// fallback behavior
		r.HandleMethodNotAllowed = true
		r.NoRoute(notFound())
		r.NoMethod(notAllowed())
	}

	// redirection middleware
	r.Use(redirect(app))

	// index page
	r.GET("/", cacheNoStore(), getIndex(app))

	// genre overview page
	r.GET("/genres", getGenrePage())

	system := r.Group("/v1", cacheNoStore())
	{
		system.GET("/modules", getModules())
		system.GET("/providers", getProviders(app))
	}

	public := r.Group("/v1")
	{
		public.GET("/translate", cacheNoStore(), getTranslate())
		public.POST("/translate", cacheNoStore(), postTranslate())

		images := public.Group("/images",
			// Public image responses are cacheable; errors still carry the same
			// cache middleware, so keep it scoped to successful image routes.
			cachePublicSMaxAge(180*24*time.Hour))
		{
			images.GET("/primary/:provider/:id", getImage(app, primaryImageType))
			images.GET("/thumb/:provider/:id", getImage(app, thumbImageType))
			images.GET("/backdrop/:provider/:id", getImage(app, backdropImageType))
		}
	}

	private := r.Group("/v1", authentication(v))
	{
		config := private.Group("/config")
		{
			config.PUT("/flaresolverr", setFlareSolverr(app))
			config.PUT("/domains", setDomains(app))
		}

		db := private.Group("/db", cacheNoStore())
		{
			db.GET("/version", getDBVersion(app))
		}

		actors := private.Group("/actors")
		{
			actors.GET("/:provider/:id", getInfo(app, actorInfoType))
			actors.GET("/search", getSearch(app, actorSearchType))
		}

		movies := private.Group("/movies")
		{
			movies.GET("/:provider/:id", getInfo(app, movieInfoType))
			movies.GET("/search", getSearch(app, movieSearchType))
		}

		reviews := private.Group("/reviews")
		{
			reviews.GET("/:provider/:id", getReview(app))
		}

		genres := private.Group("/genres", cacheNoStore())
		{
			genres.GET("", getGenres(app))
			genres.GET("/projection", getGenreProjection(app))
			genres.GET("/decisions", getGenreDecisions(app))
			genres.PUT("/decisions", setGenreDecision(app))
			genres.DELETE("/decisions", deleteGenreDecision(app))
		}
	}

	return r
}

func logger() gin.HandlerFunc {
	return gin.LoggerWithConfig(gin.LoggerConfig{})
}

func recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, err any) {
		abortWithStatusMessage(c, http.StatusInternalServerError, err)
	})
}

func notFound() gin.HandlerFunc {
	return func(c *gin.Context) {
		abortWithStatusMessage(c, http.StatusNotFound,
			http.StatusText(http.StatusNotFound))
	}
}

func notAllowed() gin.HandlerFunc {
	return func(c *gin.Context) {
		abortWithStatusMessage(c, http.StatusMethodNotAllowed,
			http.StatusText(http.StatusMethodNotAllowed))
	}
}

func getIndex(app *engine.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, &responseMessage{
			Data: gin.H{
				"app":     app.String(),
				"version": V.BuildString(),
			},
		})
	}
}

func getModules() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"modules": V.Modules(),
		})
	}
}

func getProviders(app *engine.Engine) gin.HandlerFunc {
	data := struct {
		ActorProviders map[string]string `json:"actor_providers"`
		MovieProviders map[string]string `json:"movie_providers"`
	}{
		ActorProviders: make(map[string]string),
		MovieProviders: make(map[string]string),
	}
	for _, provider := range app.GetActorProviders() {
		data.ActorProviders[provider.Name()] = provider.URL().String()
	}
	for _, provider := range app.GetMovieProviders() {
		data.MovieProviders[provider.Name()] = provider.URL().String()
	}
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, &responseMessage{Data: data})
	}
}

var (
	errSecretKeyRe = regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{4,}\b`)
	errBearerRe    = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	errAPIKeyRe    = regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret)\s*[:=]\s*[^\s,;]+`)
	errURLRe       = regexp.MustCompile(`https?://[^\s"'<>]+`)
	errDialRe      = regexp.MustCompile(`(?i)\bdial tcp\s+(\[[^\]]+\]|[^\s:]+):\d+`)
	errLookupRe    = regexp.MustCompile(`(?i)\blookup\s+[^\s:]+`)
)

func sanitizeErrorMessage(message string) string {
	message = errSecretKeyRe.ReplaceAllString(message, "sk-***")
	message = errBearerRe.ReplaceAllString(message, "Bearer ***")
	message = errAPIKeyRe.ReplaceAllString(message, "$1=***")
	message = errURLRe.ReplaceAllString(message, "[url]")
	message = errDialRe.ReplaceAllString(message, "dial tcp [host]")
	message = errLookupRe.ReplaceAllString(message, "lookup [host]")
	return message
}

func abortWithError(c *gin.Context, err error) {
	c.Header("Cache-Control", "no-store")
	var e *errors.HTTPError
	if goerr.As(err, &e) {
		c.AbortWithStatusJSON(e.Code, &responseMessage{Error: &errors.HTTPError{
			Code:    e.Code,
			Message: sanitizeErrorMessage(e.Error()),
		}})
		return
	}
	code := http.StatusInternalServerError
	if c := errors.StatusCode(err); c != 0 {
		code = c
	}
	abortWithStatusMessage(c, code, err)
}

func abortWithStatusMessage(c *gin.Context, code int, message any) {
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(code, &responseMessage{
		Error: errors.New(code, sanitizeErrorMessage(fmt.Sprintf("%v", message))),
	})
}

type responseMessage struct {
	Data  any   `json:"data,omitempty"`
	Error error `json:"error,omitempty"`
}
