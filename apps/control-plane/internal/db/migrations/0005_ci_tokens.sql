-- Machine credentials for CI. Each is limited to one suite; only its SHA-256 is stored.
CREATE TABLE ci_tokens (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	suite_id UUID NOT NULL REFERENCES suites (id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	created_by TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ
);
CREATE INDEX ci_tokens_suite_idx ON ci_tokens (suite_id, created_at DESC);
