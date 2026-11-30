package cli

import (
	"context"
	"log/slog"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/admin"
	"github.com/JoaoVictorVM/comporta/internal/auth"
	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/keys"
	"github.com/JoaoVictorVM/comporta/internal/limits"
	"github.com/JoaoVictorVM/comporta/internal/loopguard"
	"github.com/JoaoVictorVM/comporta/internal/metering"
	"github.com/JoaoVictorVM/comporta/internal/panel"
	"github.com/JoaoVictorVM/comporta/internal/panel/ui"
	"github.com/JoaoVictorVM/comporta/internal/pricing"
	"github.com/JoaoVictorVM/comporta/internal/proxy"
	"github.com/JoaoVictorVM/comporta/internal/responsecache"
	"github.com/JoaoVictorVM/comporta/internal/runtimecontrol"
	"github.com/JoaoVictorVM/comporta/internal/sensitivedata"
	"github.com/JoaoVictorVM/comporta/internal/server"
	"github.com/JoaoVictorVM/comporta/internal/storage/sqlite"
	"github.com/JoaoVictorVM/comporta/internal/telemetry"
	"github.com/JoaoVictorVM/comporta/internal/useridentity"
)

// localOptions are what serve and demo do differently with the same
// single-instance gateway.
type localOptions struct {
	resetHistory bool
	// showToken receives a newly created admin token, before the listeners open.
	showToken func(token string)
	// ready runs once both listeners are bound, before anything is served.
	ready func()
	// openFailure turns a listener failure into the error returned; without it
	// the failure is logged.
	openFailure func(error) error
	// workers adds supervised components that need the local services.
	workers func(localServices) []server.Worker
}

// localServices are the read sides a supervised extra may query.
type localServices struct {
	panel *panel.Service
}

