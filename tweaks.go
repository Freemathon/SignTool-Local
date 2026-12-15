package main

import (
	"archive/tar"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/assets"
	"LocalSignTools/src/storage"
)

func getTweaks(c echo.Context, app storage.App) error {
	tweaks, err := app.ReadDir(storage.TweaksDir)
	if os.IsNotExist(err) {
		return c.NoContent(404)
	} else if err != nil {
		return err
	}
	if len(tweaks) < 1 {
		return c.NoContent(404)
	}
	appName, err := app.GetString(storage.AppName)
	if err != nil {
		return err
	}
	c.Response().Header().Set("Content-Type", mime.TypeByExtension(".tar"))
	c.Response().Header().Add("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-tweaks.tar"`, appName))
	writer := tar.NewWriter(c.Response().Writer)
	defer writer.Close()
	for _, tweak := range tweaks {
		tweakPath := storage.FSName(filepath.Join(string(storage.TweaksDir), tweak.Name()))
		file, err := app.GetFile(tweakPath)
		if err != nil {
			return err
		}
		defer file.Close()
		stat, err := app.Stat(tweakPath)
		if err != nil {
			return err
		}
		if err := writer.WriteHeader(&tar.Header{
			Name: tweak.Name(),
			Mode: 0600,
			Size: stat.Size(),
		}); err != nil {
			return err
		}
		if _, err := io.Copy(writer, file); err != nil {
			return err
		}
	}
	return nil
}

// saveUploadAsTweak moves a completed tus upload into the tweak library.
func saveUploadAsTweak(uploadId string) (storage.Tweak, error) {
	upload, ok := storage.Uploads.Get(uploadId)
	if !ok {
		return nil, errors.New("no tweak upload file with id " + uploadId)
	}
	defer storage.Uploads.Delete(uploadId)
	info, err := upload.GetInfo()
	if err != nil {
		return nil, err
	}
	data, err := upload.GetData()
	if err != nil {
		return nil, err
	}
	defer data.Close()
	return storage.Tweaks.New(data, info.MetaData["filename"])
}

func uploadTweaks(c echo.Context) error {
	tweakIds := c.FormValue(formNames.FormTweakIds)
	if tweakIds != "" {
		for tweakId := range strings.SplitSeq(tweakIds, ",") {
			if _, err := saveUploadAsTweak(tweakId); err != nil {
				return err
			}
		}
	}
	return actionDone(c, "/#tweaks")
}

func downloadTweak(c echo.Context, tweak storage.Tweak) error {
	file, err := tweak.GetFile(storage.TweakFile)
	if err != nil {
		return err
	}
	defer file.Close()
	return writeFileResponse(c, file, tweak, storage.TweakName)
}

func renderRenameTweak(c echo.Context, tweak storage.Tweak) error {
	name, err := tweak.GetString(storage.TweakName)
	if err != nil {
		return err
	}
	data := assets.RenameData{Kind: "Tweak", Name: name, BackUrl: "/#tweaks"}
	if ext := filepath.Ext(name); ext != "" {
		data.Hint = fmt.Sprintf("The extension (%s) is kept so the tweak is still injected correctly.", ext)
	}
	return renderRename(c, data)
}

// renameTweak renames a library tweak, keeping its original file extension since
// the signer uses it to decide how to inject the tweak.
func renameTweak(c echo.Context, tweak storage.Tweak) error {
	oldName, err := tweak.GetString(storage.TweakName)
	if err != nil {
		return err
	}
	newName, err := storage.SanitizeTweakName(c.FormValue("name"))
	if err != nil {
		return c.String(400, err.Error())
	}
	if ext := filepath.Ext(oldName); !strings.EqualFold(filepath.Ext(newName), ext) {
		newName += ext
	}
	if err := tweak.SetString(storage.TweakName, newName); err != nil {
		return err
	}
	return actionDone(c, "/#tweaks")
}

func deleteTweak(c echo.Context, tweak storage.Tweak) error {
	if err := storage.Tweaks.Delete(tweak.GetId()); err != nil {
		return err
	}
	return actionDone(c, "/#tweaks")
}

func getTweakViews() ([]assets.Tweak, error) {
	tweaks, err := storage.Tweaks.GetAll()
	if err != nil {
		return nil, err
	}
	var views []assets.Tweak
	for _, tweak := range tweaks {
		name, err := tweak.GetString(storage.TweakName)
		if err != nil {
			log.Err(err).Str("tweak_id", tweak.GetId()).Msg("get tweak name")
			continue
		}
		size := ""
		if stat, err := tweak.Stat(storage.TweakFile); err == nil {
			size = formatSize(stat.Size())
		}
		modTime := ""
		if t, err := tweak.GetModTime(); err == nil {
			modTime = t.Format(time.RFC822)
		}
		views = append(views, assets.Tweak{
			Id:          tweak.GetId(),
			Name:        name,
			Size:        size,
			ModTime:     modTime,
			DownloadUrl: path.Join("/tweaks", tweak.GetId(), "download"),
			DeleteUrl:   path.Join("/tweaks", tweak.GetId(), "delete"),
			RenameUrl:   path.Join("/tweaks", tweak.GetId(), "rename"),
		})
	}
	return views, nil
}

func formatSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}
