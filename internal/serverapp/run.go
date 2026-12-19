package serverapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/emicklei/go-restful/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/nipalab/nipa/internal/config"
	"github.com/nipalab/nipa/internal/grpc/pb"
	grpcserver "github.com/nipalab/nipa/internal/grpc/server"
	"github.com/nipalab/nipa/internal/http/api"
	"github.com/nipalab/nipa/internal/maintenance"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/ratelimit"
	"github.com/nipalab/nipa/internal/version"
	webui "github.com/nipalab/nipa/web/server"
)

const (
	defaultShutdownTimeout = 15 * time.Second
)

// Dispatcher is the background worker the server starts and drains around its
// lifecycle (the webhook delivery dispatcher).
type Dispatcher interface {
	Start()
	Stop(ctx context.Context) error
}

// Option tunes optional Run behavior.
type Option func(*runOptions)

type runOptions struct {
	readiness    func(context.Context) error
	metrics      *obs.Metrics
	tracing      *obs.Tracing
	logs         *obs.Logs
	metricsPush  *obs.MetricsPush
	rateLimit    *api.RateLimit
	proxies      []netip.Prefix
	routes       []func(*restful.WebService)
	publicRoutes []func(*restful.WebService)
	webServices  []*restful.WebService
	marketing    http.Handler
	maintenance  *maintenance.Service
	maintPoller  *maintenance.Poller
}

// WithReadiness configures the check behind /readyz (typically a database
// ping). Without one, /readyz is always ready.
func WithReadiness(check func(context.Context) error) Option {
	return func(o *runOptions) {
		o.readiness = check
	}
}

// WithMetrics enables the /metrics endpoint and instruments HTTP and gRPC
// traffic with it.
func WithMetrics(metrics *obs.Metrics) Option {
	return func(o *runOptions) {
		o.metrics = metrics
	}
}

// WithTracing instruments gRPC and HTTP traffic with distributed traces. A
// disabled handle (or none) leaves the server on the no-op provider.
func WithTracing(tracing *obs.Tracing) Option {
	return func(o *runOptions) {
		o.tracing = tracing
	}
}

// WithLogs flushes the OTLP log exporter on shutdown. A disabled handle (or
// none) is a no-op.
func WithLogs(logs *obs.Logs) Option {
	return func(o *runOptions) {
		o.logs = logs
	}
}

// WithMetricsPush flushes the OTLP metrics exporter on shutdown. A disabled
// handle (or none) is a no-op.
func WithMetricsPush(metricsPush *obs.MetricsPush) Option {
	return func(o *runOptions) {
		o.metricsPush = metricsPush
	}
}

// WithRateLimit throttles HTTP and gRPC traffic. Run closes the limiter's
// store on shutdown. A nil limiter disables throttling; the trusted proxies
// still resolve the client IP recorded in the audit log.
func WithRateLimit(limiter *ratelimit.Limiter, proxies []netip.Prefix) Option {
	return func(o *runOptions) {
		o.proxies = proxies
		if limiter != nil {
			o.rateLimit = &api.RateLimit{Limiter: limiter, Proxies: proxies}
		}
	}
}

// WithRoutes registers extra routes on the authenticated /api/v1 WebService,
// e.g. the enterprise storage quota API. go-restful rejects a second
// WebService with the same root path, so extensions share the main one.
func WithRoutes(register func(*restful.WebService)) Option {
	return func(o *runOptions) {
		o.routes = append(o.routes, register)
	}
}

// WithPublicRoutes registers extra routes on the unauthenticated
// /api/v1/auth WebService, e.g. the SaaS registration and OAuth flows. Routes
// registered here are reachable without a bearer token.
func WithPublicRoutes(register func(*restful.WebService)) Option {
	return func(o *runOptions) {
		o.publicRoutes = append(o.publicRoutes, register)
	}
}

// WithWebService serves an extra WebService under its own /api root, outside
// the bearer filter, e.g. a billing provider webhook verified by signature.
func WithWebService(ws *restful.WebService) Option {
	return func(o *runOptions) {
		o.webServices = append(o.webServices, ws)
	}
}

// WithMarketingUI serves an embedded marketing site at / and /web on the SaaS
// deployment. Without it / falls through to the SPA (the auth redirect).
func WithMarketingUI(handler http.Handler) Option {
	return func(o *runOptions) {
		o.marketing = handler
	}
}

