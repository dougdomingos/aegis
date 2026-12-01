package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"dougdomingos.com/aegis/internal/common/rules"
	"dougdomingos.com/aegis/internal/orchestrator/domain"
)

const (
	// defaultDiscoveryRuleTimeout bounds a single rule discovery run.
	defaultDiscoveryRuleTimeout = 90 * time.Second

	// defaultDiscoveryWorkers is the number of concurrent discovery workers.
	defaultDiscoveryWorkers = 1

	// defaultDiscoveryQueueSize is the capacity of the discovery queue.
	defaultDiscoveryQueueSize = 256
)

// Discoverer loads a site and reports the hostnames its pages contact.
type Discoverer interface {

	// Discover loads the site of domain and returns the raw hostnames that
	// its pages contacted.
	Discover(ctx context.Context, domain string) ([]string, error)
}

// DiscoveryScheduler queues a discovery run for a rule without blocking.
type DiscoveryScheduler interface {

	// ScheduleDiscovery queues a discovery run for the rule. It never blocks
	// and drops the request if the rule is already queued or the queue is
	// full. A request for a rule that is running queues a single rerun of the
	// rule once the current run finishes.
	ScheduleDiscovery(ctx context.Context, ruleID int64)
}

// DiscoveryConfig holds the tunables of a DiscoveryService. Zero values of
// RuleTimeout, Workers and QueueSize fall back to their defaults.
type DiscoveryConfig struct {

	// Refresh is the age after which a SUCCEEDED discovery is run again.
	Refresh time.Duration

	// Tick is the interval between scans for stale discoveries.
	Tick time.Duration

	// Retry is the age after which a FAILED discovery is run again.
	Retry time.Duration

	// RuleTimeout bounds a single rule discovery run.
	RuleTimeout time.Duration

	// Workers is the number of concurrent discovery workers.
	Workers int

	// QueueSize is the capacity of the discovery queue.
	QueueSize int
}

// DiscoveryService discovers the third-party hostnames of whitelisted DOMAIN
// rules, stores them as derived rules and keeps them fresh in the background.
type DiscoveryService struct {
	// derived stores the derived rules and the discovery state of each rule.
	derived domain.DerivedRuleStore

	// rules resolves the rule of each run and its current value.
	rules domain.RuleStore

	// policies resolves the policy that owns the rule of each run.
	policies domain.PolicyStore

	// discoverer loads a site and reports the hosts its pages contact.
	discoverer Discoverer

	// notifier is told when a run changed the derived set of a policy. Nil
	// disables notifications.
	notifier PropagationNotifier

	// cfg holds the tunables, with every default applied.
	cfg DiscoveryConfig

	// logger receives the records of the background runs.
	logger *slog.Logger

	// now returns the current time, so tests can fix it.
	now func() time.Time

	// queue holds the IDs of the rules waiting for a worker.
	queue chan int64

	// mu guards active, running and rerun.
	mu sync.Mutex

	// active holds the rules that are queued or running.
	active map[int64]struct{}

	// running holds the rules that a worker is running right now.
	running map[int64]struct{}

	// rerun holds the running rules that were scheduled again during their
	// run, so they are queued once more when the run finishes.
	rerun map[int64]struct{}
}

var _ DiscoveryScheduler = (*DiscoveryService)(nil)

// NewDiscoveryService builds a DiscoveryService over the provided stores. A
// nil logger discards every record and a nil notifier disables notifications.
func NewDiscoveryService(
	derived domain.DerivedRuleStore,
	rules domain.RuleStore,
	policies domain.PolicyStore,
	discoverer Discoverer,
	notifier PropagationNotifier,
	cfg DiscoveryConfig,
	logger *slog.Logger,
	now func() time.Time,
) *DiscoveryService {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	if cfg.RuleTimeout <= 0 {
		cfg.RuleTimeout = defaultDiscoveryRuleTimeout
	}

	if cfg.Workers <= 0 {
		cfg.Workers = defaultDiscoveryWorkers
	}

	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultDiscoveryQueueSize
	}

	return &DiscoveryService{
		derived:    derived,
		rules:      rules,
		policies:   policies,
		discoverer: discoverer,
		notifier:   notifier,
		cfg:        cfg,
		logger:     logger,
		now:        now,
		queue:      make(chan int64, cfg.QueueSize),
		active:     make(map[int64]struct{}),
		running:    make(map[int64]struct{}),
		rerun:      make(map[int64]struct{}),
	}
}

