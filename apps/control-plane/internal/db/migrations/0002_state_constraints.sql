-- Status and role columns were free text, so a typo or an old worker could store a value no code understands.
-- Rows that already hold one are mapped to the safe choice first; otherwise the upgrade itself would fail.
UPDATE job_executions
SET status = 'failed', error_message = 'Unknown job status "' || status || '" recorded by an earlier release'
WHERE status NOT IN ('queued', 'running', 'passed', 'failed', 'visual_diff', 'cancelled');
UPDATE runs SET status = 'failed', finished_at = COALESCE(finished_at, NOW())
WHERE status NOT IN ('queued', 'running', 'passed', 'failed', 'cancelled');
-- A run kept open only by such a job would now never be rolled up, because nothing is left to finish it.
UPDATE runs r
SET status = CASE WHEN c.failed > 0 THEN 'failed' ELSE 'passed' END, finished_at = NOW(),
    passed_jobs = c.passed, failed_jobs = c.failed, visual_diffs_count = c.diffs
FROM (
	SELECT run_id, COUNT(*) AS jobs,
	       COUNT(*) FILTER (WHERE status = 'passed') AS passed,
	       COUNT(*) FILTER (WHERE status IN ('failed', 'visual_diff')) AS failed,
	       COUNT(*) FILTER (WHERE status = 'visual_diff') AS diffs
	FROM job_executions GROUP BY run_id
	HAVING bool_and(status IN ('passed', 'failed', 'visual_diff'))
) c
WHERE c.run_id = r.id AND r.status IN ('queued', 'running') AND c.jobs >= r.total_jobs;
UPDATE users SET role = 'viewer' WHERE role NOT IN ('viewer', 'reviewer', 'admin', 'owner');
UPDATE suites SET webhook_format = 'generic' WHERE webhook_format NOT IN ('generic', 'slack', 'discord');
UPDATE webhook_deliveries SET status = 'failed' WHERE status NOT IN ('delivered', 'failed');

ALTER TABLE job_executions ADD CONSTRAINT job_executions_status_check
	CHECK (status IN ('queued', 'running', 'passed', 'failed', 'visual_diff', 'cancelled'));
ALTER TABLE runs ADD CONSTRAINT runs_status_check
	CHECK (status IN ('queued', 'running', 'passed', 'failed', 'cancelled'));
ALTER TABLE users ADD CONSTRAINT users_role_check
	CHECK (role IN ('viewer', 'reviewer', 'admin', 'owner'));
ALTER TABLE suites ADD CONSTRAINT suites_webhook_format_check
	CHECK (webhook_format IN ('generic', 'slack', 'discord'));
ALTER TABLE webhook_deliveries ADD CONSTRAINT webhook_deliveries_status_check
	CHECK (status IN ('delivered', 'failed'));
