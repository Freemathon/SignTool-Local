package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"

	"LocalSignTools/src/assets"
	"LocalSignTools/src/config"
	"LocalSignTools/src/signing"
	"LocalSignTools/src/storage"
)

func failJob(c echo.Context, job *storage.ReturnJob) error {
	if !storage.Jobs.DeleteById(job.Id) {
		return errors.New("unable to delete return job " + job.Id)
	}
	return c.NoContent(200)
}

func uploadSignedApp(c echo.Context, job *storage.ReturnJob) error {
	app, ok := storage.Apps.Get(job.AppId)
	if !ok {
		return errors.New(fmt.Sprintf("return job %s appid %s not resolved", job.Id, job.AppId))
	}
	fileId := c.FormValue(formNames.FormFileId)
	upload, ok := storage.Uploads.Get(fileId)
	if !ok {
		return errors.New("no app upload file with id " + fileId)
	}
	defer storage.Uploads.Delete(fileId)
	file, err := upload.GetData()
	if err != nil {
		return err
	}
	defer file.Close()
	if err := app.SetFile(storage.AppSignedFile, file); err != nil {
		return err
	}
	if err := app.SetString(storage.AppBundleId, c.FormValue("bundle_id")); err != nil {
		return err
	}
	if !storage.Jobs.DeleteById(job.Id) {
		return errors.New("unable to delete return job " + job.Id)
	}
	return c.NoContent(200)
}

func get2FA(c echo.Context, job *storage.ReturnJob) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	select {
	case code := <-job.Codes():
		return c.String(200, code)
	default:
		return c.NoContent(404)
	}
}

func getLastJob(c echo.Context) error {
	if err := storage.Jobs.TakeLastJob(c.Response()); errors.Is(err, storage.ErrNotFound) {
		return c.NoContent(404)
	} else if err != nil {
		return err
	}
	return c.NoContent(200)
}

func render2FAPage(c echo.Context, app storage.App) error {
	job, ok := storage.Jobs.GetByAppId(app.GetId())
	if !ok {
		return c.String(http.StatusConflict, "No active signing job. Return to the app list.")
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	// The job ID is a server-generated UUID. Bind an open form to this signing attempt.
	return c.HTML(200, strings.Replace(assets.TwoFactorHtml, "__JOB_ID__", job.Id, 1))
}

func set2FA(c echo.Context, app storage.App) error {
	job, ok := storage.Jobs.GetByAppId(app.GetId())
	if !ok || (c.FormValue("job_id") != "" && c.FormValue("job_id") != job.Id) {
		return c.String(http.StatusConflict, "This signing job is no longer active.")
	}
	code := strings.TrimSpace(c.FormValue("formToken"))
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return c.String(http.StatusBadRequest, "Enter six digits.")
	}
	if !job.SubmitCode(code) {
		return c.String(http.StatusConflict, "This job has already received a verification code.")
	}
	return actionDone(c, "/")
}

// Show current local job counts without exposing the signing log or builder secrets.
func getAppStatus(c echo.Context, app storage.App) error {
	id, err := app.GetString(storage.AppBuilderId)
	if err != nil {
		return err
	}
	builder, ok := config.Current.Builder[id]
	if !ok {
		return c.NoContent(http.StatusNotFound)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, builder.Status())
}

