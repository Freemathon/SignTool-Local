package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/galecore/xslog/xzerolog"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	log2 "github.com/labstack/gommon/log"
	"github.com/rs/zerolog/log"
	"github.com/tus/tusd/v2/pkg/filelocker"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"
	"github.com/ziflex/lecho/v2"
	log3 "golang.org/x/exp/slog"

	"LocalSignTools/src/assets"
	"LocalSignTools/src/builders"
	"LocalSignTools/src/config"
	"LocalSignTools/src/server"
	"LocalSignTools/src/signing"
	"LocalSignTools/src/storage"
)

func serve(host string, port uint64) {
	// Try to start on the specified port, or use a random port if it's already in use
	listener, actualPort, err := server.BindPort(host, port)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to bind port")
	}

	// External tunnel URLs are independent of the local listener.
	if u, err := url.Parse(config.Current.ServerUrl); err == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") {
		u.Host = net.JoinHostPort(u.Hostname(), strconv.FormatUint(actualPort, 10))
		config.Current.ServerUrl = u.String()
	}
	e := newServer()
	log.Info().Str("address", listener.Addr().String()).Str("url", config.Current.ServerUrl).Msg("starting server")
	log.Fatal().Err(e.Server.Serve(listener)).Send()
}

func startCleanup() {
	interval := time.Duration(config.Current.CleanupIntervalMins) * time.Minute
	timeout := time.Duration(config.Current.SignTimeoutMins) * time.Minute
	cleanup := func() {
		storage.Jobs.Cleanup(timeout)
		storage.Uploads.Cleanup(timeout)
	}
	cleanup()
	if interval <= 0 {
		return
	}
	go func() {
		for range time.Tick(interval) {
			cleanup()
		}
	}()
}

func newServer() *echo.Echo {
	if err := os.MkdirAll(config.Current.SaveDir, 0700); err != nil {
		log.Fatal().Err(err).Send()
	}

	startCleanup()

	for _, builder := range config.Current.Builder {
		// Setup integrated builder if enabled
		if integrated, ok := builder.(*builders.Integrated); ok {
			integrated.SetProcessJobFn(func() error {
				return signing.ProcessIntegratedJob(integrated, nil)
			})
		}
	}

	e := echo.New()
	e.HideBanner = true
	logger := lecho.From(log.Logger, lecho.WithLevel(log2.INFO))
	e.Logger = logger
	e.Use(lecho.Middleware(lecho.Config{Logger: logger}))

	forcedBasicAuth := middleware.BasicAuth(func(username string, password string, c echo.Context) (bool, error) {
		return username == config.Current.BasicAuth.Username && password == config.Current.BasicAuth.Password, nil
	})
	basicAuth := func(f echo.HandlerFunc) echo.HandlerFunc {
		if config.Current.BasicAuth.Enable {
			return forcedBasicAuth(f)
		} else {
			return f
		}
	}
	workflowKeyAuth := middleware.KeyAuth(func(s string, c echo.Context) (bool, error) {
		return s == config.Current.BuilderKey, nil
	})

	if config.Current.RedirectHttps {
		e.Pre(middleware.HTTPSRedirectWithConfig(middleware.RedirectConfig{
			Code: 302,
		}))
	}

	appResolver := resolveByID(storage.Apps.Get)
	tweakResolver := resolveByID(storage.Tweaks.Get)
	jobResolver := resolveByID(storage.Jobs.GetById)

	e.GET("/", renderIndex, basicAuth)
	e.GET("/events", streamEvents, basicAuth)
	static := staticHandler()
	staticGzip := middleware.GzipWithConfig(middleware.GzipConfig{Skipper: skipStaticGzip})
	e.GET("/favicon.png", static, basicAuth)
	// no auth: the install page loads these too
	e.GET("/js/*", static, staticGzip)
	e.GET("/vendor/*", static, staticGzip)
	e.POST("/apps", uploadUnsignedApp, basicAuth)
	getAndHead(e, "/apps/:id/signed", appResolver(getSignedApp), appResolver(getSignedApp))
	getAndHead(e, "/apps/:id/tweaks", appResolver(getTweaks), appResolver(getEmpty200App))
	getAndHead(e, "/apps/:id/unsigned", appResolver(getUnsignedApp), appResolver(getUnsignedApp))
	e.GET("/apps/:id/install", appResolver(renderInstall))
	e.GET("/apps/:id/manifest", appResolver(getManifest))
	e.GET("/apps/:id/resign", appResolver(resignApp), basicAuth)
	e.GET("/apps/:id/delete", appResolver(deleteApp), basicAuth)
	e.GET("/apps/:id/rename", appResolver(renderRenameApp), basicAuth)
	e.GET("/apps/:id/icon", appResolver(getAppIcon), basicAuth)
	e.GET("/apps/:id/status", appResolver(getAppStatus), basicAuth)
	e.POST("/apps/:id/rename", appResolver(renameApp), basicAuth)
	e.GET("/apps/:id/2fa", appResolver(render2FAPage), basicAuth)
	e.POST("/apps/:id/2fa", appResolver(set2FA), basicAuth)
	e.GET("/tweaks", func(c echo.Context) error { return c.Redirect(302, "/#tweaks") }, basicAuth)
	e.POST("/tweaks", uploadTweaks, basicAuth)
	e.GET("/tweaks/:id/download", tweakResolver(downloadTweak), basicAuth)
	e.GET("/tweaks/:id/delete", tweakResolver(deleteTweak), basicAuth)
	e.GET("/tweaks/:id/rename", tweakResolver(renderRenameTweak), basicAuth)
	e.POST("/tweaks/:id/rename", tweakResolver(renameTweak), basicAuth)
	getAndHead(e, "/jobs", getLastJob, getEmpty200, workflowKeyAuth)
	e.GET("/jobs/:id/2fa", jobResolver(get2FA), workflowKeyAuth)
	e.POST("/jobs/:id/signed", jobResolver(uploadSignedApp), workflowKeyAuth)
	getAndHead(e, "/jobs/:id/unsigned", jobResolver(getUnsignedAppJob), jobResolver(getUnsignedAppJob), workflowKeyAuth)
	e.GET("/jobs/:id/fail", jobResolver(failJob), workflowKeyAuth)

	if err := addTusHandlers(e, map[string]echo.MiddlewareFunc{
		"/tus/":          basicAuth,
		"/jobs/:id/tus/": workflowKeyAuth,
	}); err != nil {
		log.Fatal().Err(err).Send()
	}

	return e
}

