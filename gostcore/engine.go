package gostcore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-gost/core/logger"
	"github.com/go-gost/core/metrics"
	"github.com/go-gost/core/service"
	"github.com/go-gost/x/api"
	"github.com/go-gost/x/config"
	"github.com/go-gost/x/config/parsing"
	xmetrics "github.com/go-gost/x/metrics"
	metricsservice "github.com/go-gost/x/metrics/service"
	"github.com/go-gost/x/registry"
	"gopkg.in/yaml.v3"
)

// Version matches the upstream go-gost/gost release tag wrapped by this iOS core.
const Version = "3.0.0-rc7"

var (
	// ErrAlreadyRunning is returned when Start* is invoked while an Engine session is active.
	ErrAlreadyRunning = errors.New("gostcore: engine is already running")
	// ErrEmptyConfig is returned when no services or API listener are configured.
	ErrEmptyConfig = errors.New("gostcore: configuration defines no services")

	// go-gost/x stores global metrics and logger without synchronization,
	// so install immutable forwarding bridges once during init().
	activeMetricsSink atomic.Pointer[iosMetrics]
	activeLogSink     atomic.Pointer[logState]
)

type atomicMetricsBridge struct{}

func (atomicMetricsBridge) Counter(name metrics.MetricName, labels metrics.Labels) metrics.Counter {
	if sink := activeMetricsSink.Load(); sink != nil {
		return sink.Counter(name, labels)
	}
	return noopCounter{}
}

func (atomicMetricsBridge) Gauge(name metrics.MetricName, labels metrics.Labels) metrics.Gauge {
	if sink := activeMetricsSink.Load(); sink != nil {
		return sink.Gauge(name, labels)
	}
	return noopGauge{}
}

func (atomicMetricsBridge) Observer(name metrics.MetricName, labels metrics.Labels) metrics.Observer {
	if sink := activeMetricsSink.Load(); sink != nil {
		return sink.Observer(name, labels)
	}
	return noopObserver{}
}

type atomicLoggerBridge struct {
	fields map[string]any
}

func (b *atomicLoggerBridge) state() *logState {
	return activeLogSink.Load()
}

func (b *atomicLoggerBridge) WithFields(fields map[string]any) logger.Logger {
	merged := make(map[string]any, len(b.fields)+len(fields))
	for k, v := range b.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &atomicLoggerBridge{fields: merged}
}

func (b *atomicLoggerBridge) emit(level logger.LogLevel, msg string) {
	if s := b.state(); s != nil {
		s.emit(level, b.fields, msg)
	}
}

