# Lort Phase 3A: Job Queue and Account Emails Implementation Plan

> **Execution workflow** — Use `pro-skills:executing-plans` for session roles, manual verification, and recording deviations. The executor implements the tasks with TDD and tracks them with the checkboxes.

**Goal:** An owner can connect email (Resend or any SMTP server) in setup or in Settings, and Lort then sends verification, password reset and admin invite emails through a durable job queue.
**Specs:** `.superpowers/specs/2026-10-15-lort-design.md`: 1.2 (steps 4 and 8), 1.4, 2.1, 3 (`jobs`), 5.1 (sign up, verify, reset, profile), 6.6 (Team, Email), 7, 9 (job queue), 11, 12, 13 (phase 3A), 15.1. Canvases: `design/canvas/P-Auth.dc.html`, `D-Settings.dc.html` (`#email`).
**Architecture:** A new package `server/internal/jobs` is a durable queue over a `jobs` collection, polled every second, with one worker per lane. A new package `server/internal/mail` owns the settings (stored in PocketBase's own encrypted settings), the templates, the error classes and the email job handlers. PocketBase's request-verification and request-password-reset endpoints stay the public API; hooks make them queue Lort's emails instead of sending PocketBase's. The wizard and Settings share one Resend client.
**Tech Stack:** Go + PocketBase v0.40.6, the standard library's `net/smtp`, `mime/multipart` and `mime/quotedprintable`, `html/template` and `text/template`; Next.js 16.5, React 19.3, shadcn/Base UI, Tailwind 4, TanStack Query 5, PocketBase JS SDK 0.29; Vitest 5, Playwright 1.66 + axe. No new dependencies.

This is plan 1 of Phase 3: **3A queue and account emails (this)**, then 3B notification emails.

## Global Constraints

- `CLAUDE.md` frontend rules: shadcn components from the CLI only, Tailwind utilities on Lort's tokens, no component CSS, never copy `design/` code into `web/`. Base UI uses `render={…}`, not `asChild`.
- When email is off, none of it exists in the UI and nothing is queued. Never show a disabled control for it.
- **3A must not promise what 3B delivers.** No text may say people hear about shipped ideas, changelog posts or replies by email (see Key Decisions).
- The browser never shows raw server or provider text (spec 11). The provider's reply goes to `docker logs`.
- API keys, SMTP passwords and tokens never appear in logs, API answers, job payloads or process arguments.
- Emails speak for the owner's app. "Lort" doesn't appear in them, except in the admin invite.
- WCAG 2.2 AA in both themes, full keyboard operation, `prefers-reduced-motion`.
- After every task: `gofmt`, `go vet ./...`, `go test ./...` (this machine has no C compiler, so CI runs `-race`), `pnpm typecheck`, `pnpm lint`, `pnpm test`.
- Branch `phase-3a-email`, one PR. Review rounds, docs commit and merge follow `CLAUDE.md`.

## File Map

**Server**
- `internal/schema/schema.go`: `jobs` collection, `settings.emailConfigured`, `authAlert` off, rate limits.
- `internal/jobs/` (create): `queue.go` (enqueue, claim, run, retry, recover), `cleanup.go`, tests.
- `internal/mail/` (create): `settings.go` (read, save, seed, status), `resend.go` (domain check client), `smtp.go` (one SMTP session, for the check and for sending), `message.go` (MIME), `classify.go`, `send.go` (handlers), `render.go`, `templates/`, `hooks.go`, tests.
- `internal/api/email.go` (create, + test): the Settings endpoints; `api.go`: registration, invite answer, `Deps`.
- `internal/team/team.go`: split the invite's link from its creation; promotion always revokes the old password.
- `internal/site/site.go`: `Features.Email`, cache dropped when settings reload.
- `internal/web/web.go`: hide the new secrets from Next; `no-referrer` on the pages whose address holds a token.
- `internal/config/config.go`: email variables.
- `internal/setup/emailstep.go` (create, + test), `setup.go`, `envstep.go`, `terminal.go`.
- `main.go`: queue, handlers, hooks, seeding, shutdown.

**Web**
- `lib/api.ts`, `lib/query.ts`: email types, calls, keys.
- `components/board/auth-form.tsx`, `auth-gate.tsx`, `suggest-dialog.tsx`, `profile-dialog.tsx` (modify); `check-inbox.tsx`, `forgot-password.tsx` (create).
- `app/(board)/verify/page.tsx` (create, + test), `app/(board)/reset-password/page.tsx` (modify).
- `components/dashboard/settings/email-section.tsx`, `email-dialog.tsx` (create, + tests), `settings-page.tsx`, `team-section.tsx` (modify).
- `components/dashboard/email-banner.tsx` (create), `dashboard-shell.tsx`, `use-triage.ts`, `roadmap/use-roadmap-move.ts` (modify).
- `e2e/mail-sink.mjs`, `e2e/email.spec.ts` (create), `e2e/helpers.ts`, `e2e/a11y.spec.ts`, `playwright.config.ts` (modify).

**Other:** `test/container.sh`, `test/e2e-container.sh`, `.github/workflows/ci.yml`, `design/canvas/`.

## Key Decisions & Gotchas

**Queue**
- `jobs` fields: `kind`, `lane`, `key` (text), `payload` (JSON), `priority` (number, lower first), `runAt`, `expiresAt`, `attempts`, `state` (`queued running done failed cancelled`), `lastError` (≤500), `created`, `updated`. All rules nil. Indexes: `(state, lane, runAt)` and `(key)`.
- **Payloads hold record ids, never tokens, addresses or rendered text.** Handlers load the record and make the token when they send, so a delayed email has a working link and the table holds nothing worth stealing.
- **Enqueue takes the caller's `core.App`**, so a job made inside a transaction commits or rolls back with its cause.
- **Claiming** is one `UPDATE … WHERE id = (SELECT … ORDER BY priority, runAt, created LIMIT 1) RETURNING *` on `NonconcurrentDB()`. It can't hand one job to two workers. Handlers run outside any transaction: an SMTP call must never hold SQLite's write lock.
- **Raw job SQL binds every time as a UTC `types.DateTime`**, never `time.Time` or `CURRENT_TIMESTAMP`: PocketBase stores dates as text in its own format. It also sets `updated` itself, since raw writes skip the autodate hook. An empty `expiresAt` means never.
- **One waiting job per key** for `verify:<user>`, `reset:<user>` and `invite:<superuser>`. If one is still queued, however old, don't add another: move its `runAt` to now and extend its `expiresAt` (a lane pause still holds it). Otherwise people clicking Resend during a pause all get several emails when it ends, out of the next day's quota. The check and the insert share one transaction.
- **Lanes:** one goroutine each. Only `email` exists now. Phase 4 adds a webhook lane, so a slow webhook can't hold up a reset email.
- **Delivery is at least once.** A crash between sending and saving `done` sends again after restart. Accepted for account emails. 3B can add Resend's `Resend-Idempotency-Key` header, because its bodies are the same on every attempt; account emails carry a fresh token each time, which Resend refuses under a reused key.
- At boot, `running` goes back to `queued`. On shutdown the queue stops claiming and waits up to 3 seconds for the current job. Stop it **at the same time** as Next, in the existing `OnTerminate` hook, and wait for both before `e.Next()`, which closes the database. One after the other would leave about a second of Docker's 10.
- A daily cron deletes `done` jobs after 7 days, `failed` and `cancelled` after 30.
- **The changelog and trending crons stay as they are.** The spec's idea of moving them into the queue gains nothing: they already survive restarts, and the changelog cron has tested retry rules. The spec now says this.

**Storage**
- Email lives in PocketBase's settings: `SMTP.*`, `Meta.SenderName`, `Meta.SenderAddress`. They are already encrypted with `LORT_ENCRYPTION_KEY` and already redact the password. On means `SMTP.Enabled`. The provider is `resend` when the host is `smtp.resend.com`, else `smtp`. `SenderName` is not used: From always carries the current app name.
- **`settings.emailConfigured`** says whether `.env` may still seed email. Seeding runs when it is false and `.env` has email values, then sets it. Saving or turning off email in Settings sets it too. Without it, an existing board that re-runs setup to add email would be ignored, because its settings record already exists.
- A seed that fails validation is logged and skipped. It never stops the boot and leaves `emailConfigured` false.
- **Seeding never touches the network.** It checks only the shape of the values. If it checked the connection, a reboot before DNS is up would leave email off. It would also refuse what the wizard's `Continue anyway?` accepted.
- **Never edit `app.Settings()` in place**, as `schema.go` and `proxytrust.go` do with fixed values: a refused save would leave the new values live in memory. Change `app.Settings().Clone()`, and save it with `emailConfigured` and any job cancellations in one transaction.
- Site config is cached, so drop the cache in `OnSettingsReload` as well. Call `e.Next()` **first**: PocketBase loads the new values inside it. The existing `drop` helper does it the other way round.
- After saving or turning off email, the web calls `router.refresh()`, as `use-settings.ts` does. `features.email` comes from the page header, not from a query.

**PocketBase traps**
- **Sign-in alerts are on by default** for auth collections (`AuthAlert.Enabled: true`). The day SMTP is configured, every new-device sign-in would send PocketBase's own unbranded email. `ensureUsers` and `ensureSuperusers` must set it to false on every boot.
- **With SMTP off, `NewMailClient()` falls back to `sendmail`.** Lort never calls it, and its own sender refuses when email is off.
- `/api/collections/_superusers/request-password-reset` is public. Answer 204 and send nothing: admins recover with `--reset-admin`. Refuse request-email-change for both collections. As a safety net, bind the five `OnMailerRecord…Send` hooks to log and drop the message.
- The two `users` request hooks only fire for emails that exist. They must **always** answer 204 (email off, cooldown, already verified, enqueue failed), or the endpoint tells strangers who has an account.
- PocketBase's own 2-minute resend throttle is set in the code the hook replaces, so Lort needs its own: with none queued, no new job if one with the same `key` was created in the last 60 seconds. Invites have no cooldown.
- **PocketBase's request log keeps full URLs for 5 days**, tokens included, and an invite's token lasts 7. Keep `/verify`, `/reset-password` and `/dashboard/invite` out of it: `apis.SkipSuccessActivityLog()` for successes, and no query string in the log of a failed one.
- `web.go`'s `secure()` overwrites any `Referrer-Policy` Next sends. Set `no-referrer` there, by path, for the same three pages.
- PocketBase never rate-limits superusers, so a rule for `/api/lort/email` would do nothing. `SendTest` has its own 10-second cooldown.
- **Lort sends with its own SMTP session, not PocketBase's client** (owner's decision). That client has no timeout, so giving up on a send that then succeeds would send a duplicate, and it hides which step failed. One function opens the session (dial, TLS or STARTTLS, greeting, sign-in) under a connection deadline and names the step that failed. The connection check stops after sign-in, with a 10-second limit. Sending goes on to deliver, with 60 seconds.
- Once the server has accepted the message (the reply to `DATA`'s end), it is sent: ignore errors from `QUIT`.
- The message needs `Date`, `Message-ID`, encoded non-ASCII headers, quoted-printable bodies, and the text part before the HTML part.
- **Sign-in method:** the session reads the server's `AUTH` list after TLS, prefers PLAIN and falls back to LOGIN, which some servers (Outlook) need and `net/smtp` lacks. It greets with `LORT_URL`'s host, since Gmail's relay refuses `localhost`. Never send a password over an unencrypted connection, except to loopback.
- **Use STARTTLS whenever it's offered**, and never fall back quietly when it isn't: reset and invite links would travel unencrypted. Refuse a public host that offers no TLS. Allow it for loopback and private addresses, including `host.docker.internal`, and log a warning.
- Tokens: verification lasts 24 hours, a board user's reset 30 minutes, a superuser's (the invite) 7 days. The emails say so. Job `expiresAt`: 24 hours, 1 hour, 7 days. An expired job fails without sending.

**Provider limits (owner's decision: pause and resume)**
- Resend's free plan allows 100 emails a day (resets at midnight UTC) and 3,000 a month; every plan allows 10 requests a second, SMTP included. **Its docs don't say what an SMTP client sees at the limit**, so match the reply's text and ignore the code.
- Error classes, in this order. The failed step is known, so a refusal at `RCPT` or about the message is never the whole lane's problem unless its text says so:

| Class | Match | What happens |
|---|---|---|
| `recipient` | enhanced codes `x.2.x` and `x.3.4`; `mailbox`, `quota for user`, `message size` | attempt used, no pause, then as `refused` or `other` by code |
| `limit` | `quota`, `daily`, `monthly`, `sending limit`, `limit exceeded` | pause the lane 30 min, no attempt used |
| `rate` | `requests per second`, `too many requests`, `rate limit` | pause the lane 10 s, no attempt used; the third in a row counts as `limit` |
| `connection` | dial, TLS, timeout or sign-in (535) failure | attempt used, pause the lane 60 s |
| `refused` | any other 5xx | attempt used, at most 3 retries (1m, 5m, 30m) |
| `other` | the rest | attempt used, retries at 1m, 5m, 30m, 2h, 12h, 24h |

- After a pause the lane tries again, and pauses again if the limit still holds. That needs no knowledge of anyone's reset time.
- **One job must not hold the lane.** Requeue a paused job with `runAt` at the end of the pause, so others of the same priority go first. If it hits a limit again after another email got through, it uses an attempt.
- **A retry never lands after `expiresAt`:** if the next step would, make one last try 5 minutes before it.
- **A successful save, a successful test and turning email off reset the lane:** clear the pause and the failure count. A save or test also moves waiting retries to now. Otherwise a fixed password leaves emails waiting for hours under an old warning. A successful save or test also writes a `done` row in the `email` lane, so `broken` clears too: neither goes through the queue.
- The pause is in memory. A restart costs one refused send.
- Priority: reset and invite 0, verify 1, 3B's notifications 10. Junk sign-ups then can't hold up a reset, which expires after an hour.
- Leave at least 150 ms between sends.
- **Caps on account emails** (owner's decision), so made-up sign-ups can't spend the quota: 5 verify and 5 reset emails per person in 24 hours, and 30 verify emails an hour for the whole board. Count `jobs` rows in the same transaction as the insert. Over a cap, log it, still answer 204 and let the sign-up succeed. Invites have no cap. `done` rows stay 7 days, so both windows are covered.

**Verification**
- `/verify` confirms on a **button press**, never on load. Mail scanners open links and some run scripts. An account someone else made with your address would become verified without you, and confirming would vouch for a stranger's account.
- **Becoming an admin always revokes the board account's password and sessions**, verified or not (owner's decision). Confirming proves someone reads the inbox, not that they chose the password. Today `team.Profile` does it only for unverified accounts. An account that is already an admin is left alone, because `Profile` runs on every team request.
- The server queues the verification email from the `users` create-request hook after the save succeeds. A queue failure is logged and never fails the sign-up. Accounts the team makes with "On behalf of" don't use that route, so they get no email.
- Sign-up signs the person in at once. The waiting action (a vote) runs **then**, not when the inbox step closes, so closing the dialog can't lose a vote.
- `SuggestDialog` swaps to its form as soon as `user` exists, which would skip the inbox step. Hold the step in the dialog's own state and set it **before** the sign-up request signs the person in, or the form flashes first. Reset it when the dialog closes, here and in `AuthGateProvider`.
- **The saved user goes stale when the link is opened on another device.** Call `authRefresh()` when an unverified person opens Your profile, and on window focus and every 5 seconds while the inbox step is open. Show the unconfirmed row only from the refreshed record.
- Anyone can sign up with someone else's address and any `name`, so the verification email never contains the name.
- People who signed up before email was on get a "Send the email" row in Your profile.

**Copy that has to wait for 3B**
- `completionToast` already says "People will hear about it in a minute." when `features.email` is on, and the sign-up form says "and hear when <App> adds them". Both become false the moment 3A ships. Remove them, with the `email` option and its test. 3B adds the real count.
- For the same reason the inbox step and the Settings lede use 3A wording. 3B switches to the canvas text and adds "N verified subscribers".

**Setup**
- The wizard writes `.env` before it creates the admin (spec 1.2 step 8), so the email questions come right after the address.
- Every non-interactive run now meets one more question. Update the piped answers in `test/container.sh` and the fakes in `setup_test.go`.
- `GET https://api.resend.com/domains?limit=100` checks a key. 200: valid, and it lists domains (`has_more` and `after` page through them). 401 `restricted_api_key` saying the key can only send emails: **valid**, but domains can't be listed. 400 or 401 `API key is invalid`: ask again. No network: offer to continue. Only `verified` counts as ready.

## Exact Values

**.env:** `LORT_EMAIL_FROM`, then either `LORT_RESEND_KEY`, or `LORT_SMTP_HOST`, `LORT_SMTP_PORT`, `LORT_SMTP_USERNAME`, `LORT_SMTP_PASSWORD`.
**Resend SMTP:** `smtp.resend.com`, port `2465` (not 465, which DigitalOcean and Hetzner Cloud block by default), implicit TLS, username `resend`, password is the key. For other servers, implicit TLS on 465 and 2465, STARTTLS otherwise.
**Default sender:** `updates@<domain>`, where the domain is the verified Resend domain equal to the board's host or its closest parent, else the host.

**API** (all superuser only)
- `GET /api/lort/email` → `{on, provider, from, suggestedFrom, host, port, username, hasSecret, waiting, paused, failedLastHour, broken}`; `broken` means an email job ended as `failed` (not expired) and none has been sent since, read from the `jobs` table so it survives a restart; `paused` is `""` or `"limit"`; `waiting` counts queued email jobs that haven't expired; `suggestedFrom` is the default sender.
- `PUT /api/lort/email` ← `{provider, from, secret, host, port, username}` → the same status. Checks the connection before saving. An empty `secret` keeps the saved one only when the host, port and username are unchanged.
- `POST /api/lort/email/test` → `{to}`. Sends right away to the signed-in admin, outside the queue.
- `DELETE /api/lort/email` → 204. Turns email off, cancels queued email jobs, keeps the details for next time.
- `POST /api/lort/team/invite` ← `{email, send}` → `{link, emailed}`; `send` defaults to false.

**Refusals**
- Key: `Resend doesn't recognise that API key. Copy it again from Resend.`
- Domain: `<domain> isn't verified in Resend yet. Add its DNS records there, then try again.`
- Sign-in: `The mail server didn't accept that username and password.`
- Connection: `Couldn't reach the mail server. Check the host and port.` For Resend: `Couldn't reach Resend. Your server's host may be blocking outgoing email.`
- No TLS: `That mail server doesn't offer an encrypted connection, so Lort won't send through it.`
- Sign-in method: `That mail server needs a sign-in method Lort doesn't support.`
- Limit: `Your email provider's sending limit is reached. Try again later.`
- Sender: `Enter a sender address like updates@yoursite.com.`
- Other: `The mail server refused the email. Its reply is in Lort's log.`

**Emails** (HTML and plain text; button plus the bare link; footer names the app and links to the board)

| Kind | Subject | Body | Button |
|---|---|---|---|
| `mail.verify` | `Confirm your email for <App>` | `Hi, tap the button to confirm this is your email. The link works for 24 hours.` / `Didn't sign up for the <App> board? Ignore this email and nothing happens.` | `Confirm my email` → `/verify?token=` |
| `mail.reset` | `Reset your <App> password` | `Someone asked to reset the password for your account on the <App> board. The link works for 30 minutes.` / `Wasn't you? Ignore this email. Your password stays the same.` | `Choose a new password` → `/reset-password?token=` |
| `mail.invite` | `<Name> invited you to the <App> team` | `You can triage requests, reply to people and publish the changelog. Pick a password to get into the dashboard. The link works for 7 days.` / `<App>'s board runs on Lort.` | `Join the team` → `/dashboard/invite?token=` |
| `mail.test` (sent directly) | `Email works on <App>` | `This is the test email you asked for. Everything is set up.` | none |

## Tasks

### Task 1: The job queue
**Files:** `server/internal/schema/schema.go`, `server/internal/jobs/*`, `server/main.go`
**Interfaces — produces:**
```go
type Job struct { ID, Kind, Key string; Payload json.RawMessage; Attempts int }
type Spec struct { Kind, Key string; Payload any; Priority int; RunAt, ExpiresAt time.Time }
type Handler struct {
    Lane string
    Run  func(ctx context.Context, j Job) error
    Backoff []time.Duration
}
func New(app core.App) *Queue                              // has Now, for tests
func (q *Queue) Handle(kind string, h Handler)
func (q *Queue) Enqueue(app core.App, s Spec) (string, error)
func (q *Queue) CancelKey(app core.App, key string) (int, error)    // queued only
func (q *Queue) CancelLane(app core.App, lane string) (int, error)  // queued only
func (q *Queue) EnqueueOnce(app core.App, s Spec, cooldown time.Duration) (added bool, err error) // one waiting job per key
func (q *Queue) Reset(lane string, retryNow bool) error    // clears the pause and the failure count
func (q *Queue) Lane(lane string) LaneStatus               // Waiting, PausedUntil, PauseReason, FailedLastHour
func (q *Queue) Start(); func (q *Queue) Stop(wait time.Duration)
// Errors a handler may return to steer the queue:
type Pause struct { For time.Duration; Reason string; CountAttempt bool; Err error }
type Limit struct { MaxAttempts int; Err error }           // fail sooner than Backoff allows
```
**Build:**
- The collection, claim, retry, recovery, expiry and daily cleanup as in Key Decisions. An unknown kind fails with `no handler`.
- A panicking handler counts as a failed attempt and never stops its lane.
- `FailedLastHour` counts failed attempts in memory. A `Pause` without `CountAttempt` isn't a failure.
- A test entry point runs everything due once, synchronously, so no test sleeps.

**Tests (behaviours):**
- A future job doesn't run early; priority beats age; equal priority runs oldest first.
- Two workers claiming at once never get the same job.
- A failing job retries on its backoff, then becomes `failed` with `lastError`.
- `Pause` requeues without using an attempt and holds the whole lane; other lanes keep running; the paused job goes behind its equals.
- Five `EnqueueOnce` calls during a pause, and two at the same moment, leave one job.
- A job due one second from now, on the same day, waits. A retry past `expiresAt` becomes one last try before it.
- `Reset` ends a pause and runs waiting retries at once.
- An enqueue inside a rolled-back transaction leaves nothing.
- `running` jobs are queued again at start; cancelled and expired jobs never run; cleanup keeps recent rows.
- Stop waits for the current job, up to its limit.

**Done when:** `go test ./internal/jobs ./internal/schema` passes.

- [x] Task 1 complete

### Task 2: Mail settings, templates and sending
**Files:** `server/internal/mail/*`, `server/internal/site/site.go`, `server/internal/schema/schema.go`, `server/internal/config/config.go`, `server/internal/web/web.go`, `server/main.go`
**Interfaces**
- Consumes: Task 1's queue.
- Produces:
```go
type Input struct { Provider, From, Secret, Host, Username string; Port int }
type Status struct { … }                                   // the GET answer above
func NewService(app core.App, q *jobs.Queue, baseURL string, appName func() string) *Service
func (s *Service) On() bool
func (s *Service) Save(ctx context.Context, in Input) (Status, error)   // checks, then saves
func (s *Service) TurnOff() error
func (s *Service) Status() (Status, error)
func (s *Service) SendTest(ctx context.Context, to string) error
func (s *Service) SeedFromEnv(c config.Email) error
func (s *Service) QueueVerify(app core.App, user *core.Record) error
func (s *Service) QueueReset(app core.App, user *core.Record) error
func (s *Service) QueueInvite(app core.App, superuser, inviter *core.Record) error
type Domain struct { Name string; Verified bool }
func CheckResendKey(ctx context.Context, key string) (domains []Domain, sendOnly bool, err error)
```
**Build:**
- The `Queue…` methods do nothing when email is off, and apply the 60-second cooldown (not to invites).
- Handlers re-check before sending: email is on, the record exists, a verify's user is still unverified, a banned user gets nothing. A check that fails ends the job as done.
- Templates are embedded. Use tables and inline styles, light colours only, one 480px column. Header: the logo when it's a PNG, else the app name as text, because mail clients don't render SVG and Outlook doesn't render WebP.
- Button text on the primary colour: white or `#1e1a18`, whichever contrasts more. If neither reaches 4.5:1, darken the background until white does.
- `html/template` escapes names. Strip CR and LF from subjects and header values.
- `Features.Email` is `mail.On()`; read it from the app's settings inside `site.Load`, so `site` doesn't import `mail`.
- Add `LORT_RESEND_KEY=` and `LORT_SMTP_PASSWORD=` to the list hidden from Next.

**Tests (behaviours):**
- A send that times out before the server accepts it is retried; an error after acceptance is not.
- The sixth verify email in a day for one person, and the 31st in an hour for the board, are not queued; the sign-up still succeeds and invites still go.
- A name or subject with umlauts or emoji arrives intact in both parts.
- One full mailbox followed by a good address: the second email goes out at once.
- A server offering only LOGIN works; a public one without TLS is refused; the check gives up after 10 seconds.
- A failed save and a bad seed leave the live and the stored settings unchanged. Seeding works with no network.
- A name containing a web address appears nowhere in a verification email.
- Each error class, with 4xx and 5xx versions of quota wording, against a fake SMTP server in Go.
- At the limit, account emails queued later still go before lower-priority ones once the lane resumes.
- Email off: nothing is queued, nothing is sent, `sendmail` is never tried.
- A name like `<b>x</b>` is escaped, and a newline in the app name can't add a header.
- Every email has both parts, the right link on `LORT_URL`, and no unexpanded template field.
- Seeding runs once; a later change in Settings wins over `.env`; a bad seed logs and boots; an existing board without email can be seeded.
- An empty secret with a changed host is refused; status never contains the secret.
- Button contrast reaches 4.5:1 for all 8 presets, `#777777` and `#ffff00`.
- With the encryption key set, the raw `_params` row doesn't contain the password.

**Done when:** `go test ./...` passes.

- [x] Task 2 complete

### Task 3: Account email routes
**Files:** `server/internal/mail/hooks.go`, `server/internal/hooks/hooks.go`, `server/internal/api/email.go`, `server/internal/api/api.go`, `server/internal/team/team.go`, `server/internal/schema/schema.go`
**Interfaces**
- Consumes: Task 2's `Service`.
- Produces: the API in Exact Values; `team.Invite(app, email) (*core.Record, error)` and `team.InviteLink(baseURL string, su *core.Record) (string, error)`. The email handler uses `InviteLink` too.

**Build:**
- The PocketBase hooks from Key Decisions, and the verification email after sign-up.
- Invite: when email is on, queue it and answer `emailed: true`. The link is always returned, so "Copy invite link" keeps working. Copying a link for an existing admin must not send an email: only the Invite form passes `send: true`.
- Rate limits: `users:requestVerification` and `users:requestPasswordReset`, 5 per 60 s.

**Tests (behaviours):**
- Sign-up with email on queues one verify job; with email off, none; an `onBehalf` request, none.
- Verification and reset requests answer 204 with the same body for a known, unknown, verified and cooling-down address, and with email off.
- A superuser reset request answers 204 and sends nothing; an email-change request is refused.
- A second sign-in from another device sends nothing.
- A verified board user who is invited can't use their old password or session any more; an existing admin's session keeps working.
- The token from a sent verify email confirms the account through PocketBase's confirm endpoint; the reset token sets a new password.
- Through the proxy, the three token pages answer with `no-referrer`, and an opened link's token is nowhere in the logs table.
- Every email endpoint refuses anonymous visitors and board users.
- Each failure gives its exact sentence, and the provider's own text appears only in the log.

**Done when:** `go test ./...` passes.

- [x] Task 3 complete

### Task 4: The setup wizard's email step
**Files:** `server/internal/setup/emailstep.go`, `setup.go`, `envstep.go`, `terminal.go`, tests, `test/container.sh`
**Interfaces — consumes:** `mail.CheckResendKey`, reached through a new `Host.Mail` interface so tests can fake it.
**Build:**
- Question: `Send emails? (confirming accounts, password resets)`, default No. For `localhost` too.
- Yes prints the walkthrough: 1. Create a free account at https://resend.com. 2. Add your domain under Domains. 3. Add the DNS records it shows and wait until it says Verified. 4. Create an API key and paste it here. Then `Resend API key` (hidden input), then `Send emails from` with the default sender.
- `smtp` typed at the key prompt switches to host, port (default 587), username, password (hidden) and sender. The wizard mentions no SMTP option until the key has been refused once, since the spec calls the choice hidden; the README documents it.
- A domain that isn't verified warns and offers `Continue anyway? You can finish this in Settings later.`
- On a re-run with saved values, offer `Keep sending emails from <address>?`. A No removes the email lines from `.env`, so `envfile.File` needs `Unset`. If the volume already holds a database, add: `If this board already has email set up, change it in Settings → Email instead.`
- `AskSecret`'s note for non-terminals says "the password". Make it fit a key too.

**Tests (behaviours):**
- No leaves `.env` without email lines; Resend and SMTP answers write exactly their own variables.
- An invalid key asks again; a send-only key is accepted; no network offers to continue.
- Keeping, changing and removing saved values; lines the owner added survive; the secret is never printed.
- Ctrl-C or ended input during the step leaves `.env` unchanged.

**Done when:** `go test ./internal/setup ./internal/envfile` passes, and `bash test/container.sh lort` passes in CI.

- [x] Task 4 complete

### Task 5: Sign-up, verification and reset on the board
**Files:** the board files in the File Map
**Interfaces — produces:** `<CheckInbox email onDone />`; `AuthForm` gains `onSignedIn: (mode: AuthMode) => void` in place of `onDone`.
**Build:**
- **Check your inbox** (canvas `P-Auth`, step 2): `We're sending a link to <email>. Confirm it so we know it's yours. It can take a few minutes, so check spam too.`, `Resend the email`, `Don't have time? Skip for now`, `You can still suggest and vote.` Every control that sends shows progress, then `On its way to <email>`, and is off for 60 seconds with the seconds left. Keep the time per person, so closing the dialog doesn't reset it. When the account becomes verified in another tab, the step says `Your email is confirmed.` and offers Continue.
- **Forgot your password?** appears under the password on Sign in, only when email is on. It keeps the typed email, has `Back to sign in`, and after any successful answer says `If there's an account for <email>, a link is on its way. It works for 30 minutes.`
- **`/verify`:** heading `Confirm your email`, button `Confirm my email`. Success: `Your email is confirmed`, link `Back to the board`, and refresh the saved session if that person is signed in here. Bad or old link: `This link has expired`, with `Send a new one` when signed in and unverified, else `Sign in, then send a new one from Your profile.`
- **`/reset-password`:** when the link has expired and email is on, offer `Send a new link`.
- **Your profile**, when email is on and the address isn't confirmed: `<email> isn't confirmed yet` with `Send the email`.
- `Send a new link` opens the forgot form, filled from the token's `email` claim, as `dashboard/invite/page.tsx` does.
- **Only a 400 means the link expired.** Offline, 429 and 5xx keep the button or the form and show `errorMessage(err)`.
- Each new step moves focus to its heading and gives the dialog that title. Announce results with `role="status"`, not the ticking seconds.
- Remove the copy that waits for 3B.

**Tests (behaviours):**
- Email off: no inbox step, no forgot link, no profile row.
- Signing up from a sticker saves the vote even if the dialog is closed on the inbox step.
- Signing up inside Suggest something shows the inbox step, then the form. Signing in goes straight to the form.
- `/verify` calls nothing until the button is pressed; a lost connection keeps the button.
- Confirming on another device updates the inbox step and Your profile.
- The suggestion form never shows before the inbox step, and reopening the dialog doesn't show the step again.
- The completion toast says only "Marked as completed", with email on and off.

**Done when:** `pnpm typecheck && pnpm lint && pnpm test` pass.

- [x] Task 5 complete

### Task 6: Settings → Email and the invite
**Files:** the dashboard files in the File Map
**Interfaces — consumes:** the email API.
**Build:**
- Contents list: a **Services** group with Email. Voice and Spam protection still wait for Phase 5.
- Lede: `Account confirmations, password resets and admin invites.`
- **Off:** `Email is off` / `People can still sign up, suggest and vote.` with `Set up email`.
- **On:** `Connected through Resend` (or `Connected to <host>`) / `Sending as <address>`, with `Send a test email`, `Change` and, in the dialog, `Turn off email` behind a confirm (`Emails that are still waiting won't be sent.`).
- **Paused:** a line under the row, `Your provider's sending limit is reached. N emails are waiting and go out when it resets.` 
- **Failing:** when `failedLastHour` is above 0, `The last emails didn't go out. N are waiting.`, so the row never looks healthy while nothing is sent. Refetch the status every 30 seconds while the section is on screen.
- **Dialog:** Resend / Other SMTP as `Segmented`. Resend shows the four setup steps, the key and the sender. SMTP shows host, port, username, password and sender. A saved secret shows as the placeholder `Saved. Leave empty to keep it.` Validate on blur and submit; server refusals appear in the form. Success closes the dialog with the toast `Email is on.` Fill the sender with `suggestedFrom`. Save and Send a test email are off with a spinner while they run (`Checking the connection…`). The dialog needs its own `max-h` and scrolling, as `SuggestDialog` has: check it at 375x600.
- Test toast: `Sent a test email to <address>.`
- **Banner** on every dashboard page at 5 or more failures in the last hour, or when `broken` is true: `Emails aren't going out. Check your email settings.`, linking to `/dashboard/settings#email`. Never while email is off. Share the row layout with `FailedBanner` instead of copying it.
- **Invite dialog** when `emailed`: title `Invite sent`, `An email is on its way to <address>. You can also send them this link. It works for 7 days.`, with the link and Copy as today. The submit button reads `Send invite` when email is on.

**Tests (behaviours):**
- Each state (off, on, paused, loading, failed to load) shows the right text and controls.
- A saved secret never reaches the DOM; changing the host requires it again.
- The banner shows at 5 failures and not at 4, and shows when `broken` is true with none in the last hour.
- The invite dialog, with and without email.

**Done when:** `pnpm typecheck && pnpm lint && pnpm test` pass.

- [x] Task 6 complete

### Task 7: End-to-end mail and designs
**Files:** `web/e2e/*`, `web/playwright.config.ts`, `test/e2e-container.sh`, `.github/workflows/ci.yml`, `design/canvas/*`
**Build:**
- `mail-sink.mjs` is a dependency-free SMTP server on `:2525` (no sign-in, no TLS) with HTTP on `:2526`: `GET /messages?to=`, `DELETE /messages`, `POST /mode` with `ok`, `quota` (replies `450 You have exceeded your daily email sending quota.`), `mailbox` (replies `452 4.2.2 Mailbox quota exceeded` to addresses starting with `full`) or `reject`. It parses quoted-printable and multipart well enough to return the links. Playwright starts it as a `webServer`, in container mode too.
- In container mode Lort reaches the sink at `host.docker.internal`, so `test/e2e-container.sh` adds `--add-host host.docker.internal:host-gateway`.
- `email.spec.ts` turns email on through the API and **off again in `afterAll`**. The other specs sign people up and expect no inbox step.
- Designs, on the live canvas and in `design/canvas/`: update `P-Auth` (forgot password, `/verify`), update `D-Settings` (`#email` off and paused, the dialog, the new invite), and add `P-Email` with the three emails.

**Tests (behaviours):** sign up → email → confirm → verified; forgot → email → new password works; invite → email → dashboard; quota mode pauses and later resumes; axe on every new screen and dialog in both themes.
**Done when:** `pnpm e2e` passes locally, and all CI jobs pass.

- [x] Task 7 complete

## Manual Verification Checklist

**Shared setup:** three terminals from the repository root, on a fresh database.
1. `cd web && node e2e/mail-sink.mjs`
2. `cd web && pnpm install && pnpm dev`
3. `cd server`, delete `pb_data`, then in PowerShell: `$env:LORT_ADMIN_EMAIL="admin@lort.test"; $env:LORT_ADMIN_PASSWORD="correcthorse-dev"; go run .`

Browse http://localhost:4052, never :3000. Sign in at `/dashboard` with that admin. In Settings add a public board "Features" if there is none, and one sample request. Read mail at `http://127.0.0.1:2526/messages`. **"Turn email on"** below means: Settings → Email → Set up email → Other SMTP, host `127.0.0.1`, port `2525`, empty username and password, sender `updates@example.test`, save.

#### MV-1: With email off, nothing about email shows
- **Steps:** 1. In a private window, open the board, click Sign in, and look at both the sign-in and sign-up forms. 2. Create `off@example.com` / `correcthorse`. 3. Open Your profile.
- **Expected:** no "Forgot your password?", no "Check your inbox", no unconfirmed-email row. The sink has no messages.
- **Method:** Browser

#### MV-2: Turning email on
- **Steps:** turn email on, then click Send a test email.
- **Expected:** toast `Email is on.`, the row says `Connected to 127.0.0.1` and `Sending as updates@example.test`. Toast `Sent a test email to admin@lort.test.` The sink holds one message, `Email works on <app name>`, with HTML and text parts.
- **Method:** Browser + HTTP

#### MV-3: Wrong details are refused in plain words
- **Steps:** Change → port `2599` → save. Then sender `nope` → save. Then Resend with key `re_wrong` → save.
- **Expected:** `Couldn't reach the mail server. Check the host and port.`; `Enter a sender address like updates@yoursite.com.`; `Resend doesn't recognise that API key. Copy it again from Resend.` After closing, the working settings are still in place.
- **Method:** Browser

#### MV-4: The secret stays secret
- **Steps:** with an admin token, `GET /api/lort/email` and `GET /api/settings`; also check the server's log.
- **Expected:** no password or key in any of them. The first has `hasSecret`.
- **Method:** HTTP

#### MV-5: Sign-up and confirmation
- **Steps:** 1. Email on, private window: create `new@example.com`. 2. Open the link from the sink in the same browser. 3. Wait 5 seconds without clicking. 4. Click Confirm my email.
- **Expected:** step 1 shows `Check your inbox` with the address, and never the board's form first. In step 3 the account is still unverified in the avatar popover. Step 4 shows `Your email is confirmed`, and the first tab's inbox step says so too. Repeat with the link opened in a different browser: the first one catches up within 5 seconds.
- **Method:** Browser

#### MV-6: Resend and its cooldown
- **Steps:** sign up as another person, click Resend the email after 60 seconds, then post twice within 60 seconds to `/api/collections/users/request-verification`.
- **Expected:** the button counts down from 60 before it can be used. The sink has two messages for that person, not four. Both posts answer 204.
- **Method:** Browser + HTTP

#### MV-7: A vote made while signing up
- **Steps:** signed out, click a sticker, create an account, then close the inbox step with Escape.
- **Expected:** the sticker is voted and the count went up by one. It stays that way after a reload.
- **Method:** Browser

#### MV-8: Signing up inside Suggest something
- **Steps:** signed out, click Suggest something, create an account, click Skip for now.
- **Expected:** the inbox step shows first, then the suggestion form in the same dialog. Posting works.
- **Method:** Browser

#### MV-9: Password reset
- **Steps:** Sign in → Forgot your password? → `new@example.com`; follow the emailed link; set `newpassword1`; sign in with it. Repeat the request with `nobody@example.com`.
- **Expected:** both requests show the same sentence. Only the first sends an email. The new password works and the old one doesn't.
- **Method:** Browser

#### MV-10: Dead links
- **Steps:** open `/verify?token=bad` signed out and press the button; open `/reset-password?token=bad` and submit a password; reuse MV-9's link.
- **Expected:** `This link has expired` with a way forward, and no raw server text.
- **Method:** Browser

#### MV-11: Accounts from before email
- **Steps:** sign in as `off@example.com`, open Your profile, click Send the email.
- **Expected:** `off@example.com isn't confirmed yet`; a verification email arrives.
- **Method:** Browser

#### MV-12: Admin invite
- **Steps:** Settings → Team → Invite an admin → `sofia@example.com`. Follow the emailed link in a private window and set a password. Back in Team, click Copy invite link on Sofia's row.
- **Expected:** `Invite sent` with the link. The email names the inviting admin. Sofia reaches the dashboard. Copying sends no second email.
- **Method:** Browser

#### MV-13: The provider's limit
- **Steps:** set the sink to `quota`; sign up two people; look at Settings → Email; click Resend the email three times for one of them, over a minute apart; set the sink to `ok`; click Send a test email.
- **Expected:** `Your provider's sending limit is reached. 2 emails are waiting and go out when it resets.` After the test email both people get exactly one email, and the line disappears.
- **Method:** Browser + HTTP

#### MV-13b: One full mailbox doesn't stop the rest
- **Steps:** set the sink to `mailbox`; sign up `full@example.com`, then `fine@example.com`.
- **Expected:** the second person's email arrives within a few seconds. Settings doesn't mention a sending limit.
- **Method:** Browser + HTTP

#### MV-14: The queue survives a crash
- **Steps:** stop the sink, sign someone up, kill the Go server, start the sink and the server again.
- **Expected:** sign-up works while the mail server is down. The email arrives within about two minutes of the restart.
- **Method:** CLI + Browser

#### MV-15: The failure banner
- **Steps:** stop the sink, sign up five people, and wait up to 6 minutes on `/dashboard/requests`.
- **Expected:** `Emails aren't going out. Check your email settings.`, linking to the Email section. Start the sink and click Send a test email: the banner goes away and all five emails arrive.
- **Method:** Browser

#### MV-15b: The banner after one lasting failure
- **Steps:** set the sink to `reject`, sign up one person, and wait about 40 minutes until the last retry. Restart the server. Then set the sink to `ok` and click Send a test email.
- **Expected:** the banner shows after the last retry and still shows after the restart. It goes away after the test email.
- **Method:** Browser

#### MV-15c: Promoting a board user
- **Steps:** sign up and confirm `lena@example.com`; keep that window open. Invite `lena@example.com` as an admin.
- **Expected:** the open window is signed out on its next action, and the old board password is refused. Following the invite gives access to the dashboard, and comments made from there carry the Team badge.
- **Method:** Browser

#### MV-16: PocketBase sends nothing of its own
- **Steps:** sign in as `new@example.com` from a second browser with another user agent. Post `{"email":"admin@lort.test"}` to `/api/collections/_superusers/request-password-reset`.
- **Expected:** the post answers 204 and the sink has no new messages.
- **Method:** HTTP

#### MV-17: Turning email off
- **Steps:** with the sink stopped and one email waiting, Change → Turn off email → confirm. Start the sink. Reload the board. Then restart the server.
- **Expected:** the waiting email never arrives. The email controls are gone from the board, before and after the restart. Set up email offers the earlier host.
- **Method:** Browser

#### MV-18: Nothing promises 3B's emails
- **Steps:** with email on, complete a request from the triage bar and from the roadmap; read the sign-up form and the publish menu.
- **Expected:** the toast is `Marked as completed` (or names the request), with Undo working. No text says people will be told by email.
- **Method:** Browser

#### MV-19: The wizard
- **Steps:** run `docker build -t lort .`, then the wizard line from `test/container.sh` section 6 in an empty folder, answering `localhost`, `y`, `re_wrong`, `smtp`, `mail.example.com`, `587`, `me`, `secret`, `updates@example.com`, then the admin answers. Run it again and answer No to keeping email.
- **Expected:** the wrong key is refused in words. `.env` holds the four `LORT_SMTP_` lines and `LORT_EMAIL_FROM`, and no Resend line. The output never shows `secret`. After the second run the email lines are gone and everything else is the same.
- **Method:** CLI

#### MV-20: Seeding from .env
- **Steps:** start the server on a fresh database with `LORT_EMAIL_FROM=updates@example.test`, `LORT_SMTP_HOST=127.0.0.1`, `LORT_SMTP_PORT=2525`. Turn email off in Settings. Restart with the same variables.
- **Expected:** email is on at first boot and stays off after the restart.
- **Method:** CLI + Browser

#### MV-21: Keyboard, phone and both themes
- **Steps:** go through MV-5, MV-9 and the Settings dialog with the keyboard only, at 375px wide, in light and dark.
- **Expected:** focus is always visible and moves into each new step, nothing overflows, and axe reports no violations.
- **Method:** Browser

#### MV-22: Every existing page still works
- **Steps:** click through each public and dashboard page and control: board, request, roadmap, shipped, changelog, post, triage, merge, changelog editor with a post scheduled 2 minutes ahead, every Settings section.
- **Expected:** no console errors, and the scheduled post goes out on time.
- **Method:** Browser

#### MV-23: Real Resend `[user-only]`: needs your account, domain and key
- **Steps:** connect a real key, send a test email, then sign up with an address you own.
- **Expected:** both arrive in the inbox, not in spam, and look right in your mail app in light and dark.

#### MV-24: Resend's real limit reply `[user-only]`: needs a free account that has used its 100 emails for the day
- **Steps:** send one more email and read Lort's log line.
- **Expected:** Settings shows the paused line. If it doesn't, copy the log line into Implementation Notes so its wording can be added to the `limit` class.

## Out of Scope

- **3B** (decided with the owner on 2026-12-30, recorded in spec sections 4.2, 6.4 and 7):
  - It shipped, Changelog and Replies emails, notification switches, unsubscribe, subscriber counts, the 7-day rule.
  - One email per person per publish. Someone who suggested or voted on a request that shipped with the post gets one email that starts with their requests, followed by the whole post. Everyone else gets the post.
  - The post goes live at once and its emails wait 60 seconds. Unpublishing in that time cancels them.
  - A reserve of about 10 emails a day for account emails: once a limit has been hit, notifications stop about 10 short of the number that went out that UTC day. Otherwise a big post would leave none for password resets until it's done.
- The `email.failed` webhook (Phase 4). Final failures already pass through one place in the queue.
- A `lort reset-settings` command for a lost encryption key. Phase 5 is the better place, next to backups and restore.
- Changing an account's email address; email sign-in codes; password reset by email for admins.
- Turning the caps into settings; bounce and complaint handling, open and click tracking, a per-day cap setting.
- Moving the changelog and trending crons into the queue.

## Implementation Notes

(The executor fills this in: what was built, deviations, review rounds, verification, and what 3B needs.)

### Differences in execution

Interfaces later work uses, beyond the plan's:
- **`jobs`:** a handler can return `jobs.Skip{Reason}` to end a job as `done` without its work having happened (the check before sending failed). The reason goes in `lastError`, so `broken` only counts real sends as a success. New: `Broken(lane)`, `RecordDone(app, lane, kind)`, `HasWaiting`, `CountSince`, `RunDue` (tests) and `Cleanup`. `Enqueue` returns an error for a kind nobody handles; a stored job whose kind has gone fails with `no handler`.
- **`mail.Bind(app, service)`** holds every email hook, including the one that queues the verification after a sign-up, so `internal/hooks` is unchanged.
- **`team.InvitePath`, `ResetPath`, `VerifyPath`** are the token pages' addresses. `web.KeepTokensOutOfLogs` and the `no-referrer` rule share one list (`holdsToken` in `web.go`): add 3B's unsubscribe page there if its address holds a token.
- **Web:** `AuthForm` also takes `onSigningUp(email)`, called after the account exists and before it is signed in, because `onSignedIn` comes too late to stop the suggestion form flashing. `refreshUser()` (`lib/auth.ts`) replaces the SDK's `authRefresh()`, whose late answer could sign someone back in after they signed out. `AlertBar`/`AlertRow` are the shared banner layout, `emailProblem` (`lib/email.ts`) the shared address check, and `SendButton`/`useSendCooldown` the 60-second button.

Behaviour that differs or that the plan left open:
- **Queue, one job holding the lane:** besides `runAt` at the end of the pause, a job that pauses its lane twice running waits 5 seconds more. Otherwise a priority-0 job would go first after every pause, for up to an invite's 7 days.
- **Queue, `Reset` during a send:** a try that began before `Reset` doesn't pause the lane or count as a failure; its job runs again at once. `Reset(retryNow)` moves only jobs that were tried before (an attempt or a `lastError`), so 3B's delayed jobs keep their time.
- **Cleanup** keeps each lane's latest success past 7 days, or an older failure would make `broken` true again.
- **Error classes:** a reply that names a rate limit ("Rate limit exceeded") is `rate`, although `limit exceeded` also matches, unless it also mentions a quota or a daily, monthly or sending limit. The `recipient` wording isn't looked for in the greeting or the sign-in.
- **`SendTest`** answers `You just sent a test email. Try again in a few seconds.` during its cooldown. Other sentences the plan had no text for: `Enter your Resend API key.`, `Enter the password for this mail server.`, `Enter your mail server's address and port.`, `Email is off. Set it up first.`
- **Wizard, saying No to the saved sender** asks `Set up a different email sender instead?` (default No), which is how a saved one is changed. **MV-19's second run has this one extra question: press Enter.**
- **Inline errors on blur** only show for a field that has something in it. An error appearing under an empty field moved "Sign in" and "Forgot your password?" while they were being clicked, and the click was lost. "Sign in" already had this bug.
- **`/verify` with an old link when the signed-in address is already confirmed** says so instead of offering a new email.
- **`/reset-password` with a refused link** replaces the form with `This link has expired`, because retrying can't work. With email off it says to ask the team.
- **The intro on `/feedback`** ("tells you when it ships") stays: it's the spec's text and doesn't mention email.
- **Designs:** the states of Settings → Email, its dialogs, the banner and the new invite are on a board of their own, `D-Settings-Email`, instead of inside `D-Settings`, which stays one coherent page. `D-Settings`' email row and `P-Auth`'s first two cards keep the 3B wording, which 3B switches to.
- **e2e:** `LORT_E2E_WEB_PORT` moves Next off port 3000.
- **Primary button hover** (`components/ui/button.tsx`): it faded towards the page, which dropped white text on the default pink below 4.5:1 in light. It now shifts away from the text colour instead. The bug was older; axe found it in the new dialogs.

Checks and what's open:
- Passed: `gofmt` on the changed files, `go vet`, `go test ./...` (no `-race`: no C compiler here), `pnpm typecheck`, `lint`, `test` and `build`, `test/wrapper.test.sh`, `test/container.sh` (50 checks), and `pnpm e2e` from source: 126 of 128, then the two failures fixed and `email.spec.ts` run again in light. The suite then ran in full against the image: 126 of 128.
- **Open, not from this phase:** `changelog.spec.ts` "a post scheduled a minute ahead goes live by itself" fails against the image on this Windows machine, in both themes. PocketBase's minute timer fires a few ms before the minute there (`publishedAt` was 05:42:59.992), so a post due at :00 waits for the next tick, nearly a minute later, and the test's 90 seconds run out. Posts do go out. The code and the test are unchanged since Phase 2B.
- Playwright's own Chromium build (1260) isn't installed on this machine; the runs used the installed 1259.

### Differences after verification

Round one (report on `32348a1`): 22 of 25 checks passed. MV-11, MV-21 and MV-22 failed; these are the fixes, with two findings from outside the checks.

- **MV-11, the unconfirmed-email row:** the cause was `refreshUser()`. It returned false when another refresh had already changed the token, and React's double-run effects in development always make two. A new unit test under `StrictMode` failed on the old code. Any overlap, another tab included, could hide the row in production. It now returns true when the same person is still signed in, because every way the token changes also brings a fresh record. It still saves nothing for a session that ended.
- **MV-21, Settings at 375px:** the page's grid column can now shrink, and the Team rows wrap their buttons below the name. The email dialog's buttons use `DialogFooter`, so they stack on phones. Once the column shrinks, the Boards table no longer fits it, so each board takes two lines with labelled switches when its card is under 512px wide (a container query). That also fixes the older finding about unreadable board names at 1024px and the sideways scroll at 768px, where longer names are still cut inside their field.
- **MV-21, nested `<main>`:** `SidebarInset` is a `<div>`, since every dashboard page has its own `<main>`. That left the phone top bar outside any landmark, so it is a `<header>`, and the sidebar is a navigation landmark named "Dashboard". On the public pages the "Get your own board" card moved into the footer for the same reason. The changelog editor's `<main>` now holds its top bar too. `expectAccessible` now also checks axe's three `main`/uniqueness landmark rules and `region`.
- **MV-21, focus:** the account dialog returns focus to what opened it, or to the account menu when that button is gone (Sign in). Inside Suggest something, the form that follows a sign-in step focuses its Title; it had the same problem.
- **MV-22, "expected a native button":** a link that looks like a button is now a `Link` with `buttonVariants`, never `Button render={<Link>}`. Fixed everywhere it was used, not only on the two new pages.
- **MV-22, hydration on `/dashboard/requests`:** older than this phase. The sidebar asks for the same counts, and the page hydrates later because it is inside `<Suspense>`. New `useHydrated()` (`lib/use-hydrated.ts`): use it on such a page for any query the dashboard shell also runs.
- **Inviting yourself** is refused by the server with `You're already on the team.` (400), whatever the letter case, and nothing is queued. Inviting anyone else again still works.
- **Designs:** `D-Settings-Email` has two new states: 9 (your own address) and 10 (the phone layouts).
- **Round two** (report on `0444e95`): all 12 checks passed, with one finding fixed since. "Invite sent" ran off a 375px screen when the address was long. `DialogContent`'s column can now shrink and dialog titles and descriptions break long words, so this holds for every dialog. The invite e2e test uses a long address and measures the dialog at 375px.
- **Final checks:** `gofmt` on the changed files, `go vet`, `go test ./...`, `pnpm typecheck`, `lint` and `test` (273), `test/wrapper.test.sh` (18), `test/container.sh` on a fresh image (50) and the full `pnpm e2e` from source in both themes (128 of 128) all pass. Not run: e2e against the image and the PowerShell wrapper tests.
- **Left for later:** on phones, the dashboard menu's first Escape can close a tooltip instead of the menu, and the menu stays open after choosing a section. Neither is from this phase. At 768px, longer board names are cut inside their field.

### Differences after review rounds

Round one (CodeRabbit-Plus on `1d9fdaf`): eight findings, seven fixed, one declined.

- **A board cap on reset emails** (Key Decisions, "Caps on account emails"): resets for **unconfirmed** accounts are refused once the board has queued 30 resets in the last hour. Confirmed accounts are never refused by it, so junk accounts can't block a real person's recovery. `verifiesAnHour` is now `boardAnHour`.
- **Changed passwords:** a reset or invite job's payload also holds `revision`, a hash of the record's `tokenKey`. If the password changed since it was asked for, the job is skipped, so a used invite or an already reset password gets no fresh link. Asking again updates a waiting job's payload.
- **One unfinished job per key:** `EnqueueOnce` and `HasWaiting` count `running` jobs as well as queued ones (Key Decisions, "One waiting job per key"), so a resend during a try can't send twice.
- **Turning email off:** `CancelLane` cancels running jobs too, and a cancelled job is never queued again. A try already under way still finishes, and is saved as done if it succeeds. Both enqueue paths check `On()` inside their transaction.
- **Provider** (Task list and `GET /api/lort/email`): `resend` now means host, port and username all match the preset, so "Other SMTP" pointed at `smtp.resend.com` on another port stays "Other SMTP".
- **`.env` permissions:** `envfile.Write` removes group and other access from `.env` and `.env.previous` before writing into them, and refuses if it can't. Windows ACLs are left alone.
- **`/reset-password`** drops this browser's saved session when it belongs to the account whose password was just reset.
- **Declined, "require an encryption key before saving a password":** spec 1.4 says that with `LORT_TLS=off` and no key (local development) settings stay plaintext until a key is added. Setup always writes a key.
- **CI:** `TestCheckGivesUp` set the fake mail server's `Silent` without its lock, which the race detector caught.

Round two (on `1d468d1`): seven findings, five fixed, two declined, one declined in part.

- **A request during a try** (`jobs`): if `EnqueueOnce` gives a running job a new payload, a try that ends it leaves it queued again with no attempts used. A retry uses the deadline as it is now, not as it was claimed.
- **Stale requests:** a reset or invite whose record is from before a password change is dropped inside the enqueue transaction, so it can't overwrite a newer one.
- **Turning email off** marks it off inside the transaction, before the settings reload, and reloads the saved settings if the transaction fails.
- **`/reset-password`:** the new `dropEndedSession` (`lib/auth.ts`) asks the server whether this account's saved session still works and drops it if not, which also covers a token refreshed during the reset.
- **`envfile`:** `.previous` is emptied only after its permissions are tightened. **Declined:** replacing `.env` with a new file. It is written in place to keep its owner and ACLs, and the attack needs a reader that opened the old file before setup ran.
- **Declined, rows queued before `revision`:** the `jobs` collection is new in this phase, so no released board has any.
- **Declined, saving the chosen provider:** "Other SMTP" with Resend's host, port and username is the Resend preset, and checking it as Resend is right.
- **CI:** one test file in round one's commit wasn't gofmt-clean.

### Differences after polish

The owner passed MV-23 (real Resend) and asked for the emails to read as coming from the app's feedback board, not the app. This replaces the wording in **Exact Values → Emails** and MV-2.

- Every email calls its sender `<App> feedback board` (`brand.BoardName()` in `mail/render.go`): the From name, the header, the footer (`Sent by the <App> feedback board.`) and the plain-text signature. 3B's emails should use it too.
- With a logo, the header is the logo with `<App> feedback board` under it.
- Subjects: `Confirm your email for the <App> feedback board`, `Reset your <App> feedback board password`, `<Name> invited you to the <App> feedback board team`, `Email works on the <App> feedback board`.
- Body lines: `Didn't sign up for the <App> feedback board?…`, `…your account on the <App> feedback board.…`, `The <App> feedback board runs on Lort.`
- `P-Email` shows the new wording, on the canvas and in `design/canvas/`.
