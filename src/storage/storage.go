package storage

import (
	"io"
	"os"
	"path/filepath"

	"github.com/rs/zerolog/log"

	"LocalSignTools/src/config"
)

var (
	appsPath     string
	profilesPath string
	uploadsPath  string
	tweaksPath   string
)

type ReadonlyFile interface {
	io.ReadSeekCloser
	io.ReaderAt
	Stat() (os.FileInfo, error)
}

var Apps = newAppResolver()
var Profiles = newProfileResolver()
var Jobs = newJobResolver()
var Uploads = newUploadResolver()
var Tweaks = newTweakResolver()

var Changes = newBroker()

func Load() {
	appsPath = filepath.Join(config.Current.SaveDir, "apps")
	profilesPath = filepath.Join(config.Current.SaveDir, "profiles")
	uploadsPath = filepath.Join(config.Current.SaveDir, "uploads")
	tweaksPath = filepath.Join(config.Current.SaveDir, "tweaks")
	requiredPaths := []string{appsPath, profilesPath, uploadsPath, tweaksPath}
	for _, path := range requiredPaths {
		if err := os.MkdirAll(path, os.ModePerm); err != nil {
			log.Fatal().Err(err).Msg("mkdir required path")
		}
	}
	if err := Apps.refresh(); err != nil {
		log.Fatal().Err(err).Msg("refresh apps")
	}
	if err := Profiles.refresh(); err != nil {
		log.Fatal().Err(err).Msg("refresh profiles")
	}
	if err := Uploads.refresh(); err != nil {
		log.Fatal().Err(err).Msg("refresh uploads")
	}
	if err := Tweaks.refresh(); err != nil {
		log.Fatal().Err(err).Msg("refresh tweaks")
	}
}