func (b *atomicLoggerBridge) Trace(args ...any)                 { b.emit(logger.TraceLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Tracef(f string, args ...any)      { b.emit(logger.TraceLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) Debug(args ...any)                 { b.emit(logger.DebugLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Debugf(f string, args ...any)      { b.emit(logger.DebugLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) Info(args ...any)                  { b.emit(logger.InfoLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Infof(f string, args ...any)       { b.emit(logger.InfoLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) Warn(args ...any)                  { b.emit(logger.WarnLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Warnf(f string, args ...any)       { b.emit(logger.WarnLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) Error(args ...any)                 { b.emit(logger.ErrorLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Errorf(f string, args ...any)      { b.emit(logger.ErrorLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) Fatal(args ...any)                 { b.emit(logger.FatalLevel, fmt.Sprint(args...)) }
func (b *atomicLoggerBridge) Fatalf(f string, args ...any)      { b.emit(logger.FatalLevel, fmt.Sprintf(f, args...)) }
func (b *atomicLoggerBridge) GetLevel() logger.LogLevel {
	if s := b.state(); s != nil {
		return s.getLevel()
	}
	return logger.InfoLevel
}
func (b *atomicLoggerBridge) IsLevelEnabled(level logger.LogLevel) bool {
	return levelEnabled(b.GetLevel(), level)
}

func init() {
	xmetrics.Init(atomicMetricsBridge{})
	logger.SetDefault(&atomicLoggerBridge{})
}

// ActiveServiceInfo describes a running gost service for display in SwiftUI.
type ActiveServiceInfo struct {
	Name     string `json:"name"`
	Addr     string `json:"addr"`
	Listener string `json:"listener"`
	Handler  string `json:"handler"`
}

// Engine manages a gost v3.0.0-rc7 runtime inside an iOS app or PacketTunnel extension.
// All exported signatures use gomobile-compatible types.
type Engine struct {
	mu           sync.Mutex
	running      bool
	startedAt    time.Time
	logState     *logState
	metrics      *iosMetrics
	services     []service.Service
	auxServices  []service.Service
	serviceInfos []ActiveServiceInfo
	tracked      *trackedResources
}

// NewEngine creates a stopped gost v3.0.0-rc7 engine ready for iOS use.
func NewEngine() *Engine {
	return &Engine{
		logState: newLogState(logger.InfoLevel),
		metrics:  newIOSMetrics(),
	}
}

// GetVersion returns the wrapped upstream gost version string.
func GetVersion() string {
	return Version
}

// SetLogHandler installs a callback receiving structured log lines from gost.
func (e *Engine) SetLogHandler(h LogHandler) {
	e.logState.setHandler(h)
}

// SetLogLevel updates the minimum log level (trace, debug, info, warn, error, fatal).
func (e *Engine) SetLogLevel(level string) {
	e.logState.setLevel(logger.LogLevel(strings.ToLower(strings.TrimSpace(level))))
}

// SetPacketWriter attaches an iOS NEPacketTunnelFlow packet bridge for gost tun services.
func (e *Engine) SetPacketWriter(w PacketWriter) {
	globalTunBridge.setWriter(w)
}

// SetMemoryLimitMB configures Go's soft GC memory limit (recommended: 30-38 MB inside iOS PacketTunnelProvider).
func (e *Engine) SetMemoryLimitMB(mb int) {
	if mb <= 0 {
		debug.SetMemoryLimit(-1)
		return
	}
	debug.SetMemoryLimit(int64(mb) * 1024 * 1024)
}

// InjectPacket forwards a raw IPv4/IPv6 packet read from NEPacketTunnelFlow into the active tun listener.
func (e *Engine) InjectPacket(packet []byte) error {
	return globalTunBridge.inject(packet)
}

// StartYAML parses a gost v3 YAML (or JSON) configuration and starts all declared services.
func (e *Engine) StartYAML(yamlConfig string) error {
	cfg, err := parseYAMLConfig(yamlConfig)
	if err != nil {
		return err
	}
	return e.startConfig(cfg)
}

// StartCLI parses gost -L service specs and -F chain node specs (newline or semicolon separated) and starts them.
func (e *Engine) StartCLI(servicesSpec string, nodesSpec string) error {
	return e.StartCLIWithOptions(servicesSpec, nodesSpec, "", "")
}

// StartCLIWithOptions parses -L/-F specs with optional log level override and API listen address.
func (e *Engine) StartCLIWithOptions(servicesSpec, nodesSpec, logLevel, apiAddr string) error {
	svcs := splitSpecs(servicesSpec)
	nodes := splitSpecs(nodesSpec)
	if len(svcs) == 0 && strings.TrimSpace(apiAddr) == "" {
		return ErrEmptyConfig
	}

	cfg, err := buildConfigFromCmd(svcs, nodes)
	if err != nil {
		return err
	}
	if strings.TrimSpace(logLevel) != "" {
		cfg.Log = &config.LogConfig{Level: strings.TrimSpace(logLevel)}
	}
	if strings.TrimSpace(apiAddr) != "" {
		cfg.API = &config.APIConfig{Addr: strings.TrimSpace(apiAddr)}
	}
	return e.startConfig(cfg)
}

// ValidateYAML validates a gost v3 YAML/JSON configuration without starting any services or modifying global registries.
func ValidateYAML(yamlConfig string) error {
	cfg, err := parseYAMLConfig(yamlConfig)
	if err != nil {
		return err
	}
	return validateConfigStructure(cfg)
}

// ConvertCLIToYAML converts gost -L/-F specs into equivalent gost v3 YAML text.
func ConvertCLIToYAML(servicesSpec string, nodesSpec string) (string, error) {
	svcs := splitSpecs(servicesSpec)
	nodes := splitSpecs(nodesSpec)
	if len(svcs) == 0 {
		return "", ErrEmptyConfig
	}
	cfg, err := buildConfigFromCmd(svcs, nodes)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := cfg.Write(&buf, "yaml"); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// Stop shuts down all running gost services, closes the iOS tun packet bridge,
// clears all dynamically registered objects, and releases idle Go heap memory.
func (e *Engine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopLocked()
}

// IsRunning reports whether the engine currently has an active session.
func (e *Engine) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// GetStatsJSON returns a JSON-encoded StatsSnapshot with live traffic and memory metrics.
func (e *Engine) GetStatsJSON() string {
	e.mu.Lock()
	running := e.running
	startedAt := e.startedAt
	count := len(e.services)
	e.mu.Unlock()
	return e.metrics.snapshotJSON(running, startedAt, count)
}

// GetActiveServicesJSON returns a JSON array of active gost services and their bound addresses.
func (e *Engine) GetActiveServicesJSON() string {
	e.mu.Lock()
	snapshot := make([]ActiveServiceInfo, len(e.serviceInfos))
	copy(snapshot, e.serviceInfos)
	e.mu.Unlock()

	data, err := json.Marshal(snapshot)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// GetRecentLogsJSON returns up to limit recent structured log entries as a JSON array.
func (e *Engine) GetRecentLogsJSON(limit int) string {
	return e.logState.recentJSON(limit)
}

// ClearLogs empties the in-memory ring buffer.
func (e *Engine) ClearLogs() {
	e.logState.clear()
}

func (e *Engine) startConfig(cfg *config.Config) error {
	if err := validateConfigStructure(cfg); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.running {
		return ErrAlreadyRunning
	}

	if cfg.Log != nil && cfg.Log.Level != "" {
		e.logState.setLevel(logger.LogLevel(strings.ToLower(cfg.Log.Level)))
	}
	iosLog := newIOSLogger(e.logState)
	activeLogSink.Store(e.logState)

	e.metrics.reset()
	activeMetricsSink.Store(e.metrics)

	parsing.BuildDefaultTLSConfig(cfg.TLS)

	tracked := &trackedResources{}
	var startedServices []service.Service
	var startedAux []service.Service
	var infos []ActiveServiceInfo

	cleanupOnError := func() {
		globalTunBridge.closeActive()
		for _, svc := range startedServices {
			_ = svc.Close()
		}
		for _, svc := range startedAux {
			_ = svc.Close()
		}
		tracked.unregisterAll()
		activeMetricsSink.CompareAndSwap(e.metrics, nil)
		config.Set(&config.Config{})
	}

	if err := registerConfigObjects(cfg, tracked); err != nil {
		cleanupOnError()
		iosLog.Errorf("start failed: %v", err)
		return err
	}

	if cfg.API != nil {
		apiSvc, err := buildAPIService(cfg.API)
		if err != nil {
			cleanupOnError()
			iosLog.Errorf("api service init failed: %v", err)
			return fmt.Errorf("api service: %w", err)
		}
		startedAux = append(startedAux, apiSvc)
		go func() {
			iosLog.Infof("api service listening on %s", apiSvc.Addr())
			if err := apiSvc.Serve(); err != nil && !isBenignCloseErr(err) {
				iosLog.Errorf("api service error: %v", err)
			}
		}()
	}

	if cfg.Metrics != nil && cfg.Metrics.Addr != "" {
		ms, err := buildMetricsService(cfg.Metrics)
		if err != nil {
			cleanupOnError()
			iosLog.Errorf("metrics service init failed: %v", err)
			return fmt.Errorf("metrics service: %w", err)
		}
		startedAux = append(startedAux, ms)
		go func() {
			iosLog.Infof("metrics service listening on %s", ms.Addr())
			if err := ms.Serve(); err != nil && !isBenignCloseErr(err) {
				iosLog.Errorf("metrics service error: %v", err)
			}
		}()
	}

	for _, svcCfg := range cfg.Services {
		svc, err := parsing.ParseService(svcCfg)
		if err != nil {
			cleanupOnError()
			iosLog.Errorf("service %q init failed: %v", svcCfg.Name, err)
			return fmt.Errorf("service %q: %w", svcCfg.Name, err)
		}
		if svc == nil {
			continue
		}
		if svcCfg.Name != "" {
			if err := registry.ServiceRegistry().Register(svcCfg.Name, svc); err != nil {
				_ = svc.Close()
				cleanupOnError()
				return fmt.Errorf("register service %q: %w", svcCfg.Name, err)
			}
			tracked.services = append(tracked.services, svcCfg.Name)
		}
		startedServices = append(startedServices, svc)

		listenerType := "tcp"
		handlerType := "auto"
		if svcCfg.Listener != nil && svcCfg.Listener.Type != "" {
			listenerType = svcCfg.Listener.Type
		}
		if svcCfg.Handler != nil && svcCfg.Handler.Type != "" {
			handlerType = svcCfg.Handler.Type
		}
		boundAddr := svcCfg.Addr
		if svc.Addr() != nil {
			boundAddr = svc.Addr().String()
		}
		infos = append(infos, ActiveServiceInfo{
			Name:     svcCfg.Name,
			Addr:     boundAddr,
			Listener: listenerType,
			Handler:  handlerType,
		})

		s := svc
		name := svcCfg.Name
		go func() {
			iosLog.Infof("service %s listening on %s (%s+%s)", name, boundAddr, handlerType, listenerType)
			if err := s.Serve(); err != nil && !isBenignCloseErr(err) {
				iosLog.Errorf("service %s stopped with error: %v", name, err)
			}
		}()
	}

	config.Set(cfg)
	e.services = startedServices
	e.auxServices = startedAux
	e.serviceInfos = infos
	e.tracked = tracked
	e.running = true
	e.startedAt = time.Now()
	iosLog.Infof("gost %s started (%d service(s))", Version, len(startedServices))
	return nil
}

func (e *Engine) stopLocked() error {
	if !e.running {
		return nil
	}
	iosLog := newIOSLogger(e.logState)
	globalTunBridge.closeActive()

	var firstErr error
	for _, svc := range e.services {
		if err := svc.Close(); err != nil && !isBenignCloseErr(err) && firstErr == nil {
			firstErr = err
		}
	}
	for _, svc := range e.auxServices {
		if err := svc.Close(); err != nil && !isBenignCloseErr(err) && firstErr == nil {
			firstErr = err
		}
	}
	if e.tracked != nil {
		e.tracked.unregisterAll()
	}

	e.services = nil
	e.auxServices = nil
	e.serviceInfos = nil
	e.tracked = nil
	e.running = false
	e.startedAt = time.Time{}

	activeMetricsSink.CompareAndSwap(e.metrics, nil)
	config.Set(&config.Config{})
	iosLog.Info("gost stopped")

	runtime.GC()
	debug.FreeOSMemory()
	return firstErr
}

func parseYAMLConfig(raw string) (*config.Config, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrEmptyConfig
	}
	cfg := &config.Config{}
	if err := yaml.Unmarshal([]byte(trimmed), cfg); err != nil {
		return nil, fmt.Errorf("gostcore: parse config: %w", err)
	}
	return cfg, nil
}

func validateConfigStructure(cfg *config.Config) error {
	if cfg == nil || (len(cfg.Services) == 0 && cfg.API == nil) {
		return ErrEmptyConfig
	}

	seenSvc := make(map[string]struct{}, len(cfg.Services))
	for i, svc := range cfg.Services {
		if svc == nil {
			return fmt.Errorf("gostcore: service at index %d is null", i)
		}
		if svc.Name != "" {
			if _, dup := seenSvc[svc.Name]; dup {
				return fmt.Errorf("gostcore: duplicate service name %q", svc.Name)
			}
			seenSvc[svc.Name] = struct{}{}
		}
		if svc.Listener != nil && svc.Listener.Type != "" {
			switch svc.Listener.Type {
			case "tap", "redirect", "redu":
				return fmt.Errorf("gostcore: listener %q is not supported on iOS", svc.Listener.Type)
			}
			if registry.ListenerRegistry().Get(svc.Listener.Type) == nil {
				return fmt.Errorf("gostcore: unknown listener type %q in service %q", svc.Listener.Type, svc.Name)
			}
		}
		if svc.Handler != nil && svc.Handler.Type != "" {
			switch svc.Handler.Type {
			case "tap", "redirect", "redu":
				return fmt.Errorf("gostcore: handler %q is not supported on iOS", svc.Handler.Type)
			}
			if registry.HandlerRegistry().Get(svc.Handler.Type) == nil {
				return fmt.Errorf("gostcore: unknown handler type %q in service %q", svc.Handler.Type, svc.Name)
			}
		}
	}

	for _, ch := range cfg.Chains {
		if ch == nil {
			continue
		}
		for _, hop := range ch.Hops {
			if hop == nil {
				continue
			}
			if err := validateNodes(hop.Nodes); err != nil {
				return fmt.Errorf("chain %q hop %q: %w", ch.Name, hop.Name, err)
			}
		}
	}
	for _, hop := range cfg.Hops {
		if hop == nil {
			continue
		}
		if err := validateNodes(hop.Nodes); err != nil {
			return fmt.Errorf("hop %q: %w", hop.Name, err)
		}
	}
	return nil
}

func validateNodes(nodes []*config.NodeConfig) error {
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if n.Connector != nil && n.Connector.Type != "" {
			if registry.ConnectorRegistry().Get(n.Connector.Type) == nil {
				return fmt.Errorf("gostcore: unknown connector type %q on node %q", n.Connector.Type, n.Name)
			}
		}
		if n.Dialer != nil && n.Dialer.Type != "" {
			if registry.DialerRegistry().Get(n.Dialer.Type) == nil {
				return fmt.Errorf("gostcore: unknown dialer type %q on node %q", n.Dialer.Type, n.Name)
			}
		}
	}
	return nil
}

type trackedResources struct {
	authers         []string
	admissions      []string
	bypasses        []string
	resolvers       []string
	hosts           []string
	ingresses       []string
	recorders       []string
	trafficLimiters []string
	connLimiters    []string
	rateLimiters    []string
	hops            []string
	chains          []string
	services        []string
}

func (t *trackedResources) unregisterAll() {
	for _, name := range t.services {
		registry.ServiceRegistry().Unregister(name)
	}
	for _, name := range t.chains {
		registry.ChainRegistry().Unregister(name)
	}
	for _, name := range t.hops {
		registry.HopRegistry().Unregister(name)
	}
	for _, name := range t.rateLimiters {
		registry.RateLimiterRegistry().Unregister(name)
	}
	for _, name := range t.connLimiters {
		registry.ConnLimiterRegistry().Unregister(name)
	}
	for _, name := range t.trafficLimiters {
		registry.TrafficLimiterRegistry().Unregister(name)
	}
	for _, name := range t.recorders {
		registry.RecorderRegistry().Unregister(name)
	}
	for _, name := range t.ingresses {
		registry.IngressRegistry().Unregister(name)
	}
	for _, name := range t.hosts {
		registry.HostsRegistry().Unregister(name)
	}
	for _, name := range t.resolvers {
		registry.ResolverRegistry().Unregister(name)
	}
	for _, name := range t.bypasses {
		registry.BypassRegistry().Unregister(name)
	}
	for _, name := range t.admissions {
		registry.AdmissionRegistry().Unregister(name)
	}
	for _, name := range t.authers {
		registry.AutherRegistry().Unregister(name)
	}
}

func registerConfigObjects(cfg *config.Config, tracked *trackedResources) error {
	for _, c := range cfg.Authers {
		if obj := parsing.ParseAuther(c); obj != nil {
			if err := registry.AutherRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("auther %q: %w", c.Name, err)
			}
			tracked.authers = append(tracked.authers, c.Name)
		}
	}
	for _, c := range cfg.Admissions {
		if obj := parsing.ParseAdmission(c); obj != nil {
			if err := registry.AdmissionRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("admission %q: %w", c.Name, err)
			}
			tracked.admissions = append(tracked.admissions, c.Name)
		}
	}
	for _, c := range cfg.Bypasses {
		if obj := parsing.ParseBypass(c); obj != nil {
			if err := registry.BypassRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("bypass %q: %w", c.Name, err)
			}
			tracked.bypasses = append(tracked.bypasses, c.Name)
		}
	}
	for _, c := range cfg.Resolvers {
		obj, err := parsing.ParseResolver(c)
		if err != nil {
			return fmt.Errorf("resolver %q: %w", c.Name, err)
		}
		if obj != nil {
			if err := registry.ResolverRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("resolver %q: %w", c.Name, err)
			}
			tracked.resolvers = append(tracked.resolvers, c.Name)
		}
	}
	for _, c := range cfg.Hosts {
		if obj := parsing.ParseHosts(c); obj != nil {
			if err := registry.HostsRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("hosts %q: %w", c.Name, err)
			}
			tracked.hosts = append(tracked.hosts, c.Name)
		}
	}
	for _, c := range cfg.Ingresses {
		if obj := parsing.ParseIngress(c); obj != nil {
			if err := registry.IngressRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("ingress %q: %w", c.Name, err)
			}
			tracked.ingresses = append(tracked.ingresses, c.Name)
		}
	}
	for _, c := range cfg.Recorders {
		if obj := parsing.ParseRecorder(c); obj != nil {
			if err := registry.RecorderRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("recorder %q: %w", c.Name, err)
			}
			tracked.recorders = append(tracked.recorders, c.Name)
		}
	}
	for _, c := range cfg.Limiters {
		if obj := parsing.ParseTrafficLimiter(c); obj != nil {
			if err := registry.TrafficLimiterRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("limiter %q: %w", c.Name, err)
			}
			tracked.trafficLimiters = append(tracked.trafficLimiters, c.Name)
		}
	}
	for _, c := range cfg.CLimiters {
		if obj := parsing.ParseConnLimiter(c); obj != nil {
			if err := registry.ConnLimiterRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("climiter %q: %w", c.Name, err)
			}
			tracked.connLimiters = append(tracked.connLimiters, c.Name)
		}
	}
	for _, c := range cfg.RLimiters {
		if obj := parsing.ParseRateLimiter(c); obj != nil {
			if err := registry.RateLimiterRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("rlimiter %q: %w", c.Name, err)
			}
			tracked.rateLimiters = append(tracked.rateLimiters, c.Name)
		}
	}
	for _, c := range cfg.Hops {
		obj, err := parsing.ParseHop(c)
		if err != nil {
			return fmt.Errorf("hop %q: %w", c.Name, err)
		}
		if obj != nil {
			if err := registry.HopRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("hop %q: %w", c.Name, err)
			}
			tracked.hops = append(tracked.hops, c.Name)
		}
	}
	for _, c := range cfg.Chains {
		obj, err := parsing.ParseChain(c)
		if err != nil {
			return fmt.Errorf("chain %q: %w", c.Name, err)
		}
		if obj != nil {
			if err := registry.ChainRegistry().Register(c.Name, obj); err != nil {
				return fmt.Errorf("chain %q: %w", c.Name, err)
			}
			tracked.chains = append(tracked.chains, c.Name)
		}
	}
	return nil
}

func buildAPIService(cfg *config.APIConfig) (service.Service, error) {
	auther := parsing.ParseAutherFromAuth(cfg.Auth)
	if cfg.Auther != "" {
		auther = registry.AutherRegistry().Get(cfg.Auther)
	}
	return api.NewService(
		cfg.Addr,
		api.PathPrefixOption(cfg.PathPrefix),
		api.AccessLogOption(cfg.AccessLog),
		api.AutherOption(auther),
	)
}

func buildMetricsService(cfg *config.MetricsConfig) (service.Service, error) {
	return metricsservice.NewService(
		cfg.Addr,
		metricsservice.PathOption(cfg.Path),
	)
}

func isBenignCloseErr(err error) bool {
	if err == nil {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "Server closed") ||
		strings.Contains(msg, "listener closed")
}