func getUnsignedAppJob(c echo.Context, job *storage.ReturnJob) error {
	app, ok := storage.Apps.Get(job.AppId)
	if !ok {
		return c.NoContent(404)
	}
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

func uploadUnsignedApp(c echo.Context) error {
	profileId := c.FormValue(formNames.FormProfileId)
	profile, ok := storage.Profiles.GetById(profileId)
	if !ok {
		return errors.New("no profile with id " + profileId)
	}
	builderId := c.FormValue(formNames.FormBuilderId)
	builder, ok := config.Current.Builder[builderId]
	if !ok {
		return errors.New("no builder with id " + builderId)
	}

	var file io.ReadCloser
	var fileName string
	fileId := c.FormValue(formNames.FormFileId)
	fileUrl := c.FormValue(formNames.FormFileUrl)
	if fileUrl != "" {
		resp, err := http.Get(fileUrl)
		if err != nil {
			return c.String(400, "Failed to download app from url: "+err.Error())
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			resp.Body.Close()
			return c.String(400, "Failed to download app from url: "+resp.Status)
		}
		file = resp.Body
		defer file.Close()
		fileName = filepath.Base(fileUrl)
	} else if app, ok := storage.Apps.Get(fileId); ok {
		readonlyFile, err := app.GetFile(storage.AppUnsignedFile)
		if err != nil {
			return err
		}
		file = readonlyFile
		defer file.Close()
		fileName, err = app.GetString(storage.AppName)
		if err != nil {
			return err
		}
	} else if upload, ok := storage.Uploads.Get(fileId); ok {
		defer storage.Uploads.Delete(fileId)
		readonlyFile, err := upload.GetData()
		if err != nil {
			return err
		}
		file = readonlyFile
		defer file.Close()
		info, err := upload.GetInfo()
		if err != nil {
			return err
		}
		fileName = info.MetaData["filename"]
	} else {
		return errors.New("no app upload file with id " + fileId)
	}

	idType := c.FormValue(formNames.FormId)
	userBundleId := c.FormValue(formNames.FormIdCustomText)
	signArgs := buildSignArgs(c, idType, userBundleId)
	bundleName := c.FormValue(formNames.FormBundleName)
	if bundleName != "" {
		fileName = fmt.Sprintf("%s (%s)%s",
			strings.TrimSuffix(fileName, filepath.Ext(fileName)), bundleName, filepath.Ext(fileName))
	}
	tweakMap := map[string]io.Reader{}
	formParams, err := c.FormParams()
	if err != nil {
		return err
	}
	for _, savedId := range formParams[formNames.FormSavedTweakIds] {
		tweak, ok := storage.Tweaks.Get(savedId)
		if !ok {
			return errors.New("no saved tweak with id " + savedId)
		}
		name, err := tweak.GetString(storage.TweakName)
		if err != nil {
			return err
		}
		readonlyFile, err := tweak.GetFile(storage.TweakFile)
		if err != nil {
			return err
		}
		defer readonlyFile.Close()
		tweakMap[name] = readonlyFile
	}
	tweakIds := c.FormValue(formNames.FormTweakIds)
	if tweakIds != "" {
		for tweakId := range strings.SplitSeq(tweakIds, ",") {
			tweak, ok := storage.Uploads.Get(tweakId)
			if !ok {
				return errors.New("no tweak upload file with id " + tweakId)
			}
			defer storage.Uploads.Delete(tweakId)
			readonlyFile, err := tweak.GetData()
			if err != nil {
				return err
			}
			defer readonlyFile.Close()
			info, err := tweak.GetInfo()
			if err != nil {
				return err
			}
			tweakMap[info.MetaData["filename"]] = readonlyFile
		}
	}
	app, err := storage.Apps.New(file, fileName, profile, signArgs, userBundleId, builderId, tweakMap)
	if err != nil {
		return err
	}
	if bundleName != "" {
		if err := app.SetString(storage.AppBundleName, bundleName); err != nil {
			return err
		}
	}
	if err := signing.Start(app, builder); err != nil {
		return err
	}
	return actionDone(c, "/")
}

func resignApp(c echo.Context, app storage.App) error {
	builderId, err := app.GetString(storage.AppBuilderId)
	if err != nil {
		return err
	}
	builder, ok := config.Current.Builder[builderId]
	if !ok {
		return errors.New("no builder with id " + builderId)
	}
	if err := app.RemoveFile(storage.AppSignedFile); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := app.ResetModTime(); err != nil {
		return err
	}
	if err := signing.Start(app, builder); err != nil {
		return err
	}
	return actionDone(c, "/")
}

func buildSignArgs(c echo.Context, idType, userBundleId string) string {
	var signArgs strings.Builder
	if c.FormValue(formNames.FormAllDevices) != "" {
		signArgs.WriteString(" -a")
	}
	if c.FormValue(formNames.FormMac) != "" {
		signArgs.WriteString(" -m")
	}
	if c.FormValue(formNames.FormAppDebug) != "" {
		signArgs.WriteString(" -d")
	}
	if c.FormValue(formNames.FormFileShare) != "" {
		signArgs.WriteString(" -s")
	}
	if c.FormValue(formNames.FormIdEncode) != "" {
		signArgs.WriteString(" -e")
	}
	if c.FormValue(formNames.FormIdForceOriginal) != "" {
		signArgs.WriteString(" -o")
	}
	if c.FormValue(formNames.FormIdPatch) != "" {
		signArgs.WriteString(" -p")
	}
	if idType == formNames.FormIdProv {
		signArgs.WriteString(" -n")
	} else if idType == formNames.FormIdCustom {
		signArgs.WriteString(" -b " + userBundleId)
	}
	return signArgs.String()
}