// actionDone answers the page's fetch requests with 204, since live updates show the result.
func actionDone(c echo.Context, back string) error {
	if c.Request().Header.Get("X-Requested-With") != "" {
		return c.NoContent(http.StatusNoContent)
	}
	return c.Redirect(http.StatusFound, back)
}

func getAndHead(e *echo.Echo, path string, getHandler func(c echo.Context) error, headHandler func(c echo.Context) error, m ...echo.MiddlewareFunc) {
	e.GET(path, getHandler, m...)
	e.HEAD(path, headHandler, m...)
}

// https://tus.github.io/tusd/advanced-topics/usage-package/
func addTusHandlers(e *echo.Echo, uploadEndpoints map[string]echo.MiddlewareFunc) error {
	uploadsPath := storage.GetUploadsPath()
	store := filestore.New(uploadsPath)
	locker := filelocker.New(uploadsPath)
	composer := tusd.NewStoreComposer()
	store.UseIn(composer)
	locker.UseIn(composer)
	logger := xzerolog.NewHandler(&log.Logger)
	handler, err := tusd.NewUnroutedHandler(tusd.Config{
		BasePath:              "/files/",
		StoreComposer:         composer,
		NotifyCompleteUploads: true,
		UseRelativeUrls:       true,
		Logger:                log3.New(logger),
	})
	go func() {
		for {
			event := <-handler.CompleteUploads
			storage.Uploads.Add(event.Upload.ID)
		}
	}()
	if err != nil {
		return err
	}
	tusMiddleware := echo.WrapMiddleware(handler.Middleware)
	stripMiddleware := echo.WrapMiddleware(func(h http.Handler) http.Handler {
		return http.StripPrefix("/files/", h)
	})
	for prefix, authMiddleware := range uploadEndpoints {
		// middlewares run in order, make sure auth goes first!
		e.POST(prefix, func(c echo.Context) error {
			handler.PostFile(c.Response().Writer, c.Request())
			return nil
		}, authMiddleware, tusMiddleware)
	}
	e.HEAD("/files/:file_id", func(c echo.Context) error {
		handler.HeadFile(c.Response().Writer, c.Request())
		return nil
	}, stripMiddleware, tusMiddleware)
	e.PATCH("/files/:file_id", func(c echo.Context) error {
		handler.PatchFile(c.Response().Writer, c.Request())
		return nil
	}, stripMiddleware, tusMiddleware)
	return nil
}

// staticHandler serves StaticFS by request path, with content-hash ETags since embedded files have no
// modification time. The ETags are weak because the gzip middleware may change the encoding.
func staticHandler() echo.HandlerFunc {
	etags := map[string]string{}
	if err := fs.WalkDir(assets.StaticFS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(assets.StaticFS, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		etags[name] = `W/"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	}); err != nil {
		log.Fatal().Err(err).Msg("hash static files")
	}
	return func(c echo.Context) error {
		name := strings.TrimPrefix(c.Request().URL.Path, "/")
		etag, ok := etags[name]
		if !ok {
			return c.NoContent(http.StatusNotFound)
		}
		file, err := assets.StaticFS.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		c.Response().Header().Set("Cache-Control", "no-cache")
		c.Response().Header().Set("ETag", etag)
		http.ServeContent(c.Response(), c.Request(), name, time.Time{}, file.(io.ReadSeeker))
		return nil
	}
}

// skipStaticGzip skips already-compressed formats, and range requests, whose byte offsets refer to the
// uncompressed file.
func skipStaticGzip(c echo.Context) bool {
	if c.Request().Header.Get("Range") != "" {
		return true
	}
	switch path.Ext(c.Request().URL.Path) {
	case ".png", ".woff", ".woff2":
		return true
	}
	return false
}

func getEmpty200(c echo.Context) error {
	return c.NoContent(200)
}

func getEmpty200App(c echo.Context, app storage.App) error {
	return c.NoContent(200)
}

// Resolve route IDs consistently without exposing missing resources.
func resolveByID[T any](get func(string) (T, bool)) func(func(echo.Context, T) error) echo.HandlerFunc {
	return func(handle func(echo.Context, T) error) echo.HandlerFunc {
		return func(c echo.Context) error {
			item, ok := get(c.Param("id"))
			if !ok {
				return c.NoContent(http.StatusNotFound)
			}
			return handle(c, item)
		}
	}
}
