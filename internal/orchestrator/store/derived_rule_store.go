package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/domain"
	"dougdomingos.com/aegis/internal/orchestrator/infra/query"
)

const (
	queryColumnsDerivedRule = "SELECT id, rule_id, value, excluded, discovered_at FROM derived_rules"

	queryRuleValue           = "SELECT value FROM rules WHERE id = ?"
	queryInsertDerivedRule   = "INSERT INTO derived_rules (rule_id, value) VALUES (?,?)"
	queryDeleteDerivedRule   = "DELETE FROM derived_rules WHERE id = ?"
	queryListDerivedByRule   = queryColumnsDerivedRule + " WHERE rule_id = ? ORDER BY value"
	queryGetDerivedRuleByID  = queryColumnsDerivedRule + " WHERE id = ?"
	queryExcludeDerivedRule  = "UPDATE derived_rules SET excluded = 1 WHERE id = ? AND excluded = 0"
	queryDerivedRuleExcluded = "SELECT excluded FROM derived_rules WHERE id = ?"
	queryBumpPolicyByDerived = "UPDATE policies SET version = version + 1, updated_at = CURRENT_TIMESTAMP WHERE id = (SELECT r.policy_id FROM rules r JOIN derived_rules d ON d.rule_id = r.id WHERE d.id = ?)"

	queryListActiveDerivedByPolicy = "SELECT d.id, d.rule_id, d.value, d.excluded, d.discovered_at " +
		"FROM derived_rules d JOIN rules r ON r.id = d.rule_id " +
		"WHERE r.policy_id = ? AND d.excluded = 0 AND d.value NOT IN (" +
		"SELECT x.value FROM derived_rules x JOIN rules xr ON xr.id = x.rule_id " +
		"WHERE xr.policy_id = r.policy_id AND x.excluded = 1) " +
		"ORDER BY d.value, d.id"

	queryGetDiscovery  = "SELECT rule_id, status, last_run_at, last_error FROM rule_discoveries WHERE rule_id = ?"
	querySaveDiscovery = "INSERT INTO rule_discoveries (rule_id, status, last_run_at, last_error) VALUES (?,?,?,?) " +
		"ON CONFLICT(rule_id) DO UPDATE SET status = excluded.status, last_run_at = excluded.last_run_at, last_error = excluded.last_error"

	queryListStaleDiscoveries = "SELECT r.id FROM rules r " +
		"JOIN policies p ON p.id = r.policy_id " +
		"LEFT JOIN rule_discoveries d ON d.rule_id = r.id " +
		"WHERE r.type = 'DOMAIN' AND p.type = 'WHITELIST' AND (" +
		"d.rule_id IS NULL " +
		"OR (d.status = 'SUCCEEDED' AND d.last_run_at < ?) " +
		"OR (d.status = 'FAILED' AND d.last_run_at < ?) " +
		"OR (d.status = 'PENDING' AND (d.last_run_at IS NULL OR d.last_run_at < ?))) " +
		"ORDER BY r.id"
)

// DerivedRuleStore manages all database-related operations over derived rules
// and rule discoveries.
type DerivedRuleStore struct {
	db        *sql.DB
	executor  *query.QueryExecutor[domain.DerivedRule]
	discovery *query.QueryExecutor[domain.RuleDiscovery]
	ids       *query.QueryExecutor[int64]
}

// NewDerivedRuleStore creates a new DerivedRuleStore instance.
func NewDerivedRuleStore(db *sql.DB) *DerivedRuleStore {
	return &DerivedRuleStore{
		db:        db,
		executor:  query.NewQueryExecutor(db, mapRowToDerivedRule),
		discovery: query.NewQueryExecutor(db, mapRowToRuleDiscovery),
		ids:       query.NewQueryExecutor(db, mapRowToID),
	}
}

func (store *DerivedRuleStore) ReplaceForRule(ctx context.Context, ruleID int64, expectedValue string, values []string) (bool, error) {
	changed := false

	err := store.executor.WithTx(ctx, func(tx *sql.Tx) error {
		var value string
		if err := tx.QueryRowContext(ctx, queryRuleValue, ruleID).Scan(&value); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("rule with id %d not found", ruleID)
			}

			return fmt.Errorf("failed to check rule existence: %w", err)
		}

		if value != expectedValue {
			return domain.ErrRuleValueChanged
		}

		current, err := queryDerivedInTx(ctx, tx, ruleID)
		if err != nil {
			return err
		}

		wanted := make(map[string]struct{}, len(values))
		for _, value := range values {
			wanted[value] = struct{}{}
		}

		known := make(map[string]struct{}, len(current))
		for _, row := range current {
			known[row.Value] = struct{}{}

			if _, keep := wanted[row.Value]; keep || row.Excluded {
				continue
			}

			if _, err := tx.ExecContext(ctx, queryDeleteDerivedRule, row.ID); err != nil {
				return fmt.Errorf("failed to delete derived rule: %w", err)
			}

			changed = true
		}

		for value := range wanted {
			if _, present := known[value]; present {
				continue
			}

			if _, err := tx.ExecContext(ctx, queryInsertDerivedRule, ruleID, value); err != nil {
				return fmt.Errorf("failed to create derived rule: %w", err)
			}

			changed = true
		}

		if changed {
			if _, err := tx.ExecContext(ctx, queryBumpPolicyVersionByRule, ruleID); err != nil {
				return fmt.Errorf("failed to bump policy version: %w", err)
			}
		}

		return nil
	})

	if err != nil {
		return false, err
	}

	return changed, nil
}

