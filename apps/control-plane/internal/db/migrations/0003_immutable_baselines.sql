-- baseline_versions becomes the only record of a baseline image, and visual_baselines only points at one of its
-- rows. Until now both stored an object key, and the object behind visual_baselines was overwritten in place.

-- The active version takes over the object the pointer used, because that is the image every comparison has been
-- made against. (An earlier release ignored a failed copy to the v1 archive, so that object may not exist.)
INSERT INTO baseline_versions
	(suite_id, shard_key, version_num, s3_key, width, height, approved_by, approved_from_job_id, note, created_at)
SELECT suite_id, shard_key, current_version, s3_key, width, height, 'system', approved_from_job_id,
       'Recorded while upgrading to immutable baselines', updated_at
FROM visual_baselines
ON CONFLICT (suite_id, shard_key, version_num)
DO UPDATE SET s3_key = EXCLUDED.s3_key, width = EXCLUDED.width, height = EXCLUDED.height;

UPDATE baseline_versions v SET approved_from_job_id = NULL
WHERE approved_from_job_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM job_executions j WHERE j.id = v.approved_from_job_id);
ALTER TABLE baseline_versions ADD CONSTRAINT baseline_versions_job_fkey
	FOREIGN KEY (approved_from_job_id) REFERENCES job_executions (id) ON DELETE SET NULL;
CREATE INDEX baseline_versions_job_idx ON baseline_versions (approved_from_job_id);

ALTER TABLE visual_baselines
	DROP COLUMN s3_key,
	DROP COLUMN width,
	DROP COLUMN height,
	DROP COLUMN approved_from_job_id,
	ADD CONSTRAINT visual_baselines_current_version_fkey
		FOREIGN KEY (suite_id, shard_key, current_version)
		REFERENCES baseline_versions (suite_id, shard_key, version_num);

-- The version a job was compared with (NULL: the shard had no baseline). An approval is only valid while this
-- is still the current one.
ALTER TABLE job_executions ADD COLUMN baseline_version INTEGER;
-- Diffs that already wait for a review, and jobs running right now, stay reviewable: if the pointer has not moved since the job
-- started, the job was compared with the version that is still current.
UPDATE job_executions j SET baseline_version = b.current_version
FROM visual_baselines b
WHERE b.suite_id = j.suite_id AND b.shard_key = j.shard_key
  AND j.status IN ('visual_diff', 'running') AND j.started_at > b.updated_at;
