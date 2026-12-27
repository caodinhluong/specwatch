-- Every decision a reviewer takes on a visual diff. The latest row is the one in force.
CREATE TABLE job_reviews (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	job_id UUID NOT NULL REFERENCES job_executions (id) ON DELETE CASCADE,
	decision TEXT NOT NULL CHECK (decision IN ('approved', 'rejected')),
	reviewer_email TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX job_reviews_job_idx ON job_reviews (job_id, id DESC);
