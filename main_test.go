package main

import (
	"LocalSignTools/src/assets"
	"LocalSignTools/src/builders"
	"LocalSignTools/src/config"
	"LocalSignTools/src/storage"
	"LocalSignTools/src/util"
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"github.com/eventials/go-tus"
	"github.com/google/uuid"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var (
	builderKey      = uuid.NewString()
	saveDir         = ""
	profileId       = uuid.NewString()
	profileCert     []byte
	profileName     = uuid.NewString()
	profileCertPass = "1234"
	profileProv     = uuid.NewString()
	unsignedData    = uuid.NewString()
	signedData      = uuid.NewString()
)

func TestMain(m *testing.M) {
	var err error
	saveDir, err = os.MkdirTemp("", "data-test")
	if err != nil {
		log.Fatal().Err(err).Send()
	}
	defer func() {
		if err := os.RemoveAll(saveDir); err != nil {
			log.Fatal().Err(err).Send()
		}
	}()

	profileDir := filepath.Join(saveDir, "profiles", profileId)
	if err := os.MkdirAll(profileDir, os.ModePerm); err != nil {
		log.Fatal().Err(err).Send()
	}
	profileCert, err = os.ReadFile("cert-test.p12")
	if err != nil {
		log.Fatal().Err(err).Send()
	}
	contentMap := map[string][]byte{
		"cert.p12":             profileCert,
		"cert_pass.txt":        []byte(profileCertPass),
		"name.txt":             []byte(profileName),
		"prov.mobileprovision": []byte(profileProv),
	}
	for key, val := range contentMap {
		if err := os.WriteFile(filepath.Join(profileDir, key), val, os.ModePerm); err != nil {
			log.Fatal().Err(err).Send()
		}
	}

	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	config.Current = config.Config{
		Builder: map[string]builders.Builder{
			"Integrated": &testBuilder{builders.MakeIntegrated(&builders.IntegratedData{})},
		},
		File: &config.File{
			ServerUrl:           "http://" + server.Listener.Addr().String(),
			SaveDir:             saveDir,
			CleanupIntervalMins: 0,
		},
		BuilderKey: builderKey,
		EnvProfile: &config.EnvProfile{},
	}
	storage.Load()

	server.Config.Handler = newServer()
	server.Start()
	m.Run()
}

// Leave jobs queued for the test client, which exercises the job API.
type testBuilder struct{ *builders.Integrated }

var triggerHit atomic.Bool

func (b *testBuilder) Trigger() error { triggerHit.Store(true); return nil }

func TestIntegration(t *testing.T) {
	uploadUnsigned(t)
	assert.True(t, triggerHit.Load())
	validateFile(t, unsignedData, func(app storage.App) (storage.ReadonlyFile, error) {
		return app.GetFile(storage.AppUnsignedFile)
	})
	returnId := takeJob(t)
	uploadSignedFile(t, returnId)
	validateFile(t, signedData, func(app storage.App) (storage.ReadonlyFile, error) {
		return app.GetFile(storage.AppSignedFile)
	})
	validateManifest(t)
	validateNoIcon(t)
	validateStatus(t)
}

// the test app isn't a real IPA, so it has no icon or version but must still sign
func validateNoIcon(t *testing.T) {
	apps, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	assert.Equal(t, 1, len(apps))
	stat, err := apps[0].Stat(storage.AppIcon)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), stat.Size())
	version, err := apps[0].GetString(storage.AppVersion)
	assert.NoError(t, err)
	assert.Equal(t, "", version)
	platform, err := apps[0].GetString(storage.AppPlatform)
	assert.NoError(t, err)
	assert.Equal(t, "", platform)
	resp, err := http.Get(config.Current.ServerUrl + "/apps/" + apps[0].GetId() + "/icon")
	assert.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 404, resp.StatusCode)
}

