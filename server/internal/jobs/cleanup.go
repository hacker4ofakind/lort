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
//
// The latest successes are read once, first: looking them up for every old row would hold up all
// other writes for seconds after a big changelog.
func (q *Queue) Cleanup() error {
	var latest []struct {
		ID      string `db:"id"`
		Updated string `db:"updated"`
	}
	// With MAX, SQLite takes the other columns from the row that holds it.
	err := q.app.DB().NewQuery(`SELECT id, MAX(updated) AS updated FROM jobs WHERE state = 'done' AND lastError = '' GROUP BY lane`).All(&latest)
	if err != nil {
		return err
	}
	keep := make([]any, len(latest))
	for i, r := range latest {
		keep[i] = r.ID
	}
	old := func(d time.Duration) string { return stamp(q.Now().Add(-d)).String() }
	_, err = q.app.NonconcurrentDB().Delete("jobs", dbx.Or(
		dbx.And(dbx.HashExp{"state": "done"}, dbx.NewExp("updated < {:done}", dbx.Params{"done": old(keepDone)}), dbx.NotIn("id", keep...)),
		dbx.And(dbx.In("state", "failed", "cancelled"), dbx.NewExp("updated < {:failed}", dbx.Params{"failed": old(keepFailed)})),
	)).Execute()
	return err
}