// WithMaintenance enforces the maintenance windows of svc on gRPC and REST,
// loads them once before serving and keeps them fresh with the poller, which
// runs as a dispatcher. svc must be the service the usecases were built with
// (UsecaseDeps.Maintenance).
func WithMaintenance(svc *maintenance.Service, poller *maintenance.Poller) Option {
	return func(o *runOptions) {
		o.maintenance = svc
		o.maintPoller = poller
	}
}

// Run serves the REST API, the gRPC service and the embedded web UI on the
// configured address until the process is signalled to shut down. Background
// dispatchers are started before the listener and drained on shutdown.
func Run(cfg *config.Config, reg *Registry, dispatchers []Dispatcher, opts ...Option) error {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	return run(cfg, reg, dispatchers, c, opts...)
}

// run is Run with an injectable signal source. It does not return until the
// graceful shutdown finished: Serve returns as soon as Shutdown closes the
// listener, so the process must not exit before the in-flight requests
// drained.
func run(cfg *config.Config, reg *Registry, dispatchers []Dispatcher, signals <-chan os.Signal, opts ...Option) error {
	var ro runOptions
	for _, opt := range opts {
		opt(&ro)
	}

	address := fmt.Sprintf("%s:%d", cfg.ServerAddress, cfg.ServerPort)
	metricsAddress, err := cfg.MetricsListenAddress()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	var metricsLn net.Listener
	if metricsAddress != "" {
		if metricsLn, err = net.Listen("tcp", metricsAddress); err != nil {
			_ = ln.Close()
			return fmt.Errorf("metrics listener: %w", err)
		}
	}
	origins, err := cfg.CORSAllowedOrigins()
	if err != nil {
		slog.Error("cross-origin access disabled", "error", err)
	}

	apiOpts := []api.Option{api.WithMetrics(ro.metrics), api.WithRateLimit(ro.rateLimit), api.WithTrustedProxies(ro.proxies), api.WithAllowedOrigins(origins), api.WithMaintenance(ro.maintenance)}
	for _, register := range ro.routes {
		apiOpts = append(apiOpts, api.WithRoutes(register))
	}
	for _, register := range ro.publicRoutes {
		apiOpts = append(apiOpts, api.WithPublicRoutes(register))
	}
	for _, ws := range ro.webServices {
		apiOpts = append(apiOpts, api.WithWebService(ws))
	}
	apiApp := api.NewAPI(reg, apiOpts...)
	container := apiApp.SetupRoute()
	if ro.maintPoller != nil {
		loadMaintenance(ro.maintenance, ro.maintPoller)
	}
	PauseWhileFrozen(ro.maintenance, dispatchers...)
	if ro.maintPoller != nil {
		dispatchers = append(dispatchers, ro.maintPoller)
	}
	for _, dispatcher := range dispatchers {
		if dispatcher != nil {
			dispatcher.Start()
		}
	}

	shutdownTimeout := defaultShutdownTimeout
	if cfg.ShutdownTimeoutSeconds > 0 {
		shutdownTimeout = time.Duration(cfg.ShutdownTimeoutSeconds) * time.Second
	}

	grpcInterceptor := grpcserver.NewInterceptor(reg.Auth()).WithServiceTokens(reg.ServiceToken()).WithTrustedProxies(ro.proxies)

	unaryInterceptors := []grpc.UnaryServerInterceptor{grpcserver.MetricsUnary(ro.metrics), grpcInterceptor.JWTUnary()}
	streamInterceptors := []grpc.StreamServerInterceptor{grpcserver.MetricsStream(ro.metrics), grpcInterceptor.JWTStream()}
	if ro.maintenance != nil {
		grpcMaintenance := grpcserver.NewMaintenance(ro.maintenance, ro.metrics)
		unaryInterceptors = append(unaryInterceptors, grpcMaintenance.Unary())
		streamInterceptors = append(streamInterceptors, grpcMaintenance.Stream())
	}
	if ro.rateLimit != nil {
		grpcLimiter := grpcserver.NewRateLimiter(ro.rateLimit.Limiter, ro.rateLimit.Proxies)
		unaryInterceptors = append(unaryInterceptors, grpcLimiter.Unary())
		streamInterceptors = append(streamInterceptors, grpcLimiter.Stream())
	}

	grpcRegistrar := grpc.NewServer(
		ro.tracing.GRPCServerOption(),
		grpc.ChainUnaryInterceptor(unaryInterceptors...),
		grpc.ChainStreamInterceptor(streamInterceptors...),
	)
	nipaServer := grpcserver.New(reg)
	pb.RegisterNipaServiceServer(grpcRegistrar, nipaServer)
	grpcHealth := health.NewServer()
	healthpb.RegisterHealthServer(grpcRegistrar, grpcHealth)
	grpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)

	webUI := webui.Handler()
	uiHandler := newUIHandler(webUI, ro.marketing)

	healthHandler := obs.HealthHandler()
	draining := &atomic.Bool{}
	readyHandler := readinessHandler(draining, ro.readiness)
	versionHandler := version.Handler()
	pprofHandler := http.NotFoundHandler()
	if cfg.PprofEnabled {
		pprofHandler = obs.PprofHandler()
	}
	metricsHandler := http.NotFoundHandler()
	if cfg.MetricsEnabled {
		metricsHandler = ro.metrics.Handler()
	}
	mainObsHandler, sideObsHandler := observabilityRoutes(metricsHandler, pprofHandler, metricsLn != nil)
	var metricsServer *http.Server
	if sideObsHandler != nil {
		metricsServer = &http.Server{Handler: sideObsHandler, ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout(), IdleTimeout: cfg.HTTPIdleTimeout()}
	}

	mainHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if obs.IsGRPCRequest(r) {
			grpcRegistrar.ServeHTTP(w, r)
			return
		}
		switch {
		case r.URL.Path == "/healthz":
			healthHandler.ServeHTTP(w, r)
		case r.URL.Path == "/readyz":
			readyHandler.ServeHTTP(w, r)
		case r.URL.Path == "/version":
			versionHandler.ServeHTTP(w, r)
		case r.URL.Path == "/metrics" || isPprofPath(r.URL.Path):
			mainObsHandler.ServeHTTP(w, r)
		case isAPIPath(r.URL.Path):
			container.ServeHTTP(w, r)
		default:
			uiHandler.ServeHTTP(w, r)
		}
	})

	handler := obs.RequestID(ro.tracing.HTTPHandler("nipa", obs.AccessLog(func(r *http.Request) bool {
		return !isAPIPath(r.URL.Path)
	}, ro.rateLimit.Middleware(mainHandler), obs.WithClientIP(func(r *http.Request) string {
		return ratelimit.ClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), ro.proxies)
	})), skipTraceRequest))

	httpServer := newHTTPServer(cfg, address, handler)

	shutdown := func() {
		slog.Info("shutting down server")
		draining.Store(true)
		grpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
		// One deadline bounds the whole graceful shutdown (HTTP drain,
		// dispatcher stop and exporter flushes) so it stays below the systemd
		// unit's TimeoutStopSec. Phases reached after the deadline are skipped.
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("server shutdown incomplete", "error", err)
		}
		for _, dispatcher := range dispatchers {
			if dispatcher == nil {
				continue
			}
			if err := dispatcher.Stop(shutdownCtx); err != nil {
				slog.Warn("background dispatcher shutdown incomplete", "error", err)
			}
		}
		if ro.rateLimit != nil {
			if err := ro.rateLimit.Limiter.Close(); err != nil {
				slog.Warn("rate limit store close failed", "error", err)
			}
		}
		if err := ro.tracing.Shutdown(shutdownCtx); err != nil {
			slog.Warn("tracing shutdown incomplete", "error", err)
		}
		if err := ro.logs.Shutdown(shutdownCtx); err != nil {
			slog.Warn("logs shutdown incomplete", "error", err)
		}
		if err := ro.metricsPush.Shutdown(shutdownCtx); err != nil {
			slog.Warn("metrics push shutdown incomplete", "error", err)
		}
		if metricsServer != nil {
			_ = metricsServer.Close()
		}
	}

	if metricsServer != nil {
		go serveMetrics(metricsServer, metricsLn)
		slog.Info("metrics and pprof listener running", "address", metricsLn.Addr().String())
	}
	slog.Info("server is running", "address", address, "version", version.Resolve().Version)
	err = serveUntilShutdown(ln, httpServer, signals, shutdown)
	if err != nil && metricsServer != nil {
		_ = metricsServer.Close()
	}
	return err
}