func TestTweakLibrary(t *testing.T) {
	tweakName := "test.dylib"
	tweakData := uuid.NewString()

	// upload a tweak into the library
	uploadId := tusUploadNamed(t, []byte(tweakData), tweakName)
	postForm(t, "/tweaks", url.Values{formNames.FormTweakIds: {uploadId}})
	tweaks, err := storage.Tweaks.GetAll()
	assert.NoError(t, err)
	assert.Len(t, tweaks, 1)
	tweak := tweaks[0]
	name, err := tweak.GetString(storage.TweakName)
	assert.NoError(t, err)
	assert.Equal(t, tweakName, name)
	_, ok := storage.Uploads.Get(uploadId)
	assert.False(t, ok, "tus upload should be consumed")

	// download it back
	resp, err := http.Get(config.Current.ServerUrl + "/tweaks/" + tweak.GetId() + "/download")
	assert.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.NoError(t, err)
	assert.EqualValues(t, tweakData, b)

	// rename it; the original extension is kept when dropped or changed
	resp, err = http.Get(config.Current.ServerUrl + "/tweaks/" + tweak.GetId() + "/rename")
	assert.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	postForm(t, "/tweaks/"+tweak.GetId()+"/rename", url.Values{"name": {"../renamed"}})
	name, err = tweak.GetString(storage.TweakName)
	assert.NoError(t, err)
	assert.Equal(t, "renamed.dylib", name)
	postForm(t, "/tweaks/"+tweak.GetId()+"/rename", url.Values{"name": {"renamed.deb"}})
	name, err = tweak.GetString(storage.TweakName)
	assert.NoError(t, err)
	assert.Equal(t, "renamed.deb.dylib", name)
	postForm(t, "/tweaks/"+tweak.GetId()+"/rename", url.Values{"name": {"renamed.dylib"}})
	tweakName = "renamed.dylib"

	// sign an app with the saved tweak
	appsBefore, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	fileId := tusUpload(t, []byte(unsignedData))
	postForm(t, "/apps", url.Values{
		formNames.FormFileId:        {fileId},
		formNames.FormProfileId:     {profileId},
		formNames.FormBuilderId:     {"Integrated"},
		formNames.FormSavedTweakIds: {tweak.GetId()},
	})
	appsAfter, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	assert.Len(t, appsAfter, len(appsBefore)+1)
	app := appsAfter[0] // newest first
	defer func() {
		if job, ok := storage.Jobs.GetByAppId(app.GetId()); ok {
			storage.Jobs.DeleteById(job.Id)
		}
		assert.NoError(t, storage.Apps.Delete(app.GetId()))
	}()
	file, err := app.GetFile(storage.FSName(path.Join(string(storage.TweaksDir), tweakName)))
	assert.NoError(t, err)
	b, err = io.ReadAll(file)
	file.Close()
	assert.NoError(t, err)
	assert.EqualValues(t, tweakData, b)

	// deleting the library tweak keeps the app's copy
	resp, err = http.Get(config.Current.ServerUrl + "/tweaks/" + tweak.GetId() + "/delete")
	assert.NoError(t, err)
	resp.Body.Close()
	_, ok = storage.Tweaks.Get(tweak.GetId())
	assert.False(t, ok)
	_, err = app.Stat(storage.FSName(path.Join(string(storage.TweaksDir), tweakName)))
	assert.NoError(t, err)
}

func postForm(t *testing.T, endpoint string, form url.Values) {
	resp, err := http.PostForm(config.Current.ServerUrl+endpoint, form)
	assert.NoError(t, err)
	resp.Body.Close()
	assert.NoError(t, util.Check2xxCode(resp.StatusCode))
}

