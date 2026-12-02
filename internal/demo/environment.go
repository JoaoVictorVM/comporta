package demo

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
	"github.com/JoaoVictorVM/comporta/internal/keys"
)

// Worker is a component supervised together with the gateway.
type Worker func(ctx context.Context) error

// Gateway is what the runtime receives to start the real gateway on the
// prepared environment.
type Gateway struct {
	ConfigPath string
	ProxyPort  int
	AdminPort  int
	// Workers returns the fake provider and the simulator, given the read
	// side of the started gateway. Both run under the gateway's supervision.
	Workers func(Probe) []Worker
	// Ready must be called once both listeners are bound, with the admin
	// token created for this run.
	Ready func(token string)
}

// Runtime runs the gateway until ctx ends or a component fails.
type Runtime func(ctx context.Context, gateway Gateway) error

// Options configures a run. Only Stdout and Runtime are required; the other
// fields exist for tests.
type Options struct {
	Stdout  io.Writer
	Runtime Runtime
	// TempRoot is where the private directory is created; empty means the
	// system temporary directory.
	TempRoot  string
	ProxyPort int
	AdminPort int
	Clock     Clock
	Schedule  *Schedule
	// HTTPClient sends the synthetic requests to the proxy.
	HTTPClient *http.Client
	// OnTempDir observes the private directory, for tests of its cleanup.
	OnTempDir func(path string)
	// OnFakeAddr observes the fake provider's address, for tests of its exposure.
	OnFakeAddr func(addr net.Addr)
	// BeforeCleanup sees the private directory after the gateway stopped and
	// before it is removed, for tests that examine what it left behind.
	BeforeCleanup func(path string)
}

const (
	configFile        = "comporta.yaml"
	dataDirName       = "data"
	configDirName     = "config"
	fakeDrainTimeout  = 5 * time.Second
	clientTimeout     = 30 * time.Second
	readHeaderTimeout = 5 * time.Second
)

// Errors of the preparation, each with a fixed message.
var (
	errTempDir   = errors.New("could not start demo: the temporary directory could not be created")
	errFake      = errors.New("could not start demo: the fake provider could not listen on loopback")
	errConfig    = errors.New("could not start demo: the configuration could not be written")
	errKeys      = errors.New("could not start demo: app keys could not be created")
	errCleanup   = errors.New("demo cleanup incomplete: the temporary directory could not be removed")
	errFakeEnded = errors.New("the demo fake provider stopped unexpectedly")
)

// environment owns everything a run creates, so one cleanup removes it.
type environment struct {
	dir      string
	fake     net.Listener
	server   *http.Server
	cancel   context.CancelFunc
	upstream atomic.Int64
	scenario *fakeprovider.Controller
	keys     map[string]string
	once     sync.Once
	inspect  func(string)
}

// Run prepares the environment, hands it to the runtime and removes it when
// the runtime returns, whatever the reason.
func Run(ctx context.Context, options Options) (err error) {
	if options.ProxyPort == 0 {
		options.ProxyPort = DefaultProxyPort
	}
	if options.AdminPort == 0 {
		options.AdminPort = DefaultAdminPort
	}
	if options.Clock == nil {
		options.Clock = RealClock()
	}
	schedule := DefaultSchedule()
	if options.Schedule != nil {
		schedule = *options.Schedule
	}
	env, err := prepare(ctx, options)
	if env != nil {
		defer func() {
			if cleanupErr := env.cleanup(); cleanupErr != nil && err == nil {
				err = cleanupErr
			}
		}()
	}
	if err != nil {
		return err
	}
	client := options.HTTPClient
	if client == nil {
		client = loopbackClient()
	}
	output := NewOutput(options.Stdout)
	gateway := Gateway{
		ConfigPath: env.configPath(),
		ProxyPort:  options.ProxyPort,
		AdminPort:  options.AdminPort,
		Ready:      func(token string) { output.Ready(options.AdminPort, token) },
		Workers: func(probe Probe) []Worker {
			simulator := &Simulator{
				Client:    NewClient("http://127.0.0.1:"+strconv.Itoa(options.ProxyPort), client, env.keys),
				Probe:     probe,
				Clock:     options.Clock,
				Schedule:  schedule,
				Scenarios: env.scenario,
				Upstream:  env.upstream.Load,
				Output:    output,
			}
			return []Worker{env.serveFake, simulatorWorker(ctx, simulator)}
		},
	}
	return options.Runtime(ctx, gateway)
}

