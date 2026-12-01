package handler_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	apiErrors "dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api/handler"
	"dougdomingos.com/aegis/internal/orchestrator/domain"
)

// ============================================================================
// ListDerivedRules (GET /policies/{policyID}/rules/{ruleID}/derived)
// ============================================================================

func TestDerivedRuleHandler_List_WithResult_Returns200(t *testing.T) {
	mock := &mockDerivedRuleService{
		listFn: func(_ context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
			return &schemas.DerivedRulesOutputSchema{
				RuleID:  int64(p.RuleID),
				Status:  domain.DiscoveryPending,
				Domains: []schemas.DerivedRuleOutputSchema{},
			}, nil
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodGet, "/policies/1/rules/2/derived", nil)
	assertStatusCode(t, rec, http.StatusOK)
}

func TestDerivedRuleHandler_List_WithRuleNotFound_Returns404(t *testing.T) {
	mock := &mockDerivedRuleService{
		listFn: func(_ context.Context, _ schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
			return nil, apiErrors.ErrRuleNotFound
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodGet, "/policies/1/rules/9999/derived", nil)
	assertStatusCode(t, rec, http.StatusNotFound)
}

func TestDerivedRuleHandler_List_WithNotApplicable_Returns409(t *testing.T) {
	mock := &mockDerivedRuleService{
		listFn: func(_ context.Context, _ schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
			return nil, apiErrors.ErrDiscoveryNotApplicable
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodGet, "/policies/1/rules/2/derived", nil)
	assertStatusCode(t, rec, http.StatusConflict)
}

func TestDerivedRuleHandler_List_WithInvalidRuleID_Returns400(t *testing.T) {
	mock := &mockDerivedRuleService{
		listFn: func(_ context.Context, _ schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
			return nil, nil
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodGet, "/policies/1/rules/abc/derived", nil)
	assertStatusCode(t, rec, http.StatusBadRequest)
}

// ============================================================================
// ExcludeDerivedRule (DELETE /policies/{policyID}/rules/{ruleID}/derived/{derivedID})
// ============================================================================

func TestDerivedRuleHandler_Exclude_WithSuccess_Returns204(t *testing.T) {
	mock := &mockDerivedRuleService{
		excludeFn: func(_ context.Context, _ schemas.ExcludeDerivedRuleSchema) error {
			return nil
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodDelete, "/policies/1/rules/2/derived/3", nil)
	assertStatusCode(t, rec, http.StatusNoContent)
}

func TestDerivedRuleHandler_Exclude_WithDerivedNotFound_Returns404(t *testing.T) {
	mock := &mockDerivedRuleService{
		excludeFn: func(_ context.Context, _ schemas.ExcludeDerivedRuleSchema) error {
			return apiErrors.ErrDerivedRuleNotFound
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodDelete, "/policies/1/rules/2/derived/9999", nil)
	assertStatusCode(t, rec, http.StatusNotFound)
}

func TestDerivedRuleHandler_Exclude_WithInvalidDerivedID_Returns400(t *testing.T) {
	mock := &mockDerivedRuleService{
		excludeFn: func(_ context.Context, _ schemas.ExcludeDerivedRuleSchema) error {
			return nil
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodDelete, "/policies/1/rules/2/derived/abc", nil)
	assertStatusCode(t, rec, http.StatusBadRequest)
}

// ============================================================================
// TriggerDiscovery (POST /policies/{policyID}/rules/{ruleID}/discover)
// ============================================================================

func TestDerivedRuleHandler_Trigger_WithSuccess_Returns202(t *testing.T) {
	mock := &mockDerivedRuleService{
		triggerFn: func(_ context.Context, _ schemas.TriggerDiscoverySchema) error {
			return nil
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodPost, "/policies/1/rules/2/discover", nil)
	assertStatusCode(t, rec, http.StatusAccepted)
}

func TestDerivedRuleHandler_Trigger_WithDisabled_Returns503(t *testing.T) {
	mock := &mockDerivedRuleService{
		triggerFn: func(_ context.Context, _ schemas.TriggerDiscoverySchema) error {
			return apiErrors.ErrDiscoveryDisabled
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodPost, "/policies/1/rules/2/discover", nil)
	assertStatusCode(t, rec, http.StatusServiceUnavailable)
}

func TestDerivedRuleHandler_Trigger_WithNotApplicable_Returns409(t *testing.T) {
	mock := &mockDerivedRuleService{
		triggerFn: func(_ context.Context, _ schemas.TriggerDiscoverySchema) error {
			return apiErrors.ErrDiscoveryNotApplicable
		},
	}

	rec := performRequest(t, setupDerivedRuleRouter(t, mock), http.MethodPost, "/policies/1/rules/2/discover", nil)
	assertStatusCode(t, rec, http.StatusConflict)
}

// ============================================================================
// Helpers
// ============================================================================

// setupDerivedRuleRouter builds a chi router with the derived rule routes
// registered alongside the rule routes, as the real wiring does.
func setupDerivedRuleRouter(t *testing.T, svc handler.DerivedRuleServiceInterface) *chi.Mux {
	t.Helper()

	r := chi.NewRouter()
	handler.NewRuleHandler(&mockRuleService{}).RegisterRoutes(r)
	handler.NewDerivedRuleHandler(svc).RegisterRoutes(r)

	return r
}