func tusUploadNamed(t *testing.T, data []byte, name string) string {
	tusClient, err := tus.NewClient(config.Current.ServerUrl+"/tus/", nil)
	assert.NoError(t, err)
	upload := tus.NewUploadFromBytes(data)
	if name != "" {
		upload.Metadata["filename"] = name
	}
	tusUpload, err := tusClient.CreateUpload(upload)
	assert.NoError(t, err)
	assert.NoError(t, tusUpload.Upload())
	// completion is delivered asynchronously via tusd's CompleteUploads channel
	id := path.Base(tusUpload.Url())
	for i := 0; i < 100; i++ {
		if _, ok := storage.Uploads.Get(id); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return id
}

func validateManifest(t *testing.T) {
	apps, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	assert.Len(t, apps, 1)
	manifestBytes, err := makeManifest(config.Current.ServerUrl, apps[0])
	assert.NoError(t, err)
	assert.NoError(t, validateXML(string(manifestBytes)))
}

func validateFile(t *testing.T, actualData string, f func(storage.App) (storage.ReadonlyFile, error)) {
	apps, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	assert.Len(t, apps, 1)
	file, err := f(apps[0])
	assert.NoError(t, err)
	defer file.Close()
	b, err := io.ReadAll(file)
	assert.NoError(t, err)
	assert.EqualValues(t, actualData, b)
}

func tusUpload(t *testing.T, data []byte) string {
	return tusUploadNamed(t, data, "")
}

func uploadSignedFile(t *testing.T, returnId string) {
	fileId := tusUpload(t, []byte(signedData))
	form := url.Values{
		"file_id": {fileId}}
	req, err := http.NewRequest("POST",
		fmt.Sprintf("%s/jobs/%s/signed", config.Current.ServerUrl, returnId), strings.NewReader(form.Encode()))
	assert.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+builderKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	assert.NoError(t, util.Check2xxCode(resp.StatusCode))
}

func takeJob(t *testing.T) string {
	req, err := http.NewRequest("GET", config.Current.ServerUrl+"/jobs", nil)
	assert.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+builderKey)
	resp, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	assert.NoError(t, util.Check2xxCode(resp.StatusCode))

	var id string
	reader := tar.NewReader(resp.Body)
	for {
		header, err := reader.Next()
		assert.NoError(t, err)
		if header.Name == "id.txt" {
			b, err := io.ReadAll(reader)
			assert.NoError(t, err)
			id = string(b)
			break
		}
	}
	resp, err = http.DefaultClient.Do(req)
	assert.NoError(t, err)
	assert.Equal(t, resp.StatusCode, 404)
	return id
}

func TestAuthenticationNone(t *testing.T) {
	resp, err := http.Get(config.Current.ServerUrl + "/jobs")
	assert.NoError(t, err)
	assert.Equal(t, resp.StatusCode, 400)
}

func TestAuthenticationWrong(t *testing.T) {
	req, err := http.NewRequest("GET", config.Current.ServerUrl+"/jobs", nil)
	assert.NoError(t, err)
	req.Header.Set("Authorization", "Bearer 1234")
	resp, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	assert.Equal(t, resp.StatusCode, 401)
}

func uploadUnsigned(t *testing.T) {
	fileId := tusUpload(t, []byte(unsignedData))
	form := url.Values{
		formNames.FormFileId:     {fileId},
		formNames.FormProfileId:  {profileId},
		formNames.FormAllDevices: {"true"},
		formNames.FormAppDebug:   {"true"},
		formNames.FormFileShare:  {"true"},
		formNames.FormBuilderId:  {"Integrated"},
	}
	req, err := http.NewRequest("POST", config.Current.ServerUrl+"/apps", strings.NewReader(form.Encode()))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	assert.NoError(t, util.Check2xxCode(resp.StatusCode))
}

func TestEscapeXML(t *testing.T) {
	escapedText, err := escapeXML("This & That")
	assert.NoError(t, err)
	assert.Equal(t, "This &amp; That", escapedText)
}

func validateXML(input string) error {
	decoder := xml.NewDecoder(strings.NewReader(input))
	for {
		err := decoder.Decode(new(any))
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func readSSEEvent(r *bufio.Reader, eventType string) string {
	event, data := "", ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return ""
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "":
			if event == eventType {
				return data
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data += strings.TrimPrefix(line, "data: ")
		}
	}
}

func TestLiveEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", config.Current.ServerUrl+"/events", nil)
	assert.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	if !assert.NoError(t, err) {
		return
	}
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	// changes coalesce, so wait for the expected state rather than counting frames
	reader := bufio.NewReader(resp.Body)
	states := make(chan liveState)
	go func() {
		defer close(states)
		for {
			var s liveState
			data := readSSEEvent(reader, "state")
			if data == "" || json.Unmarshal([]byte(data), &s) != nil {
				return
			}
			select {
			case states <- s:
			case <-ctx.Done():
				return
			}
		}
	}()
	waitFor := func(desc string, pred func(liveState) bool) liveState {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case s, ok := <-states:
				if !ok {
					t.Fatalf("event stream ended while waiting for %s", desc)
				}
				if pred(s) {
					return s
				}
			case <-timeout:
				t.Fatalf("timed out waiting for %s", desc)
			}
		}
	}

	waitFor("initial state", func(liveState) bool { return true })

	tweakName := uuid.NewString() + ".dylib"
	tweak, err := storage.Tweaks.New(strings.NewReader("data"), tweakName)
	if !assert.NoError(t, err) {
		return
	}
	defer storage.Tweaks.Delete(tweak.GetId())
	state := waitFor("tweak added", func(s liveState) bool {
		return strings.Contains(s.Tweaks, tweakName) && strings.Contains(s.SavedTweaks, tweakName)
	})
	assert.Contains(t, state.Tweaks, `data-id="`+tweak.GetId()+`"`)

	assert.NoError(t, storage.Tweaks.Delete(tweak.GetId()))
	waitFor("tweak deleted", func(s liveState) bool {
		return !strings.Contains(s.Tweaks, tweakName) && !strings.Contains(s.SavedTweaks, tweakName)
	})
}