func loadMaintenance(svc *maintenance.Service, poller *maintenance.Poller) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := poller.Poll(ctx); err != nil {
		slog.Warn("initial maintenance load failed", "error", err)
	}
	if svc == nil {
		return
	}
	snap := svc.Snapshot()
	w, _ := svc.For("", "")
	slog.Info("maintenance state loaded", "server_mode", w.Mode, "source", snap.Source, "org_windows", len(snap.Orgs), "project_windows", len(snap.Projects))
}

// Pausable is a background writer that can hold its database writes.
type Pausable interface {
	SetPause(paused func() bool)
}

// PauseWhileFrozen pauses every Pausable dispatcher while svc reports a
// frozen server window. The maintenance poller is not Pausable: it only reads.
func PauseWhileFrozen(svc *maintenance.Service, dispatchers ...Dispatcher) {
	if svc == nil {
		return
	}
	for _, d := range dispatchers {
		if p, ok := d.(Pausable); ok {
			p.SetPause(svc.Frozen)
		}
	}
}

// newHTTPServer builds the multiplexed HTTP/1.1 + h2c server. Only header
// and idle timeouts are set: a read or write timeout would cut long chunk
// transfers and gRPC streams. On h2c the idle timeout closes a connection
// only while it carries no stream.
func newHTTPServer(cfg *config.Config, address string, handler http.Handler) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout(),
		IdleTimeout:       cfg.HTTPIdleTimeout(),
	}
}

