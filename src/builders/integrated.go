package builders

import (
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"sync"
	"sync/atomic"
	"time"
)

type IntegratedData struct {
	Enable        bool   `yaml:"enable"`
	SignFilesDir  string `yaml:"sign_files_dir"`
	Entrypoint    string `yaml:"entrypoint"`
	JobTimeoutMin uint64 `yaml:"job_timeout_mins"`
}

type Integrated struct {
	*IntegratedData
	active      atomic.Bool
	jobChan     chan struct{}
	jobTimeout  time.Duration
	initialized sync.Once
}

func MakeIntegrated(data *IntegratedData) *Integrated {
	integrated := &Integrated{
		IntegratedData: data,
		jobChan:        make(chan struct{}, 1000),
		jobTimeout:     time.Duration(data.JobTimeoutMin) * time.Minute,
	}
	if integrated.jobTimeout == 0 {
		integrated.jobTimeout = 15 * time.Minute
	}
	if integrated.Entrypoint == "" {
		integrated.Entrypoint = "sign.py"
	}

	return integrated
}

// Process exactly one job at a time. Do not dequeue the next trigger while busy.
func (i *Integrated) SetProcessJobFn(fn func() error) {
	i.initialized.Do(func() {
		go func() {
			for range i.jobChan {
				i.active.Store(true)
				err := fn()
				i.active.Store(false)
				if err != nil {
					log.Error().Err(err).Msg("integrated builder job failed")
				}
			}
		}()
	})
}

func (i *Integrated) Trigger() error {
	select {
	case i.jobChan <- struct{}{}:
		return nil
	default:
		return errors.New("job queue full")
	}
}

type Status struct {
	Type    string `json:"type"`
	Pending int    `json:"pending_jobs"`
	Active  int    `json:"active_jobs"`
}

func (i *Integrated) Status() Status {
	status := Status{Type: "integrated", Pending: len(i.jobChan)}
	if i.active.Load() {
		status.Active = 1
	}
	return status
}

// GetSignFilesDir returns the sign files directory
func (i *Integrated) GetSignFilesDir() string {
	return i.SignFilesDir
}

// GetEntrypoint returns the entrypoint script name
func (i *Integrated) GetEntrypoint() string {
	return i.Entrypoint
}

// GetJobTimeout returns the job timeout duration
func (i *Integrated) GetJobTimeout() time.Duration {
	return i.jobTimeout
}