// prepare creates the private directory, the fake provider listener, the
// configuration and the app keys. A partial preparation is still returned,
// so its cleanup runs.
func prepare(ctx context.Context, options Options) (*environment, error) {
	dir, err := os.MkdirTemp(options.TempRoot, "comporta-demo-")
	if err != nil {
		return nil, errTempDir
	}
	env := &environment{dir: dir, scenario: fakeprovider.NewController(), keys: map[string]string{}, inspect: options.BeforeCleanup}
	if options.OnTempDir != nil {
		options.OnTempDir(dir)
	}
	var listen net.ListenConfig
	env.fake, err = listen.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return env, errFake
	}
	if options.OnFakeAddr != nil {
		options.OnFakeAddr(env.fake.Addr())
	}
	operations, cancel := context.WithCancel(context.Background())
	env.cancel = cancel
	env.server = &http.Server{
		Handler: fakeprovider.New(fakeprovider.Options{
			ByModel:   map[string]fakeprovider.Scenario{ModelAgent: fakeprovider.ScenarioAgentLoop},
			Dynamic:   env.scenario,
			OnRequest: func(fakeprovider.Request) { env.upstream.Add(1) },
		}),
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return operations },
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	dataDir := env.dataDir()
	store := keys.NewStore(dataDir)
	for _, app := range Apps() {
		created, err := store.Create(ctx, app)
		if err != nil {
			return env, errKeys
		}
		env.keys[app] = created.Key.Reveal()
	}
	// The configuration cannot live in the data directory, where any unknown
	// file counts as usage history. Its own directory is created private, so
	// the file inherits that ACL whatever the temporary root allows.
	if err := keys.EnsurePrivateDir(filepath.Dir(env.configPath())); err != nil {
		return env, errConfig
	}
	text := Config(ConfigInput{
		DataDir:   dataDir,
		FakePort:  env.fake.Addr().(*net.TCPAddr).Port,
		ProxyPort: options.ProxyPort,
		AdminPort: options.AdminPort,
	})
	if err := os.WriteFile(env.configPath(), []byte(text), 0o600); err != nil {
		return env, errConfig
	}
	return env, nil
}

func (e *environment) dataDir() string    { return filepath.Join(e.dir, dataDirName) }
func (e *environment) configPath() string { return filepath.Join(e.dir, configDirName, configFile) }

// serveFake runs the fake provider under the gateway's supervision. Its
// context ends only after the gateway drained, so no request loses it.
func (e *environment) serveFake(ctx context.Context) error {
	served := make(chan error, 1)
	go func() { served <- e.server.Serve(e.fake) }()
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			return errFakeEnded
		}
		return nil
	case <-ctx.Done():
	}
	e.stopFake()
	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (e *environment) stopFake() {
	e.cancel()
	drain, cancel := context.WithTimeout(context.Background(), fakeDrainTimeout)
	defer cancel()
	if err := e.server.Shutdown(drain); err != nil {
		_ = e.server.Close()
	}
}

// cleanup closes the fake provider and removes the directory with the
// configuration, the database and every credential. It runs once; later calls
// return nil.
func (e *environment) cleanup() error {
	var err error
	e.once.Do(func() {
		if e.server != nil {
			e.stopFake()
		}
		if e.fake != nil {
			_ = e.fake.Close()
		}
		clear(e.keys)
		if e.inspect != nil {
			e.inspect(e.dir)
		}
		if removeErr := removeAll(e.dir); removeErr != nil {
			err = errCleanup
		}
	})
	return err
}

// removeAll retries briefly: on Windows a file closed a moment ago can stay
// locked by the system while its handle is released.
func removeAll(dir string) error {
	var err error
	for range 20 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// simulatorWorker runs the script, then keeps the gateway up until the
// command ends. A failure of the script stops the whole demo; an interruption
// by the visitor does not count as one.
func simulatorWorker(command context.Context, simulator *Simulator) Worker {
	return func(ctx context.Context) error {
		run, cancel := context.WithCancel(command)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		// A worker that returns before its context ends counts as a failure, so
		// an interrupted script still waits for the gateway's own shutdown.
		if err := simulator.Run(run); err != nil && command.Err() == nil && ctx.Err() == nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
}

// loopbackClient never uses a proxy from the environment: the simulator only
// talks to the local listener.
func loopbackClient() *http.Client {
	return &http.Client{
		Timeout:   clientTimeout,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxConnsPerHost: MaxInFlight},
	}
}
