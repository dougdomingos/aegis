CREATE TABLE IF NOT EXISTS rule_discoveries (
	rule_id INTEGER PRIMARY KEY REFERENCES rules(id) ON DELETE CASCADE,
	status TEXT NOT NULL,            -- PENDING | SUCCEEDED | FAILED
	last_run_at DATETIME,
	last_error TEXT
);