// observabilityRoutes returns the handler the main port uses for /metrics and
// /debug/pprof and, when they move to the METRICS_ADDRESS listener, that
// listener's handler (the main port then answers 404).
func observabilityRoutes(metrics, pprof http.Handler, separate bool) (main, side http.Handler) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/metrics":
			metrics.ServeHTTP(w, r)
		case isPprofPath(r.URL.Path):
			pprof.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	if !separate {
		return h, nil
	}
	return http.NotFoundHandler(), h
}

func serveMetrics(srv *http.Server, ln net.Listener) {
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("metrics listener stopped", "error", err)
	}
}

// serveUntilShutdown serves on ln until a signal arrives, runs the graceful
// shutdown and only then returns. Serve returns as soon as Shutdown closes the
// listener, so returning at that point would exit the process while in-flight
// requests are still draining.
func serveUntilShutdown(ln net.Listener, srv *http.Server, signals <-chan os.Signal, shutdown func()) error {
	shutdownDone := make(chan struct{})
	go func() {
		<-signals
		shutdown()
		close(shutdownDone)
	}()
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	<-shutdownDone
	return nil
}

// readinessHandler wraps the readiness check so /readyz answers 503 as soon as
// shutdown starts: proxies and load balancers polling it stop routing new
// traffic to the draining instance. Liveness (/healthz) stays 200 until the
// process actually exits.
func readinessHandler(draining *atomic.Bool, check func(context.Context) error) http.Handler {
	ready := obs.ReadinessHandler(check)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if draining.Load() {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		ready.ServeHTTP(w, r)
	})
}

// SplitAllowlist turns the comma-separated WEBHOOK_EGRESS_ALLOWLIST into
// entries added to the always-allowed public addresses.
func SplitAllowlist(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

func isAPIPath(p string) bool {
	return p == "/auth" || strings.HasPrefix(p, "/auth/") ||
		p == "/docs" || strings.HasPrefix(p, "/docs/") ||
		p == "/api" || strings.HasPrefix(p, "/api/")
}

func isPprofPath(p string) bool {
	return p == "/debug/pprof" || strings.HasPrefix(p, "/debug/pprof/")
}

// isMarketingPath matches the root and the marketing site's own subtree. The
// /web prefix also matches /web itself but not siblings like /website.
func isMarketingPath(p string) bool {
	return p == "/" || p == "/web" || strings.HasPrefix(p, "/web/")
}

func newUIHandler(webUI, marketing http.Handler) http.Handler {
	if marketing == nil {
		return webUI
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMarketingPath(r.URL.Path) {
			marketing.ServeHTTP(w, r)
			return
		}
		webUI.ServeHTTP(w, r)
	})
}

func skipTraceRequest(r *http.Request) bool {
	if obs.IsGRPCRequest(r) {
		return true
	}
	switch r.URL.Path {
	case "/healthz", "/readyz", "/version", "/metrics":
		return true
	}
	return isPprofPath(r.URL.Path)
}
