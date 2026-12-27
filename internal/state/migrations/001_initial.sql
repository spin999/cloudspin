CREATE TABLE project (
	id INTEGER PRIMARY KEY,
	account_id TEXT NOT NULL,
	project TEXT NOT NULL,
	environment TEXT NOT NULL,
	region TEXT NOT NULL DEFAULT '',
	live_release_id TEXT NOT NULL DEFAULT '',
	last_infrastructure_change_at TEXT NOT NULL DEFAULT '',
	last_export_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE deployments (
	deployment_id TEXT PRIMARY KEY,
	operation TEXT NOT NULL,
	state TEXT NOT NULL,
	settled INTEGER NOT NULL,
	plan_id TEXT NOT NULL DEFAULT '',
	release_id TEXT NOT NULL DEFAULT '',
	previous_release_id TEXT NOT NULL DEFAULT '',
	repository TEXT NOT NULL DEFAULT '',
	branch TEXT NOT NULL DEFAULT '',
	commit_sha TEXT NOT NULL DEFAULT '',
	build_fingerprint TEXT NOT NULL DEFAULT '',
	artifact_checksum TEXT NOT NULL DEFAULT '',
	plan_hash TEXT NOT NULL DEFAULT '',
	approval_id TEXT NOT NULL DEFAULT '',
	approval_method TEXT NOT NULL DEFAULT '',
	approved_at TEXT NOT NULL DEFAULT '',
	cli_version TEXT NOT NULL DEFAULT '',
	module_version TEXT NOT NULL DEFAULT '',
	opentofu_version TEXT NOT NULL DEFAULT '',
	pull_request_url TEXT NOT NULL DEFAULT '',
	failure TEXT NOT NULL DEFAULT '',
	verification TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX deployments_state ON deployments (state);

CREATE TABLE deployment_stages (
	deployment_id TEXT NOT NULL REFERENCES deployments (deployment_id),
	seq INTEGER NOT NULL,
	state TEXT NOT NULL,
	entered_at TEXT NOT NULL,
	PRIMARY KEY (deployment_id, seq)
);

CREATE TABLE releases (
	release_id TEXT PRIMARY KEY,
	deployment_id TEXT NOT NULL,
	branch TEXT NOT NULL,
	commit_sha TEXT NOT NULL,
	build_fingerprint TEXT NOT NULL,
	artifact_checksum TEXT NOT NULL,
	published_at TEXT NOT NULL,
	verified_at TEXT NOT NULL DEFAULT '',
	rolled_back INTEGER NOT NULL DEFAULT 0,
	retained INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE plans (
	plan_id TEXT PRIMARY KEY,
	deployment_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	plan TEXT NOT NULL,
	plan_hash TEXT NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);

CREATE INDEX plans_deployment ON plans (deployment_id);

CREATE TABLE approval_requests (
	request_id TEXT PRIMARY KEY,
	action TEXT NOT NULL,
	request TEXT NOT NULL,
	subject_hash TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE approvals (
	approval_id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL REFERENCES approval_requests (request_id),
	subject_hash TEXT NOT NULL,
	method TEXT NOT NULL,
	approved_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	used_at TEXT
);

CREATE TABLE log_lines (
	deployment_id TEXT NOT NULL REFERENCES deployments (deployment_id),
	seq INTEGER NOT NULL,
	at TEXT NOT NULL,
	stage TEXT NOT NULL,
	text TEXT NOT NULL,
	PRIMARY KEY (deployment_id, seq)
);

CREATE TABLE audit (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	at TEXT NOT NULL,
	deployment_id TEXT NOT NULL,
	action TEXT NOT NULL,
	details TEXT NOT NULL
);
