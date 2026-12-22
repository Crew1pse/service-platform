package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Position requirements are ordered: position one remains the lead. Existing
// V22 requests and historical assignments retain their original category.
func migrateCrewPositions(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS required_skills text[];
UPDATE crew_requests SET required_skills=array_fill(skill,ARRAY[crew_size]) WHERE required_skills IS NULL;
ALTER TABLE crew_requests ALTER COLUMN required_skills SET NOT NULL;
ALTER TABLE crew_requests DROP CONSTRAINT IF EXISTS crew_position_requirements_check;
ALTER TABLE crew_requests ADD CONSTRAINT crew_position_requirements_check CHECK (
 array_ndims(required_skills)=1 AND array_lower(required_skills,1)=1
 AND cardinality(required_skills)=crew_size AND required_skills[1]=skill
 AND array_position(required_skills,NULL) IS NULL
 AND required_skills <@ ARRAY['general','plumbing','electrical','cleaning']::text[]
);
ALTER TABLE crew_slots ADD COLUMN IF NOT EXISTS required_skill text;
UPDATE crew_slots cs SET required_skill=r.required_skills[cs.position]
 FROM crew_attempts ca JOIN crew_requests r ON r.id=ca.request_id
 WHERE ca.id=cs.attempt_id AND cs.required_skill IS NULL;
ALTER TABLE crew_slots ALTER COLUMN required_skill SET NOT NULL;
ALTER TABLE crew_slots DROP CONSTRAINT IF EXISTS crew_slot_required_skill_check;
ALTER TABLE crew_slots ADD CONSTRAINT crew_slot_required_skill_check
 CHECK(required_skill IN ('general','plumbing','electrical','cleaning'));
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS auto_match boolean NOT NULL DEFAULT false;
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS match_attempts integer NOT NULL DEFAULT 0 CHECK(match_attempts>=0);
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS last_match_attempt timestamptz;
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS next_match_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE crew_requests ADD COLUMN IF NOT EXISTS match_state text NOT NULL DEFAULT 'idle'
 CHECK(match_state IN ('idle','searching','no_match','unavailable','stale','offered','window_closed'));
ALTER TABLE crew_attempts ADD COLUMN IF NOT EXISTS release_cause text NOT NULL DEFAULT '';
ALTER TABLE crew_attempts ADD COLUMN IF NOT EXISTS late_at timestamptz;
CREATE INDEX IF NOT EXISTS crew_auto_queue_idx ON crew_requests(next_match_at,id)
 WHERE auto_match AND status='requested';
CREATE INDEX IF NOT EXISTS crew_attempt_late_idx ON crew_attempts(planned_start,id)
 WHERE status='confirmed' AND late_at IS NULL;
CREATE INDEX IF NOT EXISTS crew_request_deadline_idx ON crew_requests(window_end,id)
 WHERE status='requested';
`)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