// runLocal composes and runs the single-instance gateway until ctx ends.
func runLocal(ctx context.Context, logger *slog.Logger, manager *config.Manager, catalog *pricing.Catalog,
	configEvents *metering.ConfigEvents, options localOptions) error {
	snapshot := manager.Capture()
	keyManager, err := keys.NewManager(keys.ManagerOptions{Dir: snapshot.DataDir(), Logger: logger})
	if err != nil {
		logger.Error(err.Error())
		return errReported
	}
	// Before the listeners: without a key no request can be pseudonymized, and
	// this failure does not depend on the financial fail mode.
	store, err := sqlite.Prepare(ctx, snapshot.DataDir())
	if err != nil {
		logger.Error(err.Error())
		return errReported
	}
	defer store.Close()
	identity, err := useridentity.Open(ctx, useridentity.Options{
		Dir: snapshot.DataDir(), History: store, ResetHistory: options.resetHistory, Logger: logger,
	})
	if err != nil {
		logger.Error(err.Error())
		return errReported
	}
	if err := store.Initialize(ctx); err != nil {
		return err
	}
	if err := store.Recover(ctx, time.Now()); err != nil {
		return err
	}
	configEvents.Publisher = store
	// The token lock comes after the instance lock, the same order a reset
	// uses, so neither can wait on the other.
	credential, err := admin.OpenCredential(ctx, snapshot.DataDir(), store, options.showToken)
	if err != nil {
		logger.Error(adminStartupMessage(err))
		return errReported
	}
	defer credential.Close()
	accounting := metering.New(store, catalog, logger, func() int64 { return manager.Capture().Storage().RetentionDays })
	// Limits recover after the usage journal and before the listeners, from
	// the checkpoint, the ledger and the reservations a crash left open.
	coordinator := limits.New(limits.Options{Store: store, Logger: logger, Publisher: store})
	if err := coordinator.Recover(ctx, manager.Capture()); err != nil {
		logger.Error("limit state recovery failed; listeners not opened")
		return errReported
	}
	if err := accounting.UseLimits(coordinator, store, manager); err != nil {
		return err
	}
	// Telemetry lives in memory for this process. Its providers are closed on
	// every return path, failures included, within its own deadline.
	observer := telemetry.New(telemetry.Options{Source: manager, Limits: coordinator, Logger: logger})
	defer observer.Close()
	accounting.UseTelemetry(observer)
	eventsWorker := func(ctx context.Context) error { return observer.RunEvents(ctx, &store.Bus) }
	// Alerts read the durable inbox the store fills with every relevant event;
	// the bus only wakes the worker, and delivery never blocks a request.
	alertWorker := newAlerts(store, manager, &store.Bus, logger, observer)
	// Pauses load before the listeners: a paused app never takes a request
	// after a restart, and an unreadable state keeps the service down.
	control := runtimecontrol.New(store)
	if err := control.Load(ctx); err != nil {
		logger.Error("pause state could not be loaded; listeners not opened")
		return errReported
	}
	// One guard serves every handler and the admin deletion. Its state is
	// memory only: a restart reopens every window and cooldown.
	guard := loopguard.New(loopguard.Options{Source: manager, Logger: logger})
	loop := &proxy.LoopStage{Guard: guard, Source: manager, Recorder: accounting}
	// The scanner is stateless and its detectors are built once; each request
	// reads its own policy from the snapshot it captured.
	sensitive := &proxy.SensitiveStage{Scanner: sensitivedata.NewScanner(), Recorder: accounting}
	// One cache serves the proxy, the admin deletion and its own maintenance.
	// It lives in memory only: every start begins empty and nothing of it
	// is ever written to the data directory.
	cache := responsecache.New(responsecache.Options{MaxBytes: manager.Capture().Cache().MaxBytes})
	cacheWorker := func(ctx context.Context) error {
		return cache.Run(ctx, func() responsecache.Settings { return responsecache.FromSnapshot(manager.Capture()) })
	}
	// The panel logs in through the same credential, sessions and guard
	// as the admin API: one login, one failure count per address.
	sessions := admin.NewSessions(nil)
	adminGuard := admin.NewGuard(nil, logger)
	adminService := admin.NewService(admin.ServiceOptions{
		Control: control, Source: manager, Identity: identity, History: store,
		Metering: accounting, Limits: coordinator, Loop: guard, Cache: cache, Usage: store, Logger: logger,
	})
	adminHandler := admin.NewHandler(admin.HandlerOptions{
		Credential: credential, Sessions: sessions, Guard: adminGuard, Logger: logger, Service: adminService,
	})
	live := panel.NewLiveHub(panel.LiveOptions{Bus: &store.Bus, Config: manager, Logger: logger})
	panelService := panel.NewService(panel.Options{
		Store: store, Config: manager, Pause: adminService, Limits: coordinator, Identity: identity, History: store, Logger: logger,
		Alerts: alertReader{store: store, source: manager},
	})
	panelHandler := panel.NewHandler(panel.HandlerOptions{
		Service: panelService,
		Views:   ui.Views{}, Credential: credential, Sessions: sessions, Guard: adminGuard, Live: live, Logger: logger,
	})
	extra := []server.Worker{configEvents.Run, coordinator.Run, guard.Run, cacheWorker, observer.Run, eventsWorker, alertWorker.Run}
	if options.workers != nil {
		extra = append(extra, options.workers(localServices{panel: panelService})...)
	}
	err = runGatewayWith(ctx, logger, manager, gatewayParts{
		keys: keyManager, keysRun: keyManager.Run, guard: auth.NewGuard(nil, logger), identity: identity, accounting: accounting, gate: control,
		loop: loop, sensitive: sensitive, cache: cache, observer: observer, adminAPI: adminHandler, metrics: adminHandler.Metrics(observer),
		panel: panelHandler, live: live, onOpen: options.ready, openFailure: options.openFailure,
		extra: extra,
	})
	if err != nil {
		return err
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = store.Checkpoint(shutdown)
	cancel()
	if closeErr := store.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		logger.Error("usage shutdown incomplete; journal retained for recovery")
		return errReported
	}
	logger.Info("shutdown complete")
	return nil
}
