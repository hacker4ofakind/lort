// Package jobs is Lort's durable job queue: rows in the jobs collection, polled every second,
// with one worker per lane so a slow kind of work can't hold up another.
//
// Delivery is at least once: a crash between doing the work and saving "done" does it again.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

const (
	pollEvery = time.Second
	// lastTry is how long before a job expires its final try runs, when the next retry would
	// land after the expiry.
	lastTry = 5 * time.Minute
	// repeatDelay puts a job that paused its lane twice running just behind everything else
	// that is due when the pause ends, whatever its priority, so one job can't hold the lane.
	repeatDelay = 5 * time.Second
	maxError    = 500

	// Expired is the lastError of a job that waited past its expiry.
	Expired = "expired"
)

// Job is what a handler gets. Attempts counts the failed tries so far.
type Job struct {
	ID, Kind, Key string
	Payload       json.RawMessage
	Attempts      int
}

// Spec describes a job to add. Payloads hold record ids, never tokens, addresses or rendered
// text. A zero RunAt means now, a zero ExpiresAt means never. Lower priorities run first.
type Spec struct {
	Kind, Key        string
	Payload          any
	Priority         int
	RunAt, ExpiresAt time.Time
	Scope            string // optional accounting scope for a success recorded outside the queue
}

// Handler runs one kind of job. It is called outside any transaction. After a failure the job
// waits Backoff[n] before retry n, and fails for good once Backoff is used up.
type Handler struct {
	Lane    string
	Run     func(ctx context.Context, j Job) error
	Backoff []time.Duration
}

// Pause is an error that holds the whole lane for For, because the next job would fail the same
// way. The job goes back in the queue, using an attempt only when CountAttempt is set.
type Pause struct {
	For          time.Duration
	Reason       string
	CountAttempt bool
	Err          error
}

func (p Pause) Error() string { return errText(p.Err, p.Reason) }
func (p Pause) Unwrap() error { return p.Err }

// Limit is an error that fails the job for good sooner than Backoff would: after MaxAttempts tries.
// OwnFault says the failure is this job's alone (a dead address, say), so it counts neither in
// FailedLastHour nor in Broken.
type Limit struct {
	MaxAttempts int
	OwnFault    bool
	Err         error
}

func (l Limit) Error() string { return errText(l.Err, "failed") }
func (l Limit) Unwrap() error { return l.Err }

// Hold is an error that keeps the lane's jobs of priority From and higher numbers waiting until
// Until, while more urgent ones go on. The job goes back in its old place, with no attempt used.
type Hold struct {
	Until  time.Time
	From   int
	Reason string
}

func (h Hold) Error() string { return errText(nil, h.Reason) }

// Skip is an error that ends the job as done without its work having happened, because it is no
// longer needed. It doesn't count as a success for Broken.
type Skip struct{ Reason string }

func (s Skip) Error() string { return s.Reason }

func errText(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	return err.Error()
}

// LaneStatus is how a lane is doing.
type LaneStatus struct {
	Waiting        int // queued and not expired
	PausedUntil    time.Time
	PauseReason    string // "" when the lane isn't paused
	FailedLastHour int    // failed attempts, since the last start or Reset
	HeldUntil      time.Time
	HoldReason     string // "" when nothing is held
}

// lane is a lane's in-memory state, guarded by Queue.mu. A restart forgets it, which costs one
// refused try.
type lane struct {
	pausedUntil time.Time
	reason      string
	pausedBy    string // the job that caused the latest pause
	held        Hold
	failures    []time.Time
	resets      int // counts Reset calls, so a try that began before one can't pause the lane again
}

// Queue runs jobs. Register every handler before Start.
type Queue struct {
	// Now is the clock; tests replace it.
	Now func() time.Time

	app      core.App
	handlers map[string]Handler
	mu       sync.Mutex
	lanes    map[string]*lane
	stop     chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	workers  sync.WaitGroup
}

