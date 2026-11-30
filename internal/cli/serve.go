package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/JoaoVictorVM/comporta/internal/admin"
	"github.com/JoaoVictorVM/comporta/internal/auth"
	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/metering"
	"github.com/JoaoVictorVM/comporta/internal/panel"
	"github.com/JoaoVictorVM/comporta/internal/pricing"
	"github.com/JoaoVictorVM/comporta/internal/proxy"
	"github.com/JoaoVictorVM/comporta/internal/responsecache"
	"github.com/JoaoVictorVM/comporta/internal/server"
	"github.com/JoaoVictorVM/comporta/internal/telemetry"
	"github.com/JoaoVictorVM/comporta/internal/useridentity"
)

func newServeCommand(out streams) *cobra.Command {
	var resetHistory bool
	command := &cobra.Command{
		Use:   "serve",
		Short: "Run the gateway: the proxy and admin listeners, until interrupted",
		Long: "Load the configuration and app keys, open the proxy and admin listeners and apply " +
			"saved changes without a restart. Create a key first with \"comporta keys create <app>\".",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			path, err := command.Flags().GetString("config")
			if err != nil {
				return err
			}
			logger := slog.New(slog.NewJSONHandler(out.stderr, nil))
			catalog, err := pricing.Embedded()
			if err != nil {
				return err
			}
			configEvents := &metering.ConfigEvents{Logger: logger}
			manager, err := config.NewManager(config.ManagerOptions{Path: path, Logger: logger, Options: config.Options{Catalog: catalog}, Sink: configEvents})
			if err != nil {
				logStartupFailure(logger, err)
				return errReported
			}
			snapshot := manager.Capture()
			if snapshot.Deployment().Distributed() {
				return serveDistributed(command.Context(), out, logger, manager, catalog, configEvents)
			}
			return runLocal(command.Context(), logger, manager, catalog, configEvents, localOptions{
				resetHistory: resetHistory,
				showToken: func(token string) {
					_, _ = fmt.Fprintf(out.stdout, "Admin token (shown only once; store it now): %s\n", token)
				},
			})
		},
	}
	command.Flags().BoolVar(&resetHistory, "reset-user-history", false,
		"Recover from a lost hmac.key by unlinking user history while preserving app totals; never replaces an existing key")
	return command
}

// gatewayParts are the components a gateway runs with, whatever the
// deployment mode provides them from.
type gatewayParts struct {
	keys        auth.KeySource
	keysRun     server.Worker
	guard       auth.Limiter
	identity    *useridentity.Service
	accounting  *metering.Service
	gate        proxy.Gate
	loop        *proxy.LoopStage
	sensitive   *proxy.SensitiveStage
	cache       *responsecache.Cache
	observer    *telemetry.Service
	adminAPI    http.Handler
	metrics     http.Handler
	ready       func() bool
	panel       *panel.Handler
	live        *panel.LiveHub
	onDrain     func()
	drainNotice time.Duration
	extra       []server.Worker
	// onOpen runs once both listeners are bound, before anything is served.
	onOpen func()
	// openFailure replaces the logged listener failure with a returned error.
	openFailure func(error) error
}

func runGatewayWith(ctx context.Context, logger *slog.Logger, manager *config.Manager, p gatewayParts) error {
	authHTTP := auth.NewHTTP(p.keys, auth.NewAuthenticator(p.keys, nil), p.guard)
	handler := proxy.NewHandler(proxy.Options{Auth: authHTTP, Identity: p.identity, Logger: logger, Accounting: p.accounting, Gate: p.gate, Loop: p.loop, Sensitive: p.sensitive, Source: manager, Cache: p.cache, Telemetry: p.observer})
	defer handler.Close()
	defer p.cache.Close()
	var surface server.PanelSurface
	workers := append([]server.Worker{manager.Run, p.keysRun, p.accounting.Run}, p.extra...)
	onDrain := p.onDrain
	if p.panel != nil {
		surface = p.panel
	}
	if p.live != nil {
		workers = append(workers, p.live.Run)
		// Open live streams never end on their own; a drain closes them first so
		// it never waits on a browser.
		drain := onDrain
		onDrain = func() {
			p.live.Shutdown()
			if drain != nil {
				drain()
			}
		}
	}
	gateway, err := server.Open(ctx, server.Options{
		Source:      manager,
		Proxy:       server.ProxySurface(manager, handler),
		Admin:       server.AdminSurfacePanel(manager, p.adminAPI, p.metrics, p.ready, surface),
		Workers:     workers,
		Logger:      logger,
		OnDrain:     onDrain,
		DrainNotice: p.drainNotice,
	})
	if err != nil {
		if p.openFailure != nil {
			return p.openFailure(err)
		}
		logger.Error(err.Error())
		return errReported
	}
	if p.onOpen != nil {
		p.onOpen()
	}
	snapshot := manager.Capture()
	logger.Info("configuration active",
		"generation", snapshot.Generation(), "apps", len(snapshot.AppNames()), "providers", len(snapshot.ProviderNames()))
	if err := gateway.Run(ctx); err != nil {
		logger.Error(err.Error())
		return errReported
	}
	return nil
}

// adminStartupMessage keeps the operator instructions of credential failures and
// hides everything else behind a fixed message.
func adminStartupMessage(err error) string {
	switch {
	case errors.Is(err, admin.ErrTokenMissing), errors.Is(err, admin.ErrTokenInvalid), errors.Is(err, admin.ErrTokenInUse):
		return err.Error()
	}
	return "admin credential unavailable; listeners not opened"
}

func logStartupFailure(logger *slog.Logger, err error) {
	var failure *config.Error
	if !errors.As(err, &failure) {
		logger.Error("configuration could not be loaded")
		return
	}
	for _, diagnostic := range failure.Diagnostics {
		logger.Error(diagnostic.String(), "code", diagnostic.Code)
	}
}
