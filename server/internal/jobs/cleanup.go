package jobs

import (
	"time"

	"github.com/pocketbase/dbx"
)

const (
	keepDone   = 7 * 24 * time.Hour
	keepFailed = 30 * 24 * time.Hour
)

// Cleanup deletes finished jobs: done after 7 days, failed and cancelled after 30. Each lane
// keeps its latest success, because Broken compares older failures with it.
func (q *Queue) Cleanup() error {
	_, err := exec(q.app, `DELETE FROM jobs WHERE
			(state = 'done' AND updated < {:done} AND NOT (lastError = '' AND updated = (
				SELECT MAX(d.updated) FROM jobs d WHERE d.lane = jobs.lane AND d.state = 'done' AND d.lastError = '')))
			OR (state IN ('failed', 'cancelled') AND updated < {:failed})`,
		dbx.Params{"done": stamp(q.Now().Add(-keepDone)), "failed": stamp(q.Now().Add(-keepFailed))})
	return err
}
