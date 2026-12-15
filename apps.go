package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	htmlTemplate "html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	textTemplate "text/template"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/assets"
	"LocalSignTools/src/storage"
	"LocalSignTools/src/util"
)

func renderInstall(c echo.Context, app storage.App) error {
	usingManifestProxy := false
	baseUrl := getBaseUrl(c)
	manifestUrl := ""
	var err error
	if strings.HasPrefix(baseUrl, "https") {
		// must be a full URL
		manifestUrl, err = util.JoinUrls(baseUrl, "/apps", app.GetId(), "manifest")
		if err != nil {
			return errors.WithMessage(err, "build manifest url")
		}
	} else {
		usingManifestProxy = true
		downloadFullUrl, err := util.JoinUrls(baseUrl, "/apps", app.GetId(), "signed")
		if err != nil {
			return errors.WithMessage(err, "build download url")
		}
		proxyUrl := url.URL{
			Scheme: "https",
			Host:   "ota.signtools.workers.dev",
			Path:   "/v1",
		}
		name, err := app.GetString(storage.AppName)
		if err != nil {
			logErrApp(err, app).Msg("get name")
		}
		bundleId, _ := app.GetString(storage.AppBundleId)

		query := url.Values{
			"ipa":   []string{downloadFullUrl},
			"title": []string{name},
			"id":    []string{bundleId},
		}
		proxyUrl.RawQuery = query.Encode()
		manifestUrl = proxyUrl.String()
	}
	if usingManifestProxy {
		log.Warn().Str("base_url", getBaseUrl(c)).Msg("using OTA manifest proxy, installation may not work")
	}
	appName, err := app.GetString(storage.AppName)
	if err != nil {
		return err
	}
	data := assets.InstallData{
		ManifestUrl: manifestUrl,
		AppName:     appName,
	}
	t, err := htmlTemplate.New("").Parse(assets.InstallHtml)
	if err != nil {
		return err
	}
	var result bytes.Buffer
	if err := t.Execute(&result, data); err != nil {
		return err
	}
	return c.HTMLBlob(200, result.Bytes())
}

func renderRenameApp(c echo.Context, app storage.App) error {
	appName, err := app.GetString(storage.AppName)
	if err != nil {
		return err
	}
	data := assets.RenameData{Kind: "App", Name: appName, BackUrl: "/"}
	return renderRename(c, data)
}

func renderRename(c echo.Context, data assets.RenameData) error {
	t, err := htmlTemplate.New("").Parse(assets.RenameHtml)
	if err != nil {
		return err
	}
	var result bytes.Buffer
	if err := t.Execute(&result, data); err != nil {
		return err
	}
	return c.HTMLBlob(200, result.Bytes())
}

func renameApp(c echo.Context, app storage.App) error {
	if err := app.SetString(storage.AppName, c.FormValue("name")); err != nil {
		return err
	}
	return actionDone(c, "/")
}

func deleteApp(c echo.Context, app storage.App) error {
	if err := storage.Apps.Delete(app.GetId()); err != nil {
		return err
	}
	return actionDone(c, "/")
}

func getManifest(c echo.Context, app storage.App) error {
	manifestBytes, err := makeManifest(getBaseUrl(c), app)
	if err != nil {
		return err
	}
	return c.Blob(200, "text/plain", manifestBytes)
}

func getBaseUrl(c echo.Context) string {
	var host = ""
	if value := c.Request().Header.Get("X-Forwarded-Host"); value != "" {
		host = value
	} else {
		host = c.Request().Host
	}
	serverUrl := url.URL{
		Scheme: c.Scheme(),
		Host:   host,
	}
	return serverUrl.String()
}

func makeManifest(baseUrl string, app storage.App) ([]byte, error) {
	t, err := textTemplate.New("").Funcs(
		textTemplate.FuncMap{"escape": func(text string) (string, error) {
			return escapeXML(text)
		}},
	).Parse(assets.ManifestPlist)
	if err != nil {
		return nil, err
	}
	appName, err := app.GetString(storage.AppName)
	if err != nil {
		return nil, err
	}
	bundleId, err := app.GetString(storage.AppBundleId)
	if err != nil {
		return nil, err
	}
	downloadUrl, err := util.JoinUrls(baseUrl, "/apps", app.GetId(), "signed")
	if err != nil {
		return nil, err
	}
	data := assets.ManifestData{
		DownloadUrl: downloadUrl,
		BundleId:    bundleId,
		Title:       appName,
	}
	var result bytes.Buffer
	if err := t.Execute(&result, data); err != nil {
		return nil, err
	}
	return result.Bytes(), nil
}

func escapeXML(str string) (string, error) {
	buff := bytes.NewBuffer(nil)
	if err := xml.EscapeText(buff, []byte(str)); err != nil {
		return "", err
	}
	return buff.String(), nil
}

func getSignedApp(c echo.Context, app storage.App) error {
	file, err := app.GetFile(storage.AppSignedFile)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := writeFileResponse(c, file, app, storage.AppName); err != nil {
		return err
	}
	return nil
}

func getAppIcon(c echo.Context, app storage.App) error {
	// apps uploaded before their icon, version or platform were read
	_, iconErr := app.Stat(storage.AppIcon)
	_, versionErr := app.Stat(storage.AppVersion)
	_, platformErr := app.Stat(storage.AppPlatform)
	if os.IsNotExist(iconErr) || os.IsNotExist(versionErr) || os.IsNotExist(platformErr) {
		if err := app.SaveInfo(); err != nil {
			logErrApp(err, app).Msg("read app info")
		}
	}
	stat, err := app.Stat(storage.AppIcon)
	if err != nil {
		return err
	}
	if stat.Size() == 0 {
		return c.NoContent(http.StatusNotFound)
	}
	file, err := app.GetFile(storage.AppIcon)
	if err != nil {
		return err
	}
	defer file.Close()
	c.Response().Header().Set("Content-Type", "image/png")
	c.Response().Header().Set("Cache-Control", "no-cache")
	http.ServeContent(c.Response(), c.Request(), "icon.png", stat.ModTime(), file)
	return nil
}

func getUnsignedApp(c echo.Context, app storage.App) error {
	file, err := app.GetFile(storage.AppUnsignedFile)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := writeFileResponse(c, file, app, storage.AppName); err != nil {
		return err
	}
	return nil
}

type fileOwner interface {
	GetString(storage.FSName) (string, error)
	GetModTime() (time.Time, error)
}

func writeFileResponse(c echo.Context, file io.ReadSeeker, owner fileOwner, nameField storage.FSName) error {
	name, err := owner.GetString(nameField)
	if err != nil {
		return err
	}
	//TODO: Should use the file's mod time, otherwise may tell client to use cached file even though it has changed
	modTime, err := owner.GetModTime()
	if err != nil {
		return err
	}
	c.Response().Header().Add("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeContent(c.Response(), c.Request(), name, modTime, file)
	return nil
}

// logErrApp creates a log event with app context
func logErrApp(err error, app storage.App) *zerolog.Event {
	return log.Err(err).Str("app_id", app.GetId())
}
