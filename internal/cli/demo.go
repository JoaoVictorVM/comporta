package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/demo"
	"github.com/JoaoVictorVM/comporta/internal/metering"
	"github.com/JoaoVictorVM/comporta/internal/panel"
	"github.com/JoaoVictorVM/comporta/internal/pricing"
	"github.com/JoaoVictorVM/comporta/internal/server"
)

var errDemoConfig = errors.New("demo always uses a temporary configuration; run it without --config")

func newDemoCommand(out streams) *cobra.Command {
	return newDemoCommandWith(out, demo.Options{})
}

// RunDemo runs the demo command with test options: other ports, a shorter
// schedule or hooks that examine the environment. It returns the exit code.
func RunDemo(ctx context.Context, stdout, stderr io.Writer, options demo.Options) int {
	command := newDemoCommandWith(streams{stdout: stdout, stderr: stderr}, options)
	command.Flags().String("config", defaultConfigPath, "")
	command.SilenceErrors, command.SilenceUsage = true, true
	command.SetArgs(nil)
	if err := command.ExecuteContext(ctx); err != nil {
		if !errors.Is(err, errReported) {
			_, _ = fmt.Fprintln(stderr, "error:", err)
		}
		return 1
	}
	return 0
}

// newDemoCommandWith lets tests replace ports, clock and schedule; the public
// command has no flags of its own.
func newDemoCommandWith(out streams, base demo.Options) *cobra.Command {
	return &cobra.Command{
		Use:   "demo",
		Short: "Run a self-contained demo: gateway, panel, fake provider and two minutes of simulated traffic",
		Long: "Start the gateway and the panel on 127.0.0.1:8080 and 127.0.0.1:8081 with a temporary " +
			"configuration, three apps and 40 simulated users, answered by the built-in fake provider. " +
			"No provider key and no external network are used. Everything is removed on Ctrl+C.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if command.Flags().Changed("config") {
				return errDemoConfig
			}
			options := base
			options.Stdout = out.stdout
			// Info logs would interleave a line per component with the script;
			// warnings and errors still reach stderr.
			logger := slog.New(slog.NewJSONHandler(out.stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
			options.Runtime = func(ctx context.Context, gateway demo.Gateway) error {
				return runDemoGateway(ctx, logger, gateway)
			}
			return demo.Run(command.Context(), options)
		},
	}
}

func runDemoGateway(ctx context.Context, logger *slog.Logger, gateway demo.Gateway) error {
	catalog, err := pricing.Embedded()
	if err != nil {
		return err
	}
	configEvents := &metering.ConfigEvents{Logger: logger}
	manager, err := config.NewManager(config.ManagerOptions{Path: gateway.ConfigPath, Logger: logger, Options: config.Options{Catalog: catalog}, Sink: configEvents})
	if err != nil {
		logStartupFailure(logger, err)
		return errReported
	}
	var token string
	return runLocal(ctx, logger, manager, catalog, configEvents, localOptions{
		showToken: func(created string) { token = created },
		ready: func() {
			gateway.Ready(token)
			token = ""
		},
		openFailure: func(err error) error {
			switch {
			case errors.Is(err, server.ErrProxyListen):
				return fmt.Errorf("could not start demo: proxy port %d is already in use", gateway.ProxyPort)
			case errors.Is(err, server.ErrAdminListen):
				return fmt.Errorf("could not start demo: admin port %d is already in use", gateway.AdminPort)
			}
			return errors.New("could not start demo: the listeners could not be opened")
		},
		workers: func(services localServices) []server.Worker {
			var workers []server.Worker
			for _, worker := range gateway.Workers(panelProbe{services.panel}) {
				workers = append(workers, server.Worker(worker))
			}
			return workers
		},
	})
}

// panelProbe answers the simulator through the panel's own queries, so a
// milestone means the panel can show it.
type panelProbe struct {
	service *panel.Service
}

var errProbeInvalid = errors.New("demo probe query rejected")

func (p panelProbe) Count(ctx context.Context, q demo.Query) (int, error) {
	if q.Event != "" {
		list, err := p.service.Events(ctx, panel.EventQuery{App: q.App, Type: q.Event})
		if err != nil {
			return 0, err
		}
		if list.Invalid {
			return 0, errProbeInvalid
		}
		return len(list.Rows), nil
	}
	list, err := p.service.Requests(ctx, panel.RequestQuery{App: q.App, Outcome: q.Outcome})
	if err != nil {
		return 0, err
	}
	if list.Invalid {
		return 0, errProbeInvalid
	}
	return len(list.Rows), nil
}