// Start launches the workers and the stale-scan ticker, which runs once
// immediately. It returns right away; everything stops when ctx is done.
func (service *DiscoveryService) Start(ctx context.Context) {
	for i := 0; i < service.cfg.Workers; i++ {
		go service.work(ctx)
	}

	go service.tick(ctx)
}

// ScheduleDiscovery queues a discovery run for the rule without blocking. It
// drops the request if the rule is already queued or the queue is full. A
// request for a rule that is running marks it for a single rerun, queued once
// the current run finishes, so a run that started before a rule update never
// has the last word.
func (service *DiscoveryService) ScheduleDiscovery(ctx context.Context, ruleID int64) {
	if !service.schedule(ruleID) {
		service.logger.Warn("discovery queue full, dropping rule", "rule_id", ruleID)
	}
}

// RunDiscovery runs one synchronous discovery for the rule. Rules that are
// missing, not DOMAIN or not owned by a WHITELIST policy are skipped.
//
// A run is superseded when the value of the rule changes while it runs: it
// then stores no derived rules and no SUCCEEDED or FAILED status, does not
// notify, and returns nil. The change already reset the derived state of the
// rule and scheduled a run for the new value, which reports the outcome.
func (service *DiscoveryService) RunDiscovery(ctx context.Context, ruleID int64) error {
	rule, err := service.rules.GetByID(ctx, ruleID)
	if err != nil {
		return err
	}

	if rule == nil || rule.Type != domain.DomainRuleType {
		return nil
	}

	policy, err := service.policies.GetByID(ctx, rule.PolicyID)
	if err != nil {
		return err
	}

	if policy == nil || policy.Type != domain.WhitelistPolicyType {
		return nil
	}

	started := service.now().UTC()
	if err := service.derived.SaveDiscovery(ctx, domain.RuleDiscovery{
		RuleID:    ruleID,
		Status:    domain.DiscoveryPending,
		LastRunAt: &started,
	}); err != nil {
		return err
	}

	runCtx, cancel := context.WithTimeout(ctx, service.cfg.RuleTimeout)
	defer cancel()

	raw, err := service.discoverer.Discover(runCtx, rule.Value)
	if err != nil {
		if service.superseded(ctx, ruleID, rule.Value) {
			service.logger.Info("discovery superseded by a rule value change", "rule_id", ruleID)
			return nil
		}

		failedAt := service.now().UTC()
		message := err.Error()

		if saveErr := service.derived.SaveDiscovery(ctx, domain.RuleDiscovery{
			RuleID:    ruleID,
			Status:    domain.DiscoveryFailed,
			LastRunAt: &failedAt,
			LastError: &message,
		}); saveErr != nil {
			service.logger.Error("failed to save discovery failure", "rule_id", ruleID, "error", saveErr)
		}

		return err
	}

	changed, err := service.derived.ReplaceForRule(ctx, ruleID, rule.Value, normalizeDiscoveredHosts(rule.Value, raw))
	if errors.Is(err, domain.ErrRuleValueChanged) {
		service.logger.Info("discovery superseded by a rule value change", "rule_id", ruleID)
		return nil
	}

	if err != nil {
		service.logger.Error("failed to store derived rules", "rule_id", ruleID, "error", err)
		return err
	}

	finished := service.now().UTC()
	if err := service.derived.SaveDiscovery(ctx, domain.RuleDiscovery{
		RuleID:    ruleID,
		Status:    domain.DiscoverySucceeded,
		LastRunAt: &finished,
	}); err != nil {
		service.logger.Error("failed to save discovery success", "rule_id", ruleID, "error", err)
	}

	if changed && service.notifier != nil {
		service.notifier.NotifyPolicy(ctx, policy.ID)
	}

	return nil
}