func (store *DerivedRuleStore) ListByRule(ctx context.Context, ruleID int64) ([]domain.DerivedRule, error) {
	return store.executor.QueryMany(ctx, queryListDerivedByRule, ruleID)
}

func (store *DerivedRuleStore) ListActiveByPolicy(ctx context.Context, policyID int64) ([]domain.DerivedRule, error) {
	return store.executor.QueryMany(ctx, queryListActiveDerivedByPolicy, policyID)
}

func (store *DerivedRuleStore) GetByID(ctx context.Context, id int64) (*domain.DerivedRule, error) {
	return store.executor.QueryOne(ctx, queryGetDerivedRuleByID, id)
}

func (store *DerivedRuleStore) Exclude(ctx context.Context, id int64) error {
	return store.executor.WithTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, queryExcludeDerivedRule, id)
		if err != nil {
			return fmt.Errorf("failed to exclude derived rule: %w", err)
		}

		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to check rows affected: %w", err)
		}

		if rowsAffected == 0 {
			var excluded int
			err := tx.QueryRowContext(ctx, queryDerivedRuleExcluded, id).Scan(&excluded)
			if err == sql.ErrNoRows {
				return fmt.Errorf("derived rule with id %d not found", id)
			}

			if err != nil {
				return fmt.Errorf("failed to check derived rule: %w", err)
			}

			return nil
		}

		if _, err := tx.ExecContext(ctx, queryBumpPolicyByDerived, id); err != nil {
			return fmt.Errorf("failed to bump policy version: %w", err)
		}

		return nil
	})
}

func (store *DerivedRuleStore) GetDiscovery(ctx context.Context, ruleID int64) (*domain.RuleDiscovery, error) {
	return store.discovery.QueryOne(ctx, queryGetDiscovery, ruleID)
}

func (store *DerivedRuleStore) SaveDiscovery(ctx context.Context, discovery domain.RuleDiscovery) error {
	var lastRunAt *time.Time
	if discovery.LastRunAt != nil {
		utc := discovery.LastRunAt.UTC()
		lastRunAt = &utc
	}

	if _, err := store.discovery.Exec(ctx, querySaveDiscovery, discovery.RuleID, discovery.Status, lastRunAt, discovery.LastError); err != nil {
		return fmt.Errorf("failed to save discovery of rule %d: %w", discovery.RuleID, err)
	}

	return nil
}

func (store *DerivedRuleStore) ListStaleDiscoveries(ctx context.Context, criteria domain.StaleDiscoveryCriteria) ([]int64, error) {
	return store.ids.QueryMany(ctx, queryListStaleDiscoveries,
		criteria.SucceededBefore.UTC(), criteria.FailedBefore.UTC(), criteria.PendingBefore.UTC())
}

// queryDerivedInTx lists the derived rules of a rule within a transaction.
func queryDerivedInTx(ctx context.Context, tx *sql.Tx, ruleID int64) ([]domain.DerivedRule, error) {
	rows, err := tx.QueryContext(ctx, queryListDerivedByRule, ruleID)
	if err != nil {
		return nil, fmt.Errorf("failed to list derived rules: %w", err)
	}
	defer rows.Close()

	var result []domain.DerivedRule
	for rows.Next() {
		row, err := mapRowToDerivedRule(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("failed to map row: %w", err)
		}

		result = append(result, row)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return result, nil
}

// mapRowToDerivedRule maps a scan function to a domain.DerivedRule struct.
func mapRowToDerivedRule(scan query.ScanFunc) (domain.DerivedRule, error) {
	var derived domain.DerivedRule
	if err := scan(
		&derived.ID,
		&derived.RuleID,
		&derived.Value,
		&derived.Excluded,
		&derived.DiscoveredAt); err != nil {

		return domain.DerivedRule{}, err
	}

	return derived, nil
}

// mapRowToRuleDiscovery maps a scan function to a domain.RuleDiscovery struct.
func mapRowToRuleDiscovery(scan query.ScanFunc) (domain.RuleDiscovery, error) {
	var discovery domain.RuleDiscovery
	if err := scan(
		&discovery.RuleID,
		&discovery.Status,
		&discovery.LastRunAt,
		&discovery.LastError); err != nil {

		return domain.RuleDiscovery{}, err
	}

	return discovery, nil
}

// mapRowToID maps a scan function to a single int64 identifier.
func mapRowToID(scan query.ScanFunc) (int64, error) {
	var id int64
	if err := scan(&id); err != nil {
		return 0, err
	}

	return id, nil
}
