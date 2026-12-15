package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	htmlTemplate "html/template"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/assets"
	"LocalSignTools/src/config"
	"LocalSignTools/src/storage"
)

var formNames = assets.FormNames{
	FormFileId:          "file_id",
	FormFileUrl:         "file_url",
	FormTweakIds:        "tweak_ids",
	FormProfileId:       "profile_id",
	FormBuilderId:       "builder_id",
	FormAppDebug:        "app_debug",
	FormAllDevices:      "all_devices",
	FormMac:             "mac",
	FormFileShare:       "file_share",
	FormToken:           "token",
	FormId:              "id",
	FormIdOriginal:      "id_original",
	FormIdProv:          "id_prov",
	FormIdCustom:        "id_custom",
	FormIdCustomText:    "id_custom_text",
	FormIdEncode:        "id_encode",
	FormIdPatch:         "id_patch",
	FormIdForceOriginal: "id_force_original",
	FormBundleName:      "bundle_name",
	FormSavedTweakIds:   "saved_tweak_ids",
}

// indexTemplate's "apps", "tweaks" and "savedTweaks" blocks are also rendered alone by streamEvents.
var indexTemplate = htmlTemplate.Must(htmlTemplate.New("index").Parse(assets.IndexHtml))

func buildAppViews() ([]assets.App, error) {
	apps, err := storage.Apps.GetAll()
	if err != nil {
		return nil, err
	}
	var views []assets.App
	for _, app := range apps {
		isSigned, err := app.IsSigned()
		if err != nil {
			return nil, errors.WithMessage(err, "get is signed")
		}
		modTime, err := app.GetModTime()
		if err != nil {
			return nil, errors.WithMessage(err, "get mod time")
		}
		name, err := app.GetString(storage.AppName)
		if err != nil {
			logErrApp(err, app).Msg("get name")
		}
		// CLI-created apps have no workflow_url. Resolve the local builder for both modes.
		builderID, _ := app.GetString(storage.AppBuilderId)
		workflowUrl := ""
		if _, enabled := config.Current.Builder[builderID]; enabled {
			workflowUrl = path.Join("/apps", app.GetId(), "status")
		}
		bundleId, _ := app.GetString(storage.AppBundleId)
		version, _ := app.GetString(storage.AppVersion)
		platform, _ := app.GetString(storage.AppPlatform)
		profileId, err := app.GetString(storage.AppProfileId)
		if err != nil {
			logErrApp(err, app).Msg("get profile id")
		}
		var profileName string
		if profile, ok := storage.Profiles.GetById(profileId); ok {
			profileName, err = profile.GetString(storage.ProfileName)
			if err != nil {
				logErrApp(err, app).Msg("get profile name")
			}
		} else {
			logErrApp(err, app).Msg("get profile")
			profileName = "unknown"
		}
		jobPending, jobExists := storage.Jobs.GetStatusByAppId(app.GetId())
		var status int
		if isSigned {
			status = assets.AppStatusSigned
		} else if jobPending {
			status = assets.AppStatusWaiting
		} else if jobExists {
			status = assets.AppStatusProcessing
		} else {
			status = assets.AppStatusFailed
		}

		var tweakNames []string
		if tweaks, err := app.ReadDir(storage.TweaksDir); err == nil {
			for _, tweak := range tweaks {
				tweakNames = append(tweakNames, tweak.Name())
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}

		views = append(views, assets.App{
			Id:                  app.GetId(),
			Status:              status,
			Name:                name,
			ModTime:             modTime.Format(time.RFC822),
			WorkflowUrl:         workflowUrl,
			ProfileName:         profileName,
			BundleId:            bundleId,
			Version:             version,
			IsMac:               platform == storage.PlatformMac,
			InstallUrl:          path.Join("/apps", app.GetId(), "install"),
			DownloadSignedUrl:   path.Join("/apps", app.GetId(), "signed"),
			DownloadUnsignedUrl: path.Join("/apps", app.GetId(), "unsigned"),
			DownloadTweaksUrl:   path.Join("/apps", app.GetId(), "tweaks"),
			TwoFactorUrl:        path.Join("/apps", app.GetId(), "2fa"),
			ResignUrl:           path.Join("/apps", app.GetId(), "resign"),
			DeleteUrl:           path.Join("/apps", app.GetId(), "delete"),
			RenameUrl:           path.Join("/apps", app.GetId(), "rename"),
			IconUrl:             path.Join("/apps", app.GetId(), "icon"),
			TweakCount:          len(tweakNames),
			TweakNames:          strings.Join(tweakNames, "\n"),
		})
	}
	return views, nil
}

func buildLiveData() (assets.IndexData, error) {
	data := assets.IndexData{FormNames: formNames}
	var err error
	if data.Apps, err = buildAppViews(); err != nil {
		return data, err
	}
	if data.Tweaks, err = getTweakViews(); err != nil {
		return data, err
	}
	return data, nil
}

func renderIndex(c echo.Context) error {
	data, err := buildLiveData()
	if err != nil {
		return err
	}
	profiles, err := storage.Profiles.GetAll()
	if err != nil {
		return err
	}
	for _, profile := range profiles {
		name, err := profile.GetString(storage.ProfileName)
		if err != nil {
			return err
		}
		isAccount, err := profile.IsAccount()
		if err != nil {
			return err
		}
		data.Profiles = append(data.Profiles, assets.Profile{
			Id:        profile.GetId(),
			Name:      name,
			IsAccount: isAccount,
		})
	}
	for builderId := range config.Current.Builder {
		data.Builders = append(data.Builders, assets.Builder{
			Id:   builderId,
			Name: builderId,
		})
	}
	sort.Slice(data.Builders, func(i, j int) bool {
		name1 := data.Builders[i].Name
		name2 := data.Builders[j].Name
		return name1 < name2
	})
	var result bytes.Buffer
	if err := indexTemplate.Execute(&result, data); err != nil {
		return err
	}
	return c.HTMLBlob(200, result.Bytes())
}

type liveState struct {
	Apps        string `json:"apps"`
	Tweaks      string `json:"tweaks"`
	SavedTweaks string `json:"savedTweaks"`
}

// liveCache shares one render per change across all connected clients.
var liveCache struct {
	sync.Mutex
	version uint64
	payload []byte
}

func renderLiveState() ([]byte, error) {
	version := storage.Changes.Version()
	liveCache.Lock()
	defer liveCache.Unlock()
	if liveCache.payload != nil && liveCache.version == version {
		return liveCache.payload, nil
	}
	data, err := buildLiveData()
	if err != nil {
		return nil, err
	}
	render := func(name string) (string, error) {
		var buf bytes.Buffer
		err := indexTemplate.ExecuteTemplate(&buf, name, data)
		return buf.String(), errors.WithMessagef(err, "render %s", name)
	}
	var state liveState
	if state.Apps, err = render("apps"); err != nil {
		return nil, err
	}
	if state.Tweaks, err = render("tweaks"); err != nil {
		return nil, err
	}
	if state.SavedTweaks, err = render("savedTweaks"); err != nil {
		return nil, err
	}
	// the payload is mostly HTML, don't inflate it with \u003c escapes
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(state); err != nil {
		return nil, err
	}
	liveCache.version = version
	liveCache.payload = bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return liveCache.payload, nil
}

const sseHeartbeat = 25 * time.Second

func streamEvents(c echo.Context) error {
	// subscribe before the first render so no change can slip in between
	changes, cancel := storage.Changes.Subscribe()
	defer cancel()

	res := c.Response()
	res.Header().Set("Content-Type", "text/event-stream")
	res.Header().Set("Cache-Control", "no-cache")
	res.Header().Set("Connection", "keep-alive")
	res.Header().Set("X-Accel-Buffering", "no")
	res.WriteHeader(http.StatusOK)

	var lastSent []byte
	send := func() error {
		payload, err := renderLiveState()
		if err != nil {
			log.Err(err).Msg("render live state")
			return nil
		}
		if bytes.Equal(payload, lastSent) {
			return nil
		}
		lastSent = payload
		if _, err := fmt.Fprintf(res, "event: state\ndata: %s\n\n", payload); err != nil {
			return err
		}
		res.Flush()
		return nil
	}

	if _, err := fmt.Fprint(res, "retry: 3000\n\n"); err != nil {
		return nil
	}
	if err := send(); err != nil {
		return nil
	}
	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()
	ctx := c.Request().Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changes:
			if err := send(); err != nil {
				return nil
			}
		case <-heartbeat.C:
			if _, err := fmt.Fprint(res, ": ping\n\n"); err != nil {
				return nil
			}
			res.Flush()
		}
	}
}
