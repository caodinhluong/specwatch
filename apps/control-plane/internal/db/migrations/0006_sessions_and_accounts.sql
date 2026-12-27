-- One row per signed-in browser. Deleting the row ends the session at once. The refresh token carries the
-- generation it was issued for; using an older one means the token was copied.
CREATE TABLE sessions (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	generation INTEGER NOT NULL DEFAULT 1,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	rotated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);

-- An invited user has an empty password_hash until they choose a password.
ALTER TABLE users ADD COLUMN disabled_at TIMESTAMPTZ, ADD COLUMN last_login_at TIMESTAMPTZ;

-- One-time links with which a user sets a password: after an invitation, or when they forgot the old one.
-- A user has at most one; a new link replaces it.
CREATE TABLE password_links (
	user_id UUID PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at TIMESTAMPTZ NOT NULL
);
