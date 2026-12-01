package service_test

import (
	"context"
	"sync"

	"dougdomingos.com/aegis/internal/orchestrator/service"
)

// MockDiscoverer provides a configurable implementation of
// service.Discoverer that records every discovered domain.
type MockDiscoverer struct {
	mu sync.Mutex

	// Calls holds the domains passed to Discover, in order.
	Calls []string

	// DiscoverFn, when set, produces the result of Discover.
	DiscoverFn func(ctx context.Context, domain string) ([]string, error)

	// Block, when set, makes Discover wait until it is closed or ctx ends.
	Block chan struct{}
}

var _ service.Discoverer = (*MockDiscoverer)(nil)

// Discover records the call, optionally blocks, and delegates to DiscoverFn.
func (mock *MockDiscoverer) Discover(ctx context.Context, domain string) ([]string, error) {
	mock.mu.Lock()
	mock.Calls = append(mock.Calls, domain)
	mock.mu.Unlock()

	if mock.Block != nil {
		select {
		case <-mock.Block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if mock.DiscoverFn == nil {
		return nil, nil
	}

	return mock.DiscoverFn(ctx, domain)
}

// CallCount returns the number of Discover calls so far.
func (mock *MockDiscoverer) CallCount() int {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	return len(mock.Calls)
}