// the install link only takes iOS apps, which iPhones, iPads and Apple silicon Macs can all install
func TestInstallButtonOnlyForIOS(t *testing.T) {
	render := func(app assets.App) string {
		var buf bytes.Buffer
		assert.NoError(t, indexTemplate.ExecuteTemplate(&buf, "apps", assets.IndexData{Apps: []assets.App{app}}))
		return buf.String()
	}
	install := ">Install</a>"
	assert.Contains(t, render(assets.App{Id: "a", Status: assets.AppStatusSigned, InstallUrl: "/install"}), install)
	assert.NotContains(t, render(assets.App{Id: "a", Status: assets.AppStatusSigned, IsMac: true, InstallUrl: "/install"}), install)
	assert.NotContains(t, render(assets.App{Id: "a", Status: assets.AppStatusFailed, InstallUrl: "/install"}), install)
}

func validateStatus(t *testing.T) {
	apps, err := storage.Apps.GetAll()
	assert.NoError(t, err)
	views, err := buildAppViews()
	if err != nil || len(views) != 1 {
		t.Fatalf("app views: %v, %v", views, err)
	}
	assert.Equal(t, "/apps/"+apps[0].GetId()+"/status", views[0].WorkflowUrl)
	resp, err := http.Get(config.Current.ServerUrl + views[0].WorkflowUrl)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	assert.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	assert.JSONEq(t, `{"type":"integrated","active_jobs":0,"pending_jobs":0}`, string(body))
}

// apps come from a map, so equal times must not leave their order to chance
func TestAppOrderIsStable(t *testing.T) {
	profile, ok := storage.Profiles.GetById(profileId)
	assert.True(t, ok)
	appsDir := filepath.Join(config.Current.SaveDir, "apps")
	same := time.Now().Add(-time.Hour).Truncate(time.Second)
	var ids []string
	for range 6 {
		app, err := storage.Apps.New(strings.NewReader("x"), "same.ipa", profile, "", "", "Integrated", nil)
		assert.NoError(t, err)
		defer storage.Apps.Delete(app.GetId())
		assert.NoError(t, os.Chtimes(filepath.Join(appsDir, app.GetId()), same, same))
		ids = append(ids, app.GetId())
	}
	newest, err := storage.Apps.New(strings.NewReader("x"), "newest.ipa", profile, "", "", "Integrated", nil)
	assert.NoError(t, err)
	defer storage.Apps.Delete(newest.GetId())
	sort.Strings(ids)
	want := append([]string{newest.GetId()}, ids...)

	for range 20 {
		apps, err := storage.Apps.GetAll()
		assert.NoError(t, err)
		var got []string
		for _, app := range apps {
			if slices.Contains(want, app.GetId()) {
				got = append(got, app.GetId())
			}
		}
		assert.Equal(t, want, got)
	}
}

// reading an app's info later, e.g. after an update, must not change its date or position
func TestSaveInfoKeepsModTime(t *testing.T) {
	profile, ok := storage.Profiles.GetById(profileId)
	assert.True(t, ok)
	app, err := storage.Apps.New(strings.NewReader("x"), "old.ipa", profile, "", "", "Integrated", nil)
	assert.NoError(t, err)
	defer storage.Apps.Delete(app.GetId())
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	assert.NoError(t, os.Chtimes(filepath.Join(config.Current.SaveDir, "apps", app.GetId()), old, old))
	assert.NoError(t, app.RemoveFile(storage.AppPlatform))
	assert.NoError(t, os.Chtimes(filepath.Join(config.Current.SaveDir, "apps", app.GetId()), old, old))

	_ = app.SaveInfo()
	modTime, err := app.GetModTime()
	assert.NoError(t, err)
	assert.True(t, modTime.Equal(old), "mod time moved to %v", modTime)
	_, err = app.Stat(storage.AppPlatform)
	assert.NoError(t, err)
}
