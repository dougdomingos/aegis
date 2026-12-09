package handler

import (
	"context"
	"net/http"
	"strconv"

	"dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api/utils"
	"github.com/go-chi/chi/v5"
)

// DerivedRuleServiceInterface declares the methods provided by
// DerivedRuleService implementations.
type DerivedRuleServiceInterface interface {
	ListDerivedRules(ctx context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error)
	ExcludeDerivedRule(ctx context.Context, p schemas.ExcludeDerivedRuleSchema) error
	TriggerDiscovery(ctx context.Context, p schemas.TriggerDiscoverySchema) error
}

// DerivedRuleHandler implements the methods that map HTTP requests into
// operations over the hostnames discovered for a rule.
type DerivedRuleHandler struct {
	service DerivedRuleServiceInterface
}

// NewDerivedRuleHandler creates a new DerivedRuleHandler instance.
func NewDerivedRuleHandler(s DerivedRuleServiceInterface) *DerivedRuleHandler {
	return &DerivedRuleHandler{service: s}
}

// RegisterRoutes registers the derived rule routes into the provided router.
func (handler *DerivedRuleHandler) RegisterRoutes(r chi.Router) {
	r.Get("/policies/{policyID}/rules/{ruleID}/derived", handler.List)
	r.Delete("/policies/{policyID}/rules/{ruleID}/derived/{derivedID}", handler.Exclude)
	r.Post("/policies/{policyID}/rules/{ruleID}/discover", handler.Trigger)
}

// List returns the discovery state and the derived rules of a rule.
//
//	@Summary List derived rules of a rule
//	@Tags Rules
//	@ID listDerivedRules
//	@Param policyID path int true "Policy ID"
//	@Param ruleID path int true "Rule ID"
//	@Success 200 {object} schemas.DerivedRulesOutputSchema
//	@Failure 400,404,409 {object} utils.ErrorResponse
//	@Security BearerAuth
//	@Router /policies/{policyID}/rules/{ruleID}/derived [get]
func (handler *DerivedRuleHandler) List(w http.ResponseWriter, r *http.Request) {
	policyID, ruleID, ok := parseScopedRuleID(w, r)
	if !ok {
		return
	}

	res, err := handler.service.ListDerivedRules(r.Context(), schemas.ListDerivedRulesSchema{
		PolicyID: policyID,
		RuleID:   ruleID,
	})
	if err != nil {
		utils.MapByError(w, err, derivedRuleErrorStatuses())
		return
	}

	utils.EncodeToJSON(w, http.StatusOK, res)
}

// Exclude removes a derived rule from enforcement.
//
//	@Summary Exclude derived rule
//	@Tags Rules
//	@ID excludeDerivedRule
//	@Param policyID path int true "Policy ID"
//	@Param ruleID path int true "Rule ID"
//	@Param derivedID path int true "Derived rule ID"
//	@Success 204
//	@Failure 400,404,409 {object} utils.ErrorResponse
//	@Security BearerAuth
//	@Router /policies/{policyID}/rules/{ruleID}/derived/{derivedID} [delete]
func (handler *DerivedRuleHandler) Exclude(w http.ResponseWriter, r *http.Request) {
	policyID, ruleID, ok := parseScopedRuleID(w, r)
	if !ok {
		return
	}

	derivedID, ok := parseDerivedRuleID(w, r, "derivedID")
	if !ok {
		return
	}

	err := handler.service.ExcludeDerivedRule(r.Context(), schemas.ExcludeDerivedRuleSchema{
		PolicyID: policyID,
		RuleID:   ruleID,
		ID:       derivedID,
	})
	if err != nil {
		utils.MapByError(w, err, derivedRuleErrorStatuses())
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Trigger queues a discovery run for a rule.
//
//	@Summary Trigger discovery of a rule
//	@Tags Rules
//	@ID triggerDiscovery
//	@Param policyID path int true "Policy ID"
//	@Param ruleID path int true "Rule ID"
//	@Success 202
//	@Failure 400,404,409,503 {object} utils.ErrorResponse
//	@Security BearerAuth
//	@Router /policies/{policyID}/rules/{ruleID}/discover [post]
func (handler *DerivedRuleHandler) Trigger(w http.ResponseWriter, r *http.Request) {
	policyID, ruleID, ok := parseScopedRuleID(w, r)
	if !ok {
		return
	}

	err := handler.service.TriggerDiscovery(r.Context(), schemas.TriggerDiscoverySchema{
		PolicyID: policyID,
		RuleID:   ruleID,
	})
	if err != nil {
		utils.MapByError(w, err, derivedRuleErrorStatuses())
		return
	}

	w.WriteHeader(http.StatusAccepted)
}

// parseDerivedRuleID decodes the named URL parameter into a derived rule ID.
// If the parameter is not a valid number, it writes an HTTP 400 Bad Request
// and returns false.
func parseDerivedRuleID(w http.ResponseWriter, r *http.Request, paramName string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, paramName), 10, 64)
	if err != nil {
		utils.EmitError(w, "invalid derived rule id", http.StatusBadRequest)
		return 0, false
	}

	return id, true
}

// derivedRuleErrorStatuses maps the domain errors of the derived rule
// operations into their HTTP status codes.
func derivedRuleErrorStatuses() map[error]int {
	return map[error]int{
		errors.ErrPolicyNotFound:         http.StatusNotFound,
		errors.ErrRuleNotFound:           http.StatusNotFound,
		errors.ErrDerivedRuleNotFound:    http.StatusNotFound,
		errors.ErrDiscoveryNotApplicable: http.StatusConflict,
		errors.ErrDiscoveryDisabled:      http.StatusServiceUnavailable,
	}
}
