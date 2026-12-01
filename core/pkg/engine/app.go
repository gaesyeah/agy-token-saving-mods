package engine

import (
	"github.com/local/agy-token-saving-mods/core/pkg/catalog"
	"github.com/local/agy-token-saving-mods/core/pkg/config"
	"github.com/local/agy-token-saving-mods/core/pkg/helper"
	"github.com/local/agy-token-saving-mods/core/pkg/logx"
	"github.com/local/agy-token-saving-mods/core/pkg/paths"
	"github.com/local/agy-token-saving-mods/core/pkg/spend"
	"github.com/local/agy-token-saving-mods/core/pkg/state"
	"github.com/local/agy-token-saving-mods/core/pkg/switches"
	"github.com/local/agy-token-saving-mods/core/pkg/sysutil"
	"github.com/local/agy-token-saving-mods/core/pkg/transcript"
	"github.com/local/agy-token-saving-mods/core/pkg/worker"
)

// CoreApp composes and owns all Core services with explicit dependency injection.
type CoreApp struct {
	Paths      paths.Paths
	Config     *config.Service
	Logger     logx.Logger
	Repo       *state.Repository
	Switches   *switches.Switchboard
	Spend      *spend.Tracker
	Catalog    *catalog.Service
	Transcript *transcript.Reader
	Helper     *helper.Client
	Sys        *sysutil.SystemService
}

func NewCoreApp(p paths.Paths) *CoreApp {
	cfgSvc := config.NewService(p)
	cfg := cfgSvc.Load()
	logger := logx.NewStructuredLogger(p, cfg.Logging.Level, cfg.Logging.MaxBytes, cfg.Logging.KeepBytes)
	repo := state.NewRepository(p)
	sw := switches.NewSwitchboard(p)
	tracker := spend.NewTracker(cfgSvc, repo)
	cat := catalog.NewService(p, cfgSvc)
	tr := transcript.NewReader()
	hp := helper.NewClient(cfgSvc, cat, tracker, logger)
	sys := sysutil.NewSystemService()

	return &CoreApp{
		Paths:      p,
		Config:     cfgSvc,
		Logger:     logger,
		Repo:       repo,
		Switches:   sw,
		Spend:      tracker,
		Catalog:    cat,
		Transcript: tr,
		Helper:     hp,
		Sys:        sys,
	}
}

func (a *CoreApp) NewWorkerManager(pty worker.PTYBridge, modFiles ...string) *worker.Manager {
	return worker.NewManager(worker.Dependencies{
		Paths:      a.Paths,
		Config:     a.Config,
		Logger:     a.Logger,
		Repo:       a.Repo,
		Switches:   a.Switches,
		Spend:      a.Spend,
		Catalog:    a.Catalog,
		Transcript: a.Transcript,
		Helper:     a.Helper,
		Sys:        a.Sys,
		PTY:        pty,
		ModFiles:   modFiles,
	})
}