func New(app core.App) *Queue {
	ctx, cancel := context.WithCancel(context.Background())
	return &Queue{Now: time.Now, app: app, handlers: map[string]Handler{}, lanes: map[string]*lane{},
		stop: make(chan struct{}), ctx: ctx, cancel: cancel}
}

// Handle registers the handler for a kind of job.
func (q *Queue) Handle(kind string, h Handler) {
	q.handlers[kind] = h
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lanes[h.Lane] == nil {
		q.lanes[h.Lane] = &lane{}
	}
}

func stamp(t time.Time) types.DateTime {
	if t.IsZero() {
		return types.DateTime{}
	}
	d, _ := types.ParseDateTime(t.UTC())
	return d
}

func (q *Queue) now() types.DateTime { return stamp(q.Now()) }

// exec runs raw SQL on the jobs table and says how many rows it changed. Raw writes skip
// PocketBase's hooks, so every statement sets updated itself, and every time is bound as a
// types.DateTime: PocketBase stores dates as text in its own format.
func exec(app core.App, sql string, p dbx.Params) (int, error) {
	res, err := app.NonconcurrentDB().NewQuery(sql).Bind(p).Execute()
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// Enqueue adds a job and returns its id. Pass a transaction's app to commit or roll the job back
// with its cause.
func (q *Queue) Enqueue(app core.App, s Spec) (string, error) {
	h, ok := q.handlers[s.Kind]
	if !ok {
		return "", fmt.Errorf("jobs: no handler for %q", s.Kind)
	}
	return q.insert(app, h.Lane, "queued", s)
}

func (q *Queue) insert(app core.App, lane, state string, s Spec) (string, error) {
	payload, err := encode(s.Payload)
	if err != nil {
		return "", err
	}
	if s.RunAt.IsZero() {
		s.RunAt = q.Now()
	}
	id := core.GenerateDefaultRandomId()
	_, err = exec(app, `INSERT INTO jobs (id, kind, lane, [[key]], payload, priority, runAt, expiresAt, attempts, state, lastError, created, updated, scope)
		VALUES ({:id}, {:kind}, {:lane}, {:key}, {:payload}, {:priority}, {:runAt}, {:expiresAt}, 0, {:state}, '', {:now}, {:now}, {:scope})`,
		dbx.Params{"id": id, "kind": s.Kind, "lane": lane, "key": s.Key, "payload": payload, "priority": s.Priority,
			"runAt": stamp(s.RunAt), "expiresAt": stamp(s.ExpiresAt), "state": state, "now": q.now(), "scope": s.Scope})
	return id, err
}

func encode(payload any) (string, error) {
	if payload == nil {
		return "{}", nil
	}
	b, err := json.Marshal(payload)
	return string(b), err
}

// EnqueueOnce keeps at most one unfinished job per key. If one is queued or running it gets s's
// payload, run time (now by default) and expiry instead of another being added. Otherwise a job
// is added, unless one with the same key was created within cooldown.
func (q *Queue) EnqueueOnce(app core.App, s Spec, cooldown time.Duration) (added bool, err error) {
	if s.Key == "" {
		return false, errors.New("jobs: EnqueueOnce needs a key")
	}
	runAt := s.RunAt
	if runAt.IsZero() {
		runAt = q.Now()
	}
	err = app.RunInTransaction(func(tx core.App) error {
		payload, err := encode(s.Payload)
		if err != nil {
			return err
		}
		moved, err := exec(tx, `UPDATE jobs SET payload = {:payload}, runAt = {:runAt}, expiresAt = {:expiresAt}, updated = {:now}
			WHERE [[key]] = {:key} AND state IN ('queued', 'running')`,
			dbx.Params{"payload": payload, "runAt": stamp(runAt), "expiresAt": stamp(s.ExpiresAt), "now": q.now(), "key": s.Key})
		if err != nil || moved > 0 {
			return err
		}
		if cooldown > 0 {
			recent, err := q.CountSince(tx, dbx.HashExp{"key": s.Key}, cooldown)
			if err != nil || recent > 0 {
				return err
			}
		}
		_, err = q.Enqueue(tx, s)
		added = err == nil
		return err
	})
	return added && err == nil, err
}

// CountSince counts the jobs matching where that were created within the last d, whatever became
// of them, except cancelled ones.
func (q *Queue) CountSince(app core.App, where dbx.HashExp, d time.Duration) (int, error) {
	var n int
	err := app.DB().Select("COUNT(*)").From("jobs").Where(where).
		AndWhere(dbx.NewExp("state != 'cancelled' AND created > {:since}", dbx.Params{"since": stamp(q.Now().Add(-d))})).
		Row(&n)
	return n, err
}

// HasWaiting reports whether a job with this key is queued or running.
func (q *Queue) HasWaiting(app core.App, key string) (bool, error) {
	var n int
	err := app.DB().Select("COUNT(*)").From("jobs").Where(dbx.HashExp{"key": key, "state": []any{"queued", "running"}}).Row(&n)
	return n > 0, err
}

// Superseded reports whether another job with the same key was enqueued after this one.
// Enqueue order is independent of when either job was claimed or retried.
func (q *Queue) Superseded(app core.App, j Job) (bool, error) {
	var n int
	err := app.DB().Select("COUNT(*)").From("jobs").Where(dbx.HashExp{"key": j.Key}).
		AndWhere(dbx.NewExp("rowid > (SELECT rowid FROM jobs WHERE id = {:id})", dbx.Params{"id": j.ID})).Row(&n)
	return n > 0, err
}

// CancelKey cancels the queued jobs with this key. A job already running finishes.
func (q *Queue) CancelKey(app core.App, key string) (int, error) {
	return exec(app, `UPDATE jobs SET state = 'cancelled', updated = {:now} WHERE state = 'queued' AND [[key]] = {:key}`,
		dbx.Params{"now": q.now(), "key": key})
}

// CancelPrefix cancels the queued jobs whose key starts with prefix. Jobs already running finish.
// It matches a range of keys, so the index is used and "_" in an id is no wildcard.
func (q *Queue) CancelPrefix(app core.App, prefix string) (int, error) {
	if prefix == "" {
		return 0, errors.New("jobs: CancelPrefix needs a prefix")
	}
	last := len(prefix) - 1
	end := prefix[:last] + string(rune(prefix[last]+1)) // every prefix ends in ":"
	return exec(app, `UPDATE jobs SET state = 'cancelled', updated = {:now} WHERE state = 'queued' AND [[key]] >= {:from} AND [[key]] < {:end}`,
		dbx.Params{"now": q.now(), "from": prefix, "end": end})
}

// CancelLane cancels every queued and running job in a lane. A try already under way finishes,
// and is saved if it ends the job, but it is never queued again.
func (q *Queue) CancelLane(app core.App, lane string) (int, error) {
	return exec(app, `UPDATE jobs SET state = 'cancelled', updated = {:now} WHERE state IN ('queued', 'running') AND lane = {:lane}`,
		dbx.Params{"now": q.now(), "lane": lane})
}

// Reset clears a lane's pause, hold and failure count. With retryNow, jobs waiting for a retry or for
// the pause to end run at once. Jobs scheduled for later that were never tried keep their time.
func (q *Queue) Reset(name string, retryNow bool) error {
	q.mu.Lock()
	if l := q.lanes[name]; l != nil {
		*l = lane{resets: l.resets + 1}
	}
	q.mu.Unlock()
	if !retryNow {
		return nil
	}
	_, err := exec(q.app, `UPDATE jobs SET runAt = {:now}, updated = {:now}
		WHERE state = 'queued' AND lane = {:lane} AND runAt > {:now} AND (attempts > 0 OR lastError != '')`,
		dbx.Params{"now": q.now(), "lane": name})
	return err
}

// Lane reports how a lane is doing.
func (q *Queue) Lane(name string) LaneStatus {
	var st LaneStatus
	if err := q.app.DB().NewQuery(`SELECT COUNT(*) FROM jobs WHERE state = 'queued' AND lane = {:lane} AND (expiresAt = '' OR expiresAt > {:now})`).
		Bind(dbx.Params{"lane": name, "now": q.now()}).Row(&st.Waiting); err != nil {
		log.Printf("Couldn't count the waiting %s jobs: %v", name, err)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	l := q.lanes[name]
	if l == nil {
		return st
	}
	now := q.Now()
	if now.Before(l.pausedUntil) {
		st.PausedUntil, st.PauseReason = l.pausedUntil, l.reason
	}
	if now.Before(l.held.Until) {
		st.HeldUntil, st.HoldReason = l.held.Until, l.held.Reason
	}
	l.failures = slices.DeleteFunc(l.failures, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	st.FailedLastHour = len(l.failures)
	return st
}

// Broken reports whether a job in the lane failed for good (not by expiring, and not by its own
// fault) and none has succeeded since. It reads the table, so it survives a restart.
func (q *Queue) Broken(name string) (bool, error) {
	var broken bool
	err := q.app.DB().NewQuery(`SELECT EXISTS (
			SELECT 1 FROM jobs WHERE lane = {:lane} AND state = 'failed' AND lastError != {:expired} AND ownFault = FALSE
			AND updated > COALESCE((SELECT MAX(updated) FROM jobs WHERE lane = {:lane} AND state = 'done' AND lastError = ''), ''))`).
		Bind(dbx.Params{"lane": name, "expired": Expired}).Row(&broken)
	return broken, err
}

// RecordDone notes a success in the lane that didn't go through the queue, so Broken clears.
func (q *Queue) RecordDone(app core.App, lane string, spec Spec) error {
	_, err := q.insert(app, lane, "done", spec)
	return err
}

// SetScope records which account does the work, without changing the job's run or finish time.
func (q *Queue) SetScope(id, scope string) error {
	_, err := exec(q.app, `UPDATE jobs SET scope = {:scope} WHERE id = {:id}`, dbx.Params{"id": id, "scope": scope})
	return err
}

// Start puts jobs a crash left running back in the queue, then runs one worker per lane.
func (q *Queue) Start() {
	if err := q.recover(); err != nil {
		log.Printf("Couldn't pick up the jobs that were running before the restart: %v", err)
	}
	for _, name := range q.laneNames() {
		q.workers.Go(func() {
			tick := time.NewTicker(pollEvery)
			defer tick.Stop()
			for {
				q.drain(name)
				select {
				case <-q.stop:
					return
				case <-tick.C:
				}
			}
		})
	}
}

func (q *Queue) recover() error {
	_, err := exec(q.app, `UPDATE jobs SET state = 'queued', updated = {:now} WHERE state = 'running'`, dbx.Params{"now": q.now()})
	return err
}

// Stop stops claiming jobs and waits up to wait for the current ones, then cancels them. A job
// that was cut off runs again after the next start. Call it once.
func (q *Queue) Stop(wait time.Duration) {
	close(q.stop)
	done := make(chan struct{})
	go func() { q.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(wait):
	}
	q.cancel()
}

func (q *Queue) stopping() bool {
	select {
	case <-q.stop:
		return true
	default:
		return false
	}
}

func (q *Queue) laneNames() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	names := make([]string, 0, len(q.lanes))
	for n := range q.lanes {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// RunDue runs everything that is due once, in this goroutine. Tests use it instead of Start.
func (q *Queue) RunDue() {
	for _, name := range q.laneNames() {
		q.drain(name)
	}
}

// drain runs the lane's due jobs until none is left, the lane pauses or the queue stops.
func (q *Queue) drain(name string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("The %s job worker hit a problem and carries on: %v\n%s", name, r, debug.Stack())
		}
	}()
	if err := q.expire(name); err != nil {
		log.Printf("Couldn't expire old %s jobs: %v", name, err)
		return
	}
	for !q.stopping() && !q.paused(name) {
		j, err := q.claim(name)
		if err != nil {
			log.Printf("Couldn't read the %s jobs: %v", name, err)
			return
		}
		if j == nil {
			return
		}
		q.run(name, j)
	}
}

func (q *Queue) paused(name string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.Now().Before(q.lanes[name].pausedUntil)
}

func (q *Queue) expire(name string) error {
	n, err := exec(q.app, `UPDATE jobs SET state = 'failed', lastError = {:expired}, updated = {:now}
		WHERE state = 'queued' AND lane = {:lane} AND expiresAt != '' AND expiresAt <= {:now}`,
		dbx.Params{"expired": Expired, "now": q.now(), "lane": name})
	if n > 0 {
		log.Printf("%d %s jobs expired before they could run.", n, name)
	}
	return err
}

type row struct {
	ID        string         `db:"id"`
	Kind      string         `db:"kind"`
	Key       string         `db:"key"`
	Payload   string         `db:"payload"`
	Attempts  int            `db:"attempts"`
	ExpiresAt types.DateTime `db:"expiresAt"`
	OwnFault  bool           `db:"-"` // the latest failure was the job's own
}

// claim marks the lane's next due job as running. It is one statement on the single writing
// connection, so two workers can't get the same job.
func (q *Queue) claim(name string) (*row, error) {
	below := math.MaxInt32
	q.mu.Lock()
	if held := q.lanes[name].held; q.Now().Before(held.Until) {
		below = held.From
	}
	q.mu.Unlock()
	var rows []row
	err := q.app.NonconcurrentDB().NewQuery(`UPDATE jobs SET state = 'running', updated = {:now} WHERE id = (
			SELECT id FROM jobs WHERE state = 'queued' AND lane = {:lane} AND runAt <= {:now} AND (expiresAt = '' OR expiresAt > {:now})
				AND priority < {:below}
			ORDER BY priority, runAt, created, rowid LIMIT 1
		) RETURNING id, kind, [[key]], payload, attempts, expiresAt`).
		Bind(dbx.Params{"now": q.now(), "lane": name, "below": below}).All(&rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (q *Queue) run(name string, r *row) {
	q.mu.Lock()
	resets := q.lanes[name].resets
	q.mu.Unlock()

	h, ok := q.handlers[r.Kind]
	if !ok {
		q.finish(r, "failed", r.Attempts, "no handler", time.Time{})
		return
	}
	err := call(q.ctx, h, Job{ID: r.ID, Kind: r.Kind, Key: r.Key, Payload: json.RawMessage(r.Payload), Attempts: r.Attempts})
	if err != nil && q.ctx.Err() != nil {
		return // cut off by Stop: the row stays running and is queued again at the next start
	}
	q.settle(name, h, r, resets, err)
}

func call(ctx context.Context, h Handler, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("A %s job panicked: %v\n%s", j.Kind, r, debug.Stack())
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return h.Run(ctx, j)
}

// settle saves how a try ended and pauses the lane when the handler asked for it.
func (q *Queue) settle(name string, h Handler, r *row, resets int, err error) {
	var skip Skip
	switch {
	case err == nil:
		q.finish(r, "done", r.Attempts, "", time.Time{})
		return
	case errors.As(err, &skip):
		q.finish(r, "done", r.Attempts, skip.Reason, time.Time{})
		return
	}

	now := q.Now()
	var hold Hold
	if errors.As(err, &hold) {
		if soonest := now.Add(pollEvery); hold.Until.Before(soonest) {
			hold.Until = soonest // or this job would be claimed again at once, for ever
		}
		q.mu.Lock()
		if l := q.lanes[name]; l.resets == resets {
			l.held = hold
		}
		q.mu.Unlock()
		q.finish(r, "queued", r.Attempts, "", time.Time{})
		return
	}
	var limit Limit
	ownFault := errors.As(err, &limit) && limit.OwnFault
	var pause Pause
	pausing := errors.As(err, &pause)
	counts := !pausing || pause.CountAttempt
	attempts := r.Attempts
	if counts {
		attempts++
	}

	q.mu.Lock()
	l := q.lanes[name]
	stale := l.resets != resets // the lane was reset during this try, so it says nothing about now
	repeat := l.pausedBy == r.ID
	if !stale {
		if counts && !ownFault {
			l.failures = append(l.failures, now)
		}
		if pausing {
			l.pausedUntil, l.reason, l.pausedBy = now.Add(pause.For), pause.Reason, r.ID
		} else if repeat {
			l.pausedBy = ""
		}
	}
	q.mu.Unlock()

	next := now
	if pausing {
		next = now.Add(pause.For)
		if repeat {
			next = next.Add(repeatDelay)
		}
	}
	if counts {
		r.OwnFault = ownFault
		if attempts > len(h.Backoff) || (limit.MaxAttempts > 0 && attempts >= limit.MaxAttempts) {
			q.finish(r, "failed", attempts, err.Error(), time.Time{})
			return
		}
		if retry := now.Add(h.Backoff[attempts-1]); retry.After(next) {
			next = retry
		}
		// Read again: asking for the job during the try moves its deadline.
		current := r.ExpiresAt
		if err := q.app.DB().Select("expiresAt").From("jobs").Where(dbx.HashExp{"id": r.ID}).Row(&current); err != nil {
			log.Printf("Couldn't read when %s job %s expires: %v", r.Kind, r.ID, err)
		}
		if exp := current.Time(); !exp.IsZero() && !next.Before(exp) {
			if next = exp.Add(-lastTry); !next.After(now) {
				q.finish(r, "failed", attempts, err.Error(), time.Time{})
				return
			}
		}
	}
	if stale {
		next = now
	}
	q.finish(r, "queued", attempts, err.Error(), next)
}

// finish writes a job's new state. It tries a few times: work that is done but not saved as done
// would be done again after the next start. A request that brought a new payload during the try
// keeps the job waiting, since the try only knew the old one.
func (q *Queue) finish(r *row, state string, attempts int, lastError string, runAt time.Time) {
	if rs := []rune(lastError); len(rs) > maxError {
		lastError = string(rs[:maxError])
	}
	p := dbx.Params{"id": r.ID, "state": state, "attempts": attempts, "lastError": lastError, "ownFault": state == "failed" && r.OwnFault, "now": q.now()}
	query := `UPDATE jobs SET state = {:state}, attempts = {:attempts}, lastError = {:lastError}, ownFault = {:ownFault}, updated = {:now}`
	where := " WHERE id = {:id}"
	if state == "queued" {
		where += " AND state = 'running'" // CancelLane may have cancelled it during the try
		if !runAt.IsZero() {
			query, p["runAt"] = query+", runAt = {:runAt}", stamp(runAt)
		}
	} else {
		const newer = `state = 'running' AND payload != {:payload}`
		query = `UPDATE jobs SET state = CASE WHEN ` + newer + ` THEN 'queued' ELSE {:state} END,
			attempts = CASE WHEN ` + newer + ` THEN 0 ELSE {:attempts} END,
			lastError = CASE WHEN ` + newer + ` THEN '' ELSE {:lastError} END, ownFault = {:ownFault}, updated = {:now}`
		p["payload"] = r.Payload
	}
	var err error
	for try := range 3 {
		if _, err = exec(q.app, query+where, p); err == nil {
			break
		}
		time.Sleep(time.Duration(try+1) * 100 * time.Millisecond)
	}
	if err != nil {
		log.Printf("Couldn't save that %s job %s is %s: %v", r.Kind, r.ID, state, err)
	}
	if state == "failed" {
		log.Printf("Gave up on %s job %s after %d tries: %s", r.Kind, r.ID, attempts, lastError)
	}
}
