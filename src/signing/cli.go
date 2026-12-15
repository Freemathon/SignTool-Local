package signing

import (
	"io"
	"os"
	"path/filepath"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/builders"
	"LocalSignTools/src/config"
	"LocalSignTools/src/storage"
)

// CLISigningOptions contains options for CLI mode signing
type CLISigningOptions struct {
	IPAFile      string
	ProfileName  string
	OutputPath   string
	SignArgs     string
	UserBundleID string
	BuilderID    string
}

// RunCLISigning runs synchronously after main has loaded configuration and storage.
func RunCLISigning(opts CLISigningOptions) error {
	// Get profile
	profile, ok := storage.Profiles.GetById(opts.ProfileName)
	if !ok {
		return errors.Errorf("profile not found: %s", opts.ProfileName)
	}

	// Get builder
	if opts.BuilderID == "" {
		// Use the first available builder (usually "Integrated")
		for id := range config.Current.Builder {
			opts.BuilderID = id
			break
		}
	}
	builder, ok := config.Current.Builder[opts.BuilderID]
	if !ok {
		return errors.Errorf("builder not found: %s", opts.BuilderID)
	}

	// Open IPA file
	ipaFile, err := os.Open(opts.IPAFile)
	if err != nil {
		return errors.WithMessage(err, "open IPA file")
	}
	defer ipaFile.Close()

	// Get file name from path
	fileName := filepath.Base(opts.IPAFile)

	// Create app in storage
	app, err := storage.Apps.New(
		ipaFile,
		fileName,
		profile,
		opts.SignArgs,
		opts.UserBundleID,
		opts.BuilderID,
		map[string]io.Reader{}, // No tweaks in CLI mode for now
	)
	if err != nil {
		return errors.WithMessage(err, "create app")
	}

	log.Info().
		Str("app_id", app.GetId()).
		Str("profile", opts.ProfileName).
		Str("ipa", opts.IPAFile).
		Msg("starting CLI signing")

	// Perform synchronous signing
	if err := performSynchronousSigning(app, builder); err != nil {
		return errors.WithMessage(err, "signing failed")
	}

	// Check if signed file exists
	signed, err := app.IsSigned()
	if err != nil {
		return errors.WithMessage(err, "check signed status")
	}
	if !signed {
		return errors.New("signing completed but signed file not found")
	}

	// Copy signed file to output path
	signedFile, err := app.GetFile(storage.AppSignedFile)
	if err != nil {
		return errors.WithMessage(err, "get signed file")
	}
	defer signedFile.Close()

	outputFile, err := os.Create(opts.OutputPath)
	if err != nil {
		return errors.WithMessage(err, "create output file")
	}
	defer outputFile.Close()

	if _, err := io.Copy(outputFile, signedFile); err != nil {
		return errors.WithMessage(err, "copy signed file to output")
	}

	log.Info().
		Str("app_id", app.GetId()).
		Str("output", opts.OutputPath).
		Msg("CLI signing completed successfully")

	return nil
}

// Headless runs own one job and must wait for the signer and its cleanup to exit.
func performSynchronousSigning(app storage.App, builder builders.Builder) error {
	integrated, ok := builder.(*builders.Integrated)
	if !ok {
		return errors.New("only integrated builder is supported in CLI mode")
	}
	if err := enqueue(app); err != nil {
		return err
	}
	return ProcessIntegratedJob(integrated, os.Stdin)
}
