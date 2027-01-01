package jobs_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	"github.com/hacker4ofakind/lort/server/internal/jobs"
	"github.com/hacker4ofakind/lort/server/internal/testutil"
)

type fixture struct {
	app   core.App
	q     *jobs.Queue
	now   time.Time
	ran   []string
	fails map[string]error // by key
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{app: testutil.NewApp(t), fails: map[string]error{}, now: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)}
	f.q = f.queue()
	return f
}

func (f *fixture) queue() *jobs.Queue {
	q := jobs.New(f.app)
	q.Now = func() time.Time { return f.now }
	run := func(_ context.Context, j jobs.Job) error {
		f.ran = append(f.ran, j.Key)
		return f.fails[j.Key]
	}
	q.Handle("test", jobs.Handler{Lane: "a", Run: run, Backoff: []time.Duration{time.Minute, 5 * time.Minute}})
	q.Handle("other", jobs.Handler{Lane: "b", Run: run})
	return q
}

func (f *fixture) add(t *testing.T, s jobs.Spec) string {
	t.Helper()
	if s.Kind == "" {
		s.Kind = "test"
	}
	id, err := f.q.Enqueue(f.app, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) expect(t *testing.T, want ...string) {
	t.Helper()
	f.q.RunDue()
	if !slices.Equal(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
	f.ran = nil
}

func (f *fixture) job(t *testing.T, id string) *core.Record {
	t.Helper()
	r, err := f.app.FindRecordById("jobs", id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func count(t *testing.T, app core.App, where dbx.HashExp) int64 {
	t.Helper()
	n, err := app.CountRecords("jobs", where)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOrder(t *testing.T) {
	f := newFixture(t)
	f.add(t, jobs.Spec{Key: "soon", RunAt: f.now.Add(time.Second)}) // the same day, one second away
	f.add(t, jobs.Spec{Key: "old", Priority: 1, RunAt: f.now.Add(-time.Hour)})
	f.add(t, jobs.Spec{Key: "older", Priority: 1, RunAt: f.now.Add(-2 * time.Hour)})
	f.add(t, jobs.Spec{Key: "urgent"})
	f.expect(t, "urgent", "older", "old")
	f.now = f.now.Add(time.Second)
	f.expect(t, "soon")
}

func TestTwoWorkersNeverShareAJob(t *testing.T) {
	app := testutil.NewApp(t)
	var mu sync.Mutex
	seen := map[string]int{}
	queues := make([]*jobs.Queue, 4)
	for i := range queues {
		queues[i] = jobs.New(app)
		queues[i].Handle("test", jobs.Handler{Lane: "a", Run: func(_ context.Context, j jobs.Job) error {
			mu.Lock()
			defer mu.Unlock()
			seen[j.ID]++
			return nil
		}})
	}
	for range 40 {
		if _, err := queues[0].Enqueue(app, jobs.Spec{Kind: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, q := range queues {
		wg.Go(q.RunDue)
	}
	wg.Wait()
	if len(seen) != 40 {
		t.Errorf("ran %d jobs, want 40", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s ran %d times", id, n)
		}
	}
}

func TestRetriesThenFails(t *testing.T) {
	f := newFixture(t)
	f.fails["x"] = errors.New(strings.Repeat("é", 600))
	id := f.add(t, jobs.Spec{Key: "x"})
	f.expect(t, "x")
	f.expect(t)
	f.now = f.now.Add(time.Minute)
	f.expect(t, "x")
	f.now = f.now.Add(5 * time.Minute)
	f.expect(t, "x")
	r := f.job(t, id)
	if r.GetString("state") != "failed" || r.GetInt("attempts") != 3 || r.GetString("lastError") != strings.Repeat("é", 500) {
		t.Errorf("job = %v", r)
	}
	if st := f.q.Lane("a"); st.FailedLastHour != 3 || st.Waiting != 0 {
		t.Errorf("lane = %+v", st)
	}
	if b, err := f.q.Broken("a"); err != nil || !b {
		t.Errorf("Broken = %v, %v", b, err)
	}
	f.now = f.now.Add(time.Second)
	f.fails["skip"] = jobs.Skip{Reason: "not needed"}
	f.add(t, jobs.Spec{Key: "skip"})
	f.expect(t, "skip")
	if b, _ := f.q.Broken("a"); !b {
		t.Error("a skipped job isn't a success")
	}
	if err := f.q.RecordDone(f.app, "a", jobs.Spec{Kind: "test"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := f.q.Broken("a"); b {
		t.Error("still broken after a success")
	}
	f.now = f.now.Add(2 * time.Hour)
	if st := f.q.Lane("a"); st.FailedLastHour != 0 {
		t.Errorf("old failures still count: %+v", st)
	}
}

func TestLimitFailsSooner(t *testing.T) {
	f := newFixture(t)
	f.fails["x"] = jobs.Limit{MaxAttempts: 2, Err: errors.New("no")}
	id := f.add(t, jobs.Spec{Key: "x"})
	f.expect(t, "x")
	f.now = f.now.Add(time.Minute)
	f.expect(t, "x")
	if r := f.job(t, id); r.GetString("state") != "failed" || r.GetInt("attempts") != 2 {
		t.Errorf("job = %v", r)
	}
}

func TestPanicIsAFailedAttempt(t *testing.T) {
	f := newFixture(t)
	f.q.Handle("boom", jobs.Handler{Lane: "a", Backoff: []time.Duration{time.Minute}, Run: func(context.Context, jobs.Job) error { panic("boom") }})
	id := f.add(t, jobs.Spec{Kind: "boom"})
	f.add(t, jobs.Spec{Key: "next"})
	f.expect(t, "next")
	if r := f.job(t, id); r.GetString("state") != "queued" || r.GetInt("attempts") != 1 {
		t.Errorf("job = %v", r)
	}
}

func TestUnknownKindFails(t *testing.T) {
	f := newFixture(t)
	if _, err := f.q.Enqueue(f.app, jobs.Spec{Kind: "nope"}); err == nil {
		t.Error("enqueued a kind nobody handles")
	}
	id := f.add(t, jobs.Spec{Key: "x"})
	if _, err := f.app.DB().Update("jobs", dbx.Params{"kind": "retired"}, dbx.HashExp{"id": id}).Execute(); err != nil {
		t.Fatal(err)
	}
	f.expect(t)
	if r := f.job(t, id); r.GetString("state") != "failed" || r.GetString("lastError") != "no handler" {
		t.Errorf("job = %v", r)
	}
}

func TestPauseHoldsTheLane(t *testing.T) {
	f := newFixture(t)
	f.fails["first"] = jobs.Pause{For: time.Minute, Reason: "limit", Err: errors.New("quota")}
	id := f.add(t, jobs.Spec{Key: "first"})
	f.add(t, jobs.Spec{Key: "second"})
	f.add(t, jobs.Spec{Kind: "other", Key: "elsewhere"})
	f.expect(t, "first", "elsewhere")
	if r := f.job(t, id); r.GetInt("attempts") != 0 || r.GetString("state") != "queued" {
		t.Errorf("job = %v", r)
	}
	st := f.q.Lane("a")
	if st.Waiting != 2 || st.PauseReason != "limit" || st.FailedLastHour != 0 || !st.PausedUntil.Equal(f.now.Add(time.Minute)) {
		t.Errorf("lane = %+v", st)
	}
	f.now = f.now.Add(time.Minute)
	delete(f.fails, "first")
	f.expect(t, "second", "first")
	if st := f.q.Lane("a"); st.PauseReason != "" {
		t.Errorf("lane = %+v", st)
	}
}

// An urgent job that keeps pausing the lane lets less urgent ones have a go.
func TestOneJobCannotHoldTheLane(t *testing.T) {
	f := newFixture(t)
	f.fails["bad"] = jobs.Pause{For: time.Minute, Reason: "limit"}
	f.add(t, jobs.Spec{Key: "bad"})
	f.add(t, jobs.Spec{Key: "good", Priority: 1})
	f.expect(t, "bad")
	f.now = f.now.Add(time.Minute)
	f.expect(t, "bad")
	f.now = f.now.Add(time.Minute)
	f.expect(t, "good")
}

func TestPauseThatCountsUsesAnAttempt(t *testing.T) {
	f := newFixture(t)
	f.fails["x"] = jobs.Pause{For: 10 * time.Second, Reason: "connection", CountAttempt: true, Err: errors.New("down")}
	id := f.add(t, jobs.Spec{Key: "x"})
	f.expect(t, "x")
	r := f.job(t, id)
	if r.GetInt("attempts") != 1 || !r.GetDateTime("runAt").Time().Equal(f.now.Add(time.Minute)) {
		t.Errorf("job = %v", r)
	}
	if st := f.q.Lane("a"); st.FailedLastHour != 1 {
		t.Errorf("lane = %+v", st)
	}
}

func TestEnqueueOnce(t *testing.T) {
	f := newFixture(t)
	f.fails["k"] = jobs.Pause{For: time.Hour, Reason: "limit"}
	once := func() bool {
		t.Helper()
		added, err := f.q.EnqueueOnce(f.app, jobs.Spec{Kind: "test", Key: "k", ExpiresAt: f.now.Add(24 * time.Hour)}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return added
	}
	if !once() {
		t.Fatal("the first one wasn't added")
	}
	f.expect(t, "k")
	for range 5 {
		f.now = f.now.Add(2 * time.Minute)
		if once() {
			t.Error("added a second job while one waits")
		}
	}
	if n := count(t, f.app, dbx.HashExp{"key": "k"}); n != 1 {
		t.Fatalf("jobs = %d", n)
	}
	r, _ := f.app.FindFirstRecordByData("jobs", "key", "k")
	if !r.GetDateTime("runAt").Time().Equal(f.now) || !r.GetDateTime("expiresAt").Time().Equal(f.now.Add(24*time.Hour)) {
		t.Errorf("the waiting job wasn't moved: %v", r)
	}
	f.expect(t) // the pause still holds it
	f.now = f.now.Add(time.Hour)
	delete(f.fails, "k")
	f.expect(t, "k")
	if !once() {
		t.Error("a new one is fine once the last is done and the cooldown is over")
	}
	f.expect(t, "k")
	if once() {
		t.Error("added during the cooldown")
	}
}

func TestEnqueueOnceAtTheSameMoment(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	var added atomic.Int32
	for range 2 {
		wg.Go(func() {
			ok, err := f.q.EnqueueOnce(f.app, jobs.Spec{Kind: "test", Key: "k"}, 0)
			if err != nil {
				t.Error(err)
			}
			if ok {
				added.Add(1)
			}
		})
	}
	wg.Wait()
	if n := count(t, f.app, dbx.HashExp{"key": "k"}); n != 1 || added.Load() != 1 {
		t.Errorf("jobs = %d, added = %d", n, added.Load())
	}
}

func TestLastTryBeforeExpiry(t *testing.T) {
	f := newFixture(t)
	f.fails["x"] = errors.New("down")
	id := f.add(t, jobs.Spec{Key: "x", ExpiresAt: f.now.Add(6*time.Minute + 30*time.Second)})
	f.expect(t, "x") // retry in 1 minute fits
	f.now = f.now.Add(time.Minute)
	f.expect(t, "x") // the 5-minute step fits too, just
	if got := f.job(t, id).GetDateTime("runAt").Time(); !got.Equal(f.now.Add(5 * time.Minute)) {
		t.Fatalf("runAt = %v", got)
	}

	id = f.add(t, jobs.Spec{Key: "y", ExpiresAt: f.now.Add(5*time.Minute + 30*time.Second)})
	f.fails["y"] = errors.New("down")
	f.q.Handle("test", jobs.Handler{Lane: "a", Backoff: []time.Duration{time.Hour, time.Hour}, Run: func(_ context.Context, j jobs.Job) error {
		f.ran = append(f.ran, j.Key)
		return f.fails[j.Key]
	}})
	f.expect(t, "y")
	if got := f.job(t, id).GetDateTime("runAt").Time(); !got.Equal(f.now.Add(30 * time.Second)) {
		t.Fatalf("the last try is at %v, now %v", got, f.now)
	}
	f.now = f.now.Add(30 * time.Second)
	f.expect(t, "y")
	if r := f.job(t, id); r.GetString("state") != "failed" || r.GetString("lastError") != "down" {
		t.Errorf("job = %v", r)
	}
}

func TestResetRunsRetriesNow(t *testing.T) {
	f := newFixture(t)
	f.fails["retry"] = errors.New("down")
	f.add(t, jobs.Spec{Key: "retry"})
	f.add(t, jobs.Spec{Key: "paused", Priority: 1})
	f.fails["paused"] = jobs.Pause{For: time.Hour, Reason: "limit"}
	f.add(t, jobs.Spec{Key: "scheduled", RunAt: f.now.Add(time.Minute)})
	f.expect(t, "retry", "paused")
	clear(f.fails)
	if err := f.q.Reset("a", true); err != nil {
		t.Fatal(err)
	}
	if st := f.q.Lane("a"); st.PauseReason != "" || st.FailedLastHour != 0 {
		t.Errorf("lane = %+v", st)
	}
	f.expect(t, "retry", "paused")
}

// A try that began under the old settings doesn't pause the lane a save has just reset.
func TestResetDuringATry(t *testing.T) {
	f := newFixture(t)
	tries := 0
	f.q.Handle("slow", jobs.Handler{Lane: "a", Backoff: []time.Duration{time.Hour}, Run: func(context.Context, jobs.Job) error {
		if tries++; tries > 1 {
			return nil
		}
		if err := f.q.Reset("a", true); err != nil {
			t.Error(err)
		}
		return jobs.Pause{For: time.Hour, Reason: "connection", CountAttempt: true}
	}})
	id := f.add(t, jobs.Spec{Kind: "slow"})
	f.q.RunDue()
	if r := f.job(t, id); tries != 2 || r.GetString("state") != "done" {
		t.Errorf("tries = %d, job = %v", tries, r)
	}
}

func TestRolledBackEnqueueLeavesNothing(t *testing.T) {
	f := newFixture(t)
	_ = f.app.RunInTransaction(func(tx core.App) error {
		if _, err := f.q.Enqueue(tx, jobs.Spec{Kind: "test", Key: "x"}); err != nil {
			t.Error(err)
		}
		return errors.New("roll back")
	})
	f.expect(t)
}

func TestCancelledAndExpiredNeverRun(t *testing.T) {
	f := newFixture(t)
	f.add(t, jobs.Spec{Key: "undone"})
	old := f.add(t, jobs.Spec{Key: "old", ExpiresAt: f.now.Add(time.Minute), RunAt: f.now.Add(time.Minute)})
	f.add(t, jobs.Spec{Kind: "other", Key: "lane"})
	if n, err := f.q.CancelKey(f.app, "undone"); err != nil || n != 1 {
		t.Fatalf("CancelKey = %d, %v", n, err)
	}
	if n, err := f.q.CancelLane(f.app, "b"); err != nil || n != 1 {
		t.Fatalf("CancelLane = %d, %v", n, err)
	}
	f.now = f.now.Add(time.Minute)
	if st := f.q.Lane("a"); st.Waiting != 0 {
		t.Errorf("an expired job counts as waiting: %+v", st)
	}
	f.expect(t)
	if r := f.job(t, old); r.GetString("state") != "failed" {
		t.Errorf("job = %v", r)
	}
	if b, _ := f.q.Broken("a"); b {
		t.Error("an expired job isn't a broken lane")
	}
}

func TestCleanupKeepsRecentRows(t *testing.T) {
	f := newFixture(t)
	day := 24 * time.Hour
	start := f.now
	old := map[string]string{}
	at := func(age time.Duration, key, state string) {
		f.now = start.Add(-age)
		old[key] = f.add(t, jobs.Spec{Key: key})
		if _, err := f.app.DB().Update("jobs", dbx.Params{"state": state}, dbx.HashExp{"id": old[key]}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	at(31*day, "failed31", "failed")
	at(29*day, "failed29", "failed")
	at(31*day, "cancelled31", "cancelled")
	at(10*day, "done10", "done")
	at(8*day, "done8", "done") // the latest success: keeps failed29 from looking current
	f.now = start
	if err := f.q.Cleanup(); err != nil {
		t.Fatal(err)
	}
	left, _ := f.app.FindRecordsByFilter("jobs", "", "key", 0, 0)
	keys := []string{}
	for _, r := range left {
		keys = append(keys, r.GetString("key"))
	}
	if !slices.Equal(keys, []string{"done8", "failed29"}) {
		t.Errorf("left %v", keys)
	}
	if b, _ := f.q.Broken("a"); b {
		t.Error("cleanup brought an old failure back")
	}
}

func TestStartRecoversAndStopWaits(t *testing.T) {
	app := testutil.NewApp(t)
	started := make(chan struct{}, 8)
	newQueue := func(work time.Duration) *jobs.Queue {
		q := jobs.New(app)
		q.Handle("slow", jobs.Handler{Lane: "a", Run: func(ctx context.Context, _ jobs.Job) error {
			started <- struct{}{}
			select {
			case <-time.After(work):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}})
		return q
	}
	q := newQueue(time.Hour)
	id, err := q.Enqueue(app, jobs.Spec{Kind: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		r, err := app.FindRecordById("jobs", id)
		if err != nil {
			t.Fatal(err)
		}
		return r.GetString("state")
	}
	q.Start()
	<-started
	began := time.Now()
	q.Stop(100 * time.Millisecond)
	if took := time.Since(began); took < 100*time.Millisecond || took > 2*time.Second {
		t.Errorf("Stop took %v", took)
	}
	if s := state(); s != "running" {
		t.Errorf("a job cut off by Stop is %s, want running", s)
	}

	q = newQueue(200 * time.Millisecond)
	q.Start()
	<-started // queued again
	q.Stop(5 * time.Second)
	if s := state(); s != "done" {
		t.Errorf("Stop didn't wait for the current job: %s", s)
	}
}

// A second job added while the first runs would send twice if the first then failed and retried.
func TestEnqueueOnceCountsTheRunningJob(t *testing.T) {
	f := newFixture(t)
	var added, asked bool
	f.q.Handle("test", jobs.Handler{Lane: "a", Backoff: []time.Duration{time.Minute}, Run: func(context.Context, jobs.Job) error {
		f.now = f.now.Add(2 * time.Minute) // past the cooldown
		if !asked {                        // once, or a second job would add a third, and so on
			asked = true
			var err error
			if added, err = f.q.EnqueueOnce(f.app, jobs.Spec{Kind: "test", Key: "k"}, time.Minute); err != nil {
				t.Error(err)
			}
		}
		return errors.New("try again")
	}})
	f.add(t, jobs.Spec{Key: "k"})
	f.q.RunDue()
	if n := count(t, f.app, dbx.HashExp{"key": "k"}); added || n != 1 {
		t.Errorf("added = %v, jobs = %d", added, n)
	}
}

// A request made while the job runs can bring a new payload or a later deadline. The try that
// is under way only knows the old ones, so it mustn't end the job for the new request.
func TestARequestDuringATryKeepsTheJobAlive(t *testing.T) {
	skip := jobs.Skip{Reason: "out of date"}
	for _, c := range []struct {
		name, payload string
		result        error
		runs          int
		state         string
	}{
		{"new payload, old one skipped", "new", skip, 2, "done"},
		{"new payload, old one sent", "new", nil, 2, "done"},
		{"same payload, skipped", "old", skip, 1, "done"},
		{"same payload, later deadline", "old", errors.New("try again"), 1, "queued"},
	} {
		f := newFixture(t)
		spec := jobs.Spec{Kind: "test", Key: "k", Payload: "old", ExpiresAt: f.now.Add(time.Minute)}
		runs := 0
		f.q.Handle("test", jobs.Handler{Lane: "a", Backoff: []time.Duration{time.Hour}, Run: func(context.Context, jobs.Job) error {
			if runs++; runs > 1 {
				return nil
			}
			next := spec
			next.Payload, next.ExpiresAt = c.payload, f.now.Add(24*time.Hour)
			if _, err := f.q.EnqueueOnce(f.app, next, 0); err != nil {
				t.Error(err)
			}
			return c.result
		}})
		id := f.add(t, spec)
		f.q.RunDue()
		if got := f.job(t, id).GetString("state"); got != c.state || runs != c.runs {
			t.Errorf("%s: %s after %d runs, want %s after %d", c.name, got, runs, c.state, c.runs)
		}
	}
}

func TestAHoldStopsOnlyLowPriorityJobs(t *testing.T) {
	f := newFixture(t)
	hold := jobs.Hold{Until: f.now.Add(time.Hour), From: 10, Reason: "reserve"}
	first := f.add(t, jobs.Spec{Key: "first", Priority: 10})
	f.now = f.now.Add(time.Second)
	f.add(t, jobs.Spec{Key: "second", Priority: 10})
	f.add(t, jobs.Spec{Key: "third", Priority: 12})
	f.fails["first"] = hold
	f.expect(t, "first")
	f.add(t, jobs.Spec{Key: "urgent"})
	f.expect(t, "urgent")
	if st := f.q.Lane("a"); !st.HeldUntil.Equal(hold.Until) || st.HoldReason != "reserve" || st.PauseReason != "" || st.FailedLastHour != 0 {
		t.Errorf("lane = %+v", st)
	}
	f.now = hold.Until
	delete(f.fails, "first")
	f.expect(t, "first", "second", "third")
	if r := f.job(t, first); r.GetInt("attempts") != 0 || r.GetString("state") != "done" {
		t.Errorf("first = %v after %d attempts", r.GetString("state"), r.GetInt("attempts"))
	}
	if st := f.q.Lane("a"); !st.HeldUntil.IsZero() || st.HoldReason != "" {
		t.Errorf("lane after the hold = %+v", st)
	}
}

func TestResetClearsAHold(t *testing.T) {
	f := newFixture(t)
	f.add(t, jobs.Spec{Key: "a", Priority: 10})
	f.fails["a"] = jobs.Hold{Until: f.now.Add(time.Hour), From: 10}
	f.expect(t, "a")
	if err := f.q.Reset("a", true); err != nil {
		t.Fatal(err)
	}
	delete(f.fails, "a")
	f.expect(t, "a")

	// A try that began before the reset can't hold the lane again.
	tries := 0
	f.q.Handle("test", jobs.Handler{Lane: "a", Run: func(context.Context, jobs.Job) error {
		if tries++; tries > 1 {
			return nil
		}
		if err := f.q.Reset("a", false); err != nil {
			t.Error(err)
		}
		return jobs.Hold{Until: f.now.Add(time.Hour), From: 10}
	}})
	f.add(t, jobs.Spec{Key: "b", Priority: 10})
	f.q.RunDue()
	if tries != 2 || !f.q.Lane("a").HeldUntil.IsZero() {
		t.Errorf("ran %d times, lane = %+v", tries, f.q.Lane("a"))
	}
}

func TestCancelPrefix(t *testing.T) {
	f := newFixture(t)
	a := f.add(t, jobs.Spec{Key: "shipped:a:1"})
	b := f.add(t, jobs.Spec{Key: "shipped:a:2"})
	other := f.add(t, jobs.Spec{Key: "shipped:ab:1"})
	under := f.add(t, jobs.Spec{Key: "shippedxa:1"})
	running := f.add(t, jobs.Spec{Key: "shipped:a:3"})
	if _, err := f.app.DB().Update("jobs", dbx.Params{"state": "running"}, dbx.HashExp{"id": running}).Execute(); err != nil {
		t.Fatal(err)
	}
	n, err := f.q.CancelPrefix(f.app, "shipped:a:")
	if err != nil || n != 2 {
		t.Fatalf("cancelled %d, %v", n, err)
	}
	for id, want := range map[string]string{a: "cancelled", b: "cancelled", other: "queued", under: "queued", running: "running"} {
		if got := f.job(t, id).GetString("state"); got != want {
			t.Errorf("%s is %s, want %s", f.job(t, id).GetString("key"), got, want)
		}
	}
	if _, err := f.q.CancelPrefix(f.app, ""); err == nil {
		t.Error("an empty prefix would cancel everything")
	}
}

func TestAJobsOwnFaultSaysNothingAboutTheLane(t *testing.T) {
	f := newFixture(t)
	f.fails["a"] = jobs.Limit{MaxAttempts: 1, OwnFault: true, Err: errors.New("no such mailbox")}
	id := f.add(t, jobs.Spec{Key: "a"})
	f.expect(t, "a")
	if r := f.job(t, id); r.GetString("state") != "failed" || !r.GetBool("ownFault") {
		t.Errorf("job = %s, ownFault %v", r.GetString("state"), r.GetBool("ownFault"))
	}
	broken, err := f.q.Broken("a")
	if err != nil || broken || f.q.Lane("a").FailedLastHour != 0 {
		t.Errorf("broken = %v, failures = %d, %v", broken, f.q.Lane("a").FailedLastHour, err)
	}
}

func TestCleanupOfThousandsIsQuickAndKeepsEachLanesLatestSuccess(t *testing.T) {
	f := newFixture(t)
	// 5,000 old successes in two lanes, one second apart.
	if _, err := f.app.DB().NewQuery(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 4999)
		INSERT INTO jobs (id, kind, lane, [[key]], payload, priority, state, lastError, created, updated)
		SELECT printf('old%012d', i), 'test', CASE i % 2 WHEN 0 THEN 'a' ELSE 'b' END, '', '{}', 0, 'done', '',
			strftime('%Y-%m-%d %H:%M:%S.000Z', '2026-12-01', '+' || i || ' seconds'),
			strftime('%Y-%m-%d %H:%M:%S.000Z', '2026-12-01', '+' || i || ' seconds') FROM n`).Execute(); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := f.q.Cleanup(); err != nil {
		t.Fatal(err)
	}
	// One pass over the table takes about a second under -race on a CI runner; one query per row
	// takes far longer than this.
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
	left, err := f.app.FindAllRecords("jobs")
	if err != nil || len(left) != 2 {
		t.Fatalf("%d jobs left, %v", len(left), err)
	}
	for _, r := range left {
		if r.Id != "old000000004998" && r.Id != "old000000004999" {
			t.Errorf("kept %s", r.Id)
		}
	}
}