// EnqueueStale schedules a discovery for every rule whose discovery is stale
// according to the configured refresh, retry and timeout windows. When the
// queue is full, it logs one warning for the whole scan, with the number of
// rules dropped.
func (service *DiscoveryService) EnqueueStale(ctx context.Context) error {
	now := service.now().UTC()

	ids, err := service.derived.ListStaleDiscoveries(ctx, domain.StaleDiscoveryCriteria{
		SucceededBefore: now.Add(-service.cfg.Refresh),
		FailedBefore:    now.Add(-service.cfg.Retry),
		PendingBefore:   now.Add(-2 * service.cfg.RuleTimeout),
	})
	if err != nil {
		return err
	}

	dropped := 0
	for _, id := range ids {
		if !service.schedule(id) {
			dropped++
		}
	}

	if dropped > 0 {
		service.logger.Warn("discovery queue full, dropping stale rules", "dropped", dropped)
	}

	return nil
}

// schedule queues the rule unless it is already queued, or marks a running
// rule for a rerun. It returns false only when the queue is full and the
// request was dropped.
func (service *DiscoveryService) schedule(ruleID int64) bool {
	service.mu.Lock()
	defer service.mu.Unlock()

	if _, busy := service.active[ruleID]; busy {
		if _, running := service.running[ruleID]; running {
			service.rerun[ruleID] = struct{}{}
		}

		return true
	}

	select {
	case service.queue <- ruleID:
		service.active[ruleID] = struct{}{}
		return true
	default:
		return false
	}
}

// superseded reports whether the rule was deleted or its value differs from
// value. A failure to read the rule is not proof of a change, so it reports
// false.
func (service *DiscoveryService) superseded(ctx context.Context, ruleID int64, value string) bool {
	current, err := service.rules.GetByID(ctx, ruleID)
	if err != nil {
		return false
	}

	return current == nil || current.Value != value
}

// work consumes the queue until ctx is done.
func (service *DiscoveryService) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ruleID := <-service.queue:
			service.runQueued(ctx, ruleID)
		}
	}
}

// runQueued runs one queued rule and releases its queued-or-running mark. A
// rule marked for a rerun during its run is queued again instead, once.
func (service *DiscoveryService) runQueued(ctx context.Context, ruleID int64) {
	service.mu.Lock()
	service.running[ruleID] = struct{}{}
	service.mu.Unlock()

	defer service.finishRun(ruleID)

	if err := service.RunDiscovery(ctx, ruleID); err != nil {
		service.logger.Warn("discovery run failed", "rule_id", ruleID, "error", err)
	}
}

// finishRun releases the running mark of the rule, then queues its rerun if
// one was requested, or releases its queued-or-running mark otherwise.
func (service *DiscoveryService) finishRun(ruleID int64) {
	service.mu.Lock()
	defer service.mu.Unlock()

	delete(service.running, ruleID)

	if _, again := service.rerun[ruleID]; again {
		delete(service.rerun, ruleID)

		select {
		case service.queue <- ruleID:
			return
		default:
			service.logger.Warn("discovery queue full, dropping rerun", "rule_id", ruleID)
		}
	}

	delete(service.active, ruleID)
}

// tick scans for stale discoveries immediately and then every cfg.Tick.
func (service *DiscoveryService) tick(ctx context.Context) {
	service.scan(ctx)

	if service.cfg.Tick <= 0 {
		return
	}

	ticker := time.NewTicker(service.cfg.Tick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.scan(ctx)
		}
	}
}

// scan runs one EnqueueStale pass, logging its failure.
func (service *DiscoveryService) scan(ctx context.Context) {
	if err := service.EnqueueStale(ctx); err != nil {
		service.logger.Error("failed to enqueue stale discoveries", "error", err)
	}
}

// normalizeDiscoveredHosts lowercases, strips ports and trailing dots, and
// drops IP literals, localhost, invalid DOMAIN values and hosts covered by
// the parent domain. The result is deduplicated and sorted.
func normalizeDiscoveredHosts(parent string, raw []string) []string {
	seen := make(map[string]struct{}, len(raw))

	for _, host := range raw {
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")

		if stripped, _, err := net.SplitHostPort(host); err == nil {
			host = strings.TrimSuffix(stripped, ".")
		}

		if host == "" || host == "localhost" {
			continue
		}

		if _, err := netip.ParseAddr(host); err == nil {
			continue
		}

		if rules.Validate(rules.Rule{Type: string(domain.DomainRuleType), Value: host}) != nil {
			continue
		}

		if rules.CoversDomain(parent, host) {
			continue
		}

		seen[host] = struct{}{}
	}

	hosts := make([]string, 0, len(seen))
	for host := range seen {
		hosts = append(hosts, host)
	}

	sort.Strings(hosts)
	return hosts
}
