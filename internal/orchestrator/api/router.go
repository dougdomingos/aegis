package api

import (
	"database/sql"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/api/handler"
	"dougdomingos.com/aegis/internal/orchestrator/api/middleware"
	"dougdomingos.com/aegis/internal/orchestrator/config"
	"dougdomingos.com/aegis/internal/orchestrator/infra/discovery"
	"dougdomingos.com/aegis/internal/orchestrator/metrics"
	"dougdomingos.com/aegis/internal/orchestrator/service"
	"dougdomingos.com/aegis/internal/orchestrator/store"
	"github.com/go-chi/chi/v5"
)

// routerHandler declares the operation of registering a handler's routes
// into the provided router.
type routerHandler interface {
	RegisterRoutes(r chi.Router)
}

// registerHandlers registers the routes of every provided registrar into the
// shared router.
func registerHandlers(r chi.Router, handlers ...routerHandler) {
	for _, handler := range handlers {
		handler.RegisterRoutes(r)
	}
}

// Runtime bundles the HTTP handler with the propagation service that shares
// its stores, so the process can start both servers over one configuration.
type Runtime struct {
	// HTTP is the fully wired admin API router.
	HTTP http.Handler

	// Propagation is the service responsible for distributing rule packages to
	// the Sentinels.
	Propagation *service.PropagationService

	// Discovery is the whitelist resource discovery service, or nil when
	// discovery is disabled or Chromium is unavailable.
	Discovery *service.DiscoveryService

	// Metrics records the propagation and process metrics served on /metrics.
	Metrics *metrics.PropagationMetrics
}

// NewRuntime builds the HTTP router and the propagation service that shares
// the same stores and notifier.
func NewRuntime(db *sql.DB, cfg *config.Config, logger *slog.Logger) (*Runtime, error) {
	authService := service.NewAuthService(cfg.AdminUsername, cfg.AdminPassword, cfg.SessionSecret, cfg.SessionTTL, time.Now)

	router := chi.NewRouter()
	router.Use(middleware.Logger)
	router.Use(middleware.Authenticate(authService))

	machineStore := store.NewMachineStore(db)
	policyStore := store.NewPolicyStore(db)
	groupStore := store.NewGroupStore(db)
	ruleStore := store.NewRuleStore(db)
	propagationStore := store.NewPropagationStore(db)
	derivedStore := store.NewDerivedRuleStore(db)

	propagationService := service.NewPropagationService(
		machineStore, groupStore, policyStore, ruleStore, propagationStore, logger, time.Now)

	propagationMetrics := metrics.NewPropagationMetrics()
	propagationService.SetMetrics(propagationMetrics)
	propagationService.SetDerivedRules(derivedStore)

	machineService := service.NewMachineService(
		machineStore, propagationStore, propagationService, cfg.LabKey, cfg.SessionSecret, cfg.SessionTTL, cfg.StalenessGrace, time.Now)

	ruleService := service.NewRuleService(ruleStore, policyStore, groupStore, propagationService)

	var (
		discoveryService *service.DiscoveryService
		scheduler        service.DiscoveryScheduler
	)

	if cfg.DiscoveryEnabled {
		chromePath, err := discovery.FindChrome(cfg.DiscoveryChromePath)
		if err != nil {
			if logger != nil {
				logger.Warn("whitelist resource discovery disabled: Chromium not found", "error", err)
			}
		} else {
			options := discovery.Options{ChromePath: chromePath}
			if cfg.DiscoveryAllowPrivate {
				options.AllowAddr = func(netip.Addr) bool { return true }
			}

			discoveryService = service.NewDiscoveryService(
				derivedStore, ruleStore, policyStore, discovery.NewChromeDiscoverer(options), propagationService,
				service.DiscoveryConfig{
					Refresh: cfg.DiscoveryRefresh,
					Tick:    cfg.DiscoveryTick,
					Retry:   cfg.DiscoveryRetry,
				}, logger, time.Now)
			scheduler = discoveryService
			ruleService.SetDiscoveryScheduler(discoveryService)
		}
	}

	registerHandlers(router,
		handler.NewHealthHandler(),
		handler.NewAuthHandler(authService),
		handler.NewMetricsHandler(propagationMetrics.Handler()),
		handler.NewGroupHandler(service.NewGroupService(
			groupStore, machineStore, policyStore, ruleStore, propagationStore, propagationService, cfg.StalenessGrace, time.Now)),
		handler.NewPolicyHandler(service.NewPolicyService(policyStore, propagationService)),
		handler.NewRuleHandler(ruleService),
		handler.NewDerivedRuleHandler(service.NewDerivedRuleService(derivedStore, ruleStore, policyStore, propagationService, scheduler)),
		handler.NewMachineHandler(machineService),
	)

	return &Runtime{HTTP: router, Propagation: propagationService, Discovery: discoveryService, Metrics: propagationMetrics}, nil
}

// NewRouter builds the shared HTTP router over the provided database and
// configuration.
func NewRouter(db *sql.DB, cfg *config.Config) (http.Handler, error) {
	runtime, err := NewRuntime(db, cfg, nil)
	if err != nil {
		return nil, err
	}

	return runtime.HTTP, nil
}
