package storage

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
)

// A signing job waiting to be picked up by a builder.
type signJob struct {
	ts        time.Time
	appId     string
	profileId string
}

// When a signJob has been picked up by a builder, it's replaced
// with a return job waiting for the builder to submit its results.
type ReturnJob struct {
	Id        string
	Ts        time.Time
	AppId     string
	profileId string
	codes     chan string
	submitted atomic.Bool
}

// A spaceauth process accepts one code. Do not acknowledge a second submission
// after the first code has already been forwarded to the child.
func (j *ReturnJob) SubmitCode(code string) bool {
	if !j.submitted.CompareAndSwap(false, true) {
		return false
	}
	j.codes <- code
	return true
}

func (j *ReturnJob) Codes() <-chan string { return j.codes }

// Both builders use the same inputs. Open disk files lazily so even large
// tweaks can be streamed one at a time.
type jobFile struct {
	name string
	open func() (io.ReadCloser, int64, error) // nil for a directory
}

func binaryInput(name string, data []byte) jobFile {
	return jobFile{name, func() (io.ReadCloser, int64, error) {
		return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
	}}
}

func stringInput(name, value string) jobFile {
	return jobFile{name, func() (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader(value)), int64(len(value)), nil
	}}
}

func textInput(owner FileSystem, name FSName, target string) jobFile {
	return jobFile{target, func() (io.ReadCloser, int64, error) {
		value, err := owner.GetString(name)
		if err != nil {
			return nil, 0, err
		}
		return io.NopCloser(strings.NewReader(value)), int64(len(value)), nil
	}}
}

func diskInput(owner FileSystem, name FSName) jobFile {
	return jobFile{string(name), func() (io.ReadCloser, int64, error) {
		file, err := owner.GetFile(name)
		if err != nil {
			return nil, 0, err
		}
		stat, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, 0, err
		}
		return file, stat.Size(), nil
	}}
}

func (j *ReturnJob) inputs(app App) ([]jobFile, error) {
	profile, ok := Profiles.GetById(j.profileId)
	if !ok {
		return nil, errors.New("invalid profile id")
	}
	files, err := profile.GetFiles()
	if err != nil {
		return nil, errors.WithMessage(err, "get profile files")
	}
	files = append(files,
		stringInput("id.txt", j.Id),
		textInput(app, AppSignArgs, "args.txt"),
		textInput(app, AppUserBundleId, "user_bundle_id.txt"),
	)
	if name, err := app.GetString(AppBundleName); err == nil {
		files = append(files, stringInput("bundle_name.txt", name))
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	tweaks, err := app.ReadDir(TweaksDir)
	if os.IsNotExist(err) {
		return files, nil
	}
	if err != nil {
		return nil, err
	}
	files = append([]jobFile{{name: string(TweaksDir)}}, files...)
	for _, tweak := range tweaks {
		files = append(files, diskInput(app, FSName(path.Join(string(TweaksDir), tweak.Name()))))
	}
	return files, nil
}

func (f jobFile) writeTar(w *tar.Writer) error {
	if f.open == nil {
		return w.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeDir, Mode: 0700})
	}
	src, size, err := f.open()
	if err != nil {
		return err
	}
	defer src.Close()
	if err := w.WriteHeader(&tar.Header{Name: f.name, Mode: 0600, Size: size}); err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return err
}

func (j *ReturnJob) writeArchive(writer io.Writer) error {
	app, ok := Apps.Get(j.AppId)
	if !ok {
		return errors.New("invalid app id")
	}
	files, err := j.inputs(app)
	if err != nil {
		return err
	}
	w := tar.NewWriter(writer)
	for _, file := range files {
		if err := file.writeTar(w); err != nil {
			// Keep the archive incomplete so clients detect a partial response.
			_ = w.WriteHeader(&tar.Header{Name: "ERROR", Mode: 0600, Size: 1024})
			return errors.WithMessage(err, "tar package "+file.name)
		}
	}
	return w.Close()
}

func (f jobFile) writeTo(root *os.Root) error {
	if f.open == nil {
		return root.MkdirAll(f.name, 0700)
	}
	src, _, err := f.open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenFile(f.name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// PrepareDirectory stages local inputs, including the IPA that external
// builders fetch separately. The caller owns the private working directory.
func (j *ReturnJob) PrepareDirectory(dir string) (App, error) {
	app, ok := Apps.Get(j.AppId)
	if !ok {
		return nil, errors.New("invalid app id")
	}
	files, err := j.inputs(app)
	if err != nil {
		return nil, err
	}
	ipa := diskInput(app, AppUnsignedFile)
	ipa.name = "unsigned.ipa"
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, file := range append(files, ipa) {
		if err := file.writeTo(root); err != nil {
			return nil, errors.WithMessage(err, "stage "+file.name)
		}
	}
	return app, nil
}
