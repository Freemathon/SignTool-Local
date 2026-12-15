package signing

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	dirCopy "github.com/otiai10/copy"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/builders"
	"LocalSignTools/src/storage"
	"LocalSignTools/src/util"
)

func enqueue(app storage.App) error {
	profileID, err := app.GetString(storage.AppProfileId)
	if err != nil {
		return errors.WithMessage(err, "get profile id")
	}
	storage.Jobs.MakeSignJob(app.GetId(), profileID)
	return nil
}

// Start queues a web request for the selected builder.
func Start(app storage.App, builder builders.Builder) error {
	if err := enqueue(app); err != nil {
		return err
	}
	return errors.WithMessage(builder.Trigger(), "trigger builder")
}

// ProcessIntegratedJob runs synchronously. Web workers pass nil for cliInput.
func ProcessIntegratedJob(integrated *builders.Integrated, cliInput *os.File) error {
	job, err := storage.Jobs.ClaimLastJob()
	if err != nil {
		if cliInput == nil && errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		return errors.WithMessage(err, "take signing job")
	}
	defer storage.Jobs.DeleteById(job.Id)
	logID := fmt.Sprintf("integrated-%d", time.Now().UnixNano())
	logger := log.With().Str("job_id", logID).Str("app_id", job.AppId).Logger()
	logger.Info().Msg("running integrated sign job")
	parent := context.Background()
	if cliInput != nil {
		var stop context.CancelFunc
		parent, stop = signal.NotifyContext(parent, syscall.SIGTERM)
		defer stop()
	}
	ctx, cancel := context.WithTimeout(parent, integrated.GetJobTimeout())
	defer cancel()

	if err := runJob(ctx, integrated, job, cliInput); err != nil {
		logger.Error().Err(err).Msg("integrated sign job failed")
		return err
	}
	logger.Info().Msg("integrated sign job completed")
	return nil
}

func runJob(ctx context.Context, integrated *builders.Integrated, job *storage.ReturnJob, cliInput *os.File) error {
	tempDir, err := os.MkdirTemp("", "ios-signer-integrated-")
	if err != nil {
		return errors.WithMessage(err, "make temp dir")
	}
	defer os.RemoveAll(tempDir)

	workDir, err := filepath.Abs(tempDir)
	if err != nil {
		return errors.WithMessage(err, "get work dir absolute path")
	}

	// Copy sign files
	if err := dirCopy.Copy(integrated.GetSignFilesDir(), workDir); err != nil {
		return errors.WithMessage(err, "copy sign files")
	}

	app, err := job.PrepareDirectory(workDir)
	if err != nil {
		return errors.WithMessage(err, "prepare signing inputs")
	}
	if err := runSigner(ctx, workDir, integrated.GetEntrypoint(), job.Codes(), cliInput); err != nil {
		return err
	}
	return saveResult(app, workDir)
}

func saveResult(app storage.App, workDir string) error {
	signedFile, err := os.Open(filepath.Join(workDir, "signed.ipa"))
	if err != nil {
		return errors.WithMessage(err, "signed app not found")
	}
	defer signedFile.Close()
	if err := app.SetFile(storage.AppSignedFile, signedFile); err != nil {
		return errors.WithMessage(err, "set signed file")
	}
	if data, err := os.ReadFile(filepath.Join(workDir, "bundle_id.txt")); err == nil {
		if err := app.SetString(storage.AppBundleId, util.TrimWhitespace(string(data))); err != nil {
			log.Warn().Err(err).Msg("set bundle id")
		}
	}
	return nil
}

// Web jobs receive a private pipe. The CLI supplies its own input. Only the
// signer inherits descriptor 3, so other subprocesses cannot consume a code.
func runSigner(ctx context.Context, dir, entry string, codes <-chan string, cliInput *os.File) error {
	cmd := exec.CommandContext(ctx, filepath.Join(dir, entry))
	cmd.Dir = dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SECRET_KEY=") && !strings.HasPrefix(v, "SECRET_URL=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "PYTHONUNBUFFERED=1", "INTEGRATED_BUILDER=1")
	if cliInput != nil {
		cmd.ExtraFiles = []*os.File{cliInput}
		cmd.Env = append(cmd.Env, "SIGNTOOLS_INPUT=cli")
	} else {
		reader, writer, err := os.Pipe()
		if err != nil {
			return err
		}
		defer reader.Close()
		defer writer.Close()
		done := make(chan struct{})
		defer close(done)
		cmd.ExtraFiles = []*os.File{reader}
		cmd.Env = append(cmd.Env, "SIGNTOOLS_INPUT=web")
		go func() {
			select {
			case code := <-codes:
				_, _ = io.WriteString(writer, code+"\n")
			case <-done:
			}
		}()
	}
	// Use the OS streams directly without shared buffers or line length limits.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	// Give the signer time to stop fastlane and restore the keychain search list.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return errors.WithMessage(ctx.Err(), "signing job")
	}
	return errors.WithMessage(err, "sign script")
}
