# Lort Phase 3B: Notification Emails Implementation Plan

> **Execution workflow** — Use `pro-skills:executing-plans` for session roles, manual verification, and recording deviations. The executor implements the tasks with TDD and tracks them with the checkboxes.

**Goal:** People hear by email when an idea they wanted ships, when a changelog post goes live and when the team replies, and can stop any of it in one click.
**Specs:** `.superpowers/specs/2026-10-15-lort-design.md`: 3 (`users`, `changelogs`, `jobs`, `notices`), 4.2, 5.1 (changelog, sign up, profile), 5.4, 6.4 (publish menu, after publishing), 6.6 (Email), 7, 9, 11, 12, 13 (phase 3B). Canvases: `P-Auth`, `P-Changelog`, `P-Email`, `D-Settings`, `D-Settings-Email`, `D-Changelog-Editor`, `D-Roadmap`.
**Architecture:** `server/internal/mail` gains three email kinds, one audience query and the unsubscribe logic. Shipped and reply emails are queued per person, in the transaction that causes them. A changelog post queues one fan-out job that waits out the unpublish window and then queues an email per person. `requests` and `changelog` only know small notifier interfaces, which `mail.Service` implements. A new `notices` collection records who has been told what, apart from the job queue. The queue gains a hold on low-priority jobs, which keeps part of a provider's daily limit for account emails.
**Tech Stack:** As in 3A: Go + PocketBase v0.40.6, goldmark (already a dependency), Next.js, shadcn/Base UI, Tailwind 4, TanStack Query, Vitest, Playwright + axe. No new dependencies.

This is plan 2 of Phase 3. Plan 1 (`2026-12-30-phase-3a-email-foundation.md`) is merged; read its Key Decisions before touching `jobs` or `mail`.

## Global Constraints

- `CLAUDE.md` frontend rules: shadcn components from the CLI only, Tailwind utilities on Lort's tokens, no component CSS, never copy `design/` code into `web/`. Base UI uses `render={…}`, not `asChild`.
- When email is off, none of it exists in the UI and nothing is queued. Never show a disabled control for it. (The unsubscribe page and endpoint are the exception: links in old emails keep working.)
- Notifications go only to people who are verified, not banned and opted in, and only about requests they can open.
- The browser never shows raw server or provider text (spec 11).
- Job payloads hold record ids only: no tokens, addresses or rendered text.
- Emails speak for the owner's app and call their sender `brand.BoardName()`. "Lort" doesn't appear in them.
- WCAG 2.2 AA in both themes, full keyboard operation, `prefers-reduced-motion`.
- After every task: `gofmt`, `go vet ./...`, `go test ./...` (no C compiler here, so CI runs `-race`), `pnpm typecheck`, `pnpm lint`, `pnpm test`.
- Branch `phase-3b-notifications`, one PR. Review rounds, docs commit and merge follow `CLAUDE.md`.

## File Map

**Server**
- `internal/schema/schema.go`: `users.unsubscribeToken` index and backfill, `users.notify` hidden, the `notices` collection, `changelogs.completedRequests`, `jobs.ownFault`, `settings.emailDayLimit` and `emailDayLimitAt`.
- `internal/jobs/queue.go`: `CancelPrefix`, `Hold`, `Limit.OwnFault`; `cleanup.go`: one pass instead of one per row.
- `internal/mail/audience.go` (create, + test): who gets what, and the counts.
- `internal/mail/notices.go` (create, + test): who was told what, who is still owed it.
- `internal/mail/notify.go` (create, + test): the notifier methods, the fan-out, the late announcement and the three send handlers.
- `internal/mail/markdown.go` (create, + test): a post's markdown as email HTML and as text.
- `internal/mail/unsubscribe.go` (create, + test): tokens, kinds, switching off.
- `internal/mail/reserve.go` (create, + test): the learned daily limit.
- `internal/mail/{render,message,send,settings,classify,hooks}.go`, `templates/`: modify.
- `internal/requests/service.go`: `Notifier`, called from `changeStatus`, `UndoComplete` and `Merge`; the cause of a completion; `With(tx)`; `Change.People`.
- `internal/changelog/{service,lifecycle,hooks}.go`: `Notifier`, called from `publish`, `Unpublish` and the delete hook; `PublishResult.People`.
- `internal/hooks/hooks.go`: the reply email on `onCommentCreate`, and the profile's email switches.
- `internal/api/{email,changelog,api}.go`: unsubscribe and audience routes.
- `internal/web/web.go`: two more paths in `holdsToken`.
- `internal/setup/emailstep.go`: the question's wording.
- `main.go`: wiring.

**Web**
- `lib/api.ts`, `lib/query.ts`, `lib/auth.ts` (`User.notify`), `lib/notify.ts` (create: kinds, labels, defaults).
- `app/(board)/unsubscribe/page.tsx` (create, + test).
- `components/board/`: `public-request.tsx`, `profile-dialog.tsx`, `check-inbox.tsx`, `auth-form.tsx`, `changelog/changelog-list.tsx`.
- `components/dashboard/`: `use-triage.ts`, `roadmap/use-roadmap-move.ts`, `settings/email-section.tsx`, `changelog/posts-page.tsx`, `changelog/editor/publish-menu.tsx`, `changelog/editor/editor-page.tsx`.
- `e2e/notifications.spec.ts` (create), `e2e/helpers.ts`, `e2e/mail-sink.mjs`, `e2e/a11y.spec.ts`.

**Other:** `design/canvas/*` and the live canvas, `README.md`.

## Key Decisions & Gotchas

**Who gets an email**
- **One audience query** in `audience.go` decides eligibility for every kind: `verified`, not `banned`, and the kind's switch not off. The count in a toast, the fan-out and the check before sending all use it (the last with `AND u.id = …`), so they can't disagree.
- `users.notify` is JSON `{shipped, changelog, replies}`. **Missing, null or malformed means on**; only an explicit `false` is off. Guard `json_extract` with `json_valid` so one bad row can't fail the query.
- About a request, a person must also be able to open it: it is visible on a public board, or they wrote it, or they are on the team. A hidden request's voters get nothing. This matches `canSee` in `requests/service.go`.
- **The person who did it gets no email about it**: the admin who completed the request, or who wrote the reply. The changelog email does go to the admin who published, like to any subscriber. For requests a post completed, the fan-out reads who did it from each request's latest `status_changed` row in `activity`, since it may run for another admin or the cron.
- "Verified subscribers" is the audience of `changelog`. It includes the team.
- Requests completed before this version, or while email was off, are never announced later.

**Who was told what: `notices`** (owner's decision: kept apart from the job queue)
- Fields: `user` (relation, cascade delete), `kind` (`request` or `post`), `subject` (that record's id, as text), `job` (the job id that carries it, as text), `sentAt` (empty until the email was accepted), `created`, `updated`. All rules nil. Unique index on `(user, kind, subject)`; indexes on `(kind, subject)` and `(job)`.
- **Queueing an email writes its notices in the same transaction:** one per request it will name, plus one for the post. An existing row is reused: new `job`, `sentAt` emptied. Replies don't need any.
- **After a successful send the handler sets `sentAt`** on the notices for what that email really named. Nothing else ever marks a notice, so a cancelled, skipped, expired or failed email leaves its notices unsent without any clean-up.
- A notice is **on its way** when `sentAt` is empty and its job is queued or running (join on `jobs.id`). It is **owed** when `sentAt` is empty and its job isn't, or is gone.
- **Told about a request** means on its way, or sent after the request last became Completed, or sent in the last 7 days. So reopening and completing again within a week tells nobody twice, whichever email told them first, and a later completion does.
- **Told about a post** means on its way, or sent in the last 7 days.
- Before sending, drop anything whose notice no longer names this job or already has `sentAt`. That also catches a job that runs twice.
- Nothing prunes the table, and the product rules don't depend on how long jobs are kept. Keep every read and write of it in `notices.go`.

**Shipped (one request)**
- Queue one `mail.shipped` job per person, **inside `changeStatus`'s transaction**, with key `shipped:<request>:<user>` and `runAt` 65 seconds out. The number of rows is the number in the toast. Votes cast during that minute are ignored.
- The 5 seconds over `UndoWindow` cover an Undo that is accepted in its last second while the worker is claiming. The handler still checks that the request is Completed.
- Every way out of Completed cancels the waiting jobs in its own transaction: `UndoComplete`, `changeStatus` with `from == completed`, and `Merge` for the source. Each uses `CancelPrefix("shipped:<request>:")`.
- Leave out people who were told about the request already. An undone completion leaves its notices owed, so completing again does send.
- **Every completion reaches the notifier, with its cause** (`ByTeam` or `ByPost`), so Phase 4's webhooks can't miss the ones a post makes. `mail` queues nothing for `ByPost`: the post's own emails cover it. Today `changelog.publish` builds `requests.New(tx)`, which would have no notifier; give `requests.Service` a `With(tx)` that keeps it.

**Changelog**
- `publish` queues one `notify.changelog` job (key `changelog:<post>`), 75 seconds out. It can't queue per person straight away: a big list would hold the write lock during the click.
- **Why 75 and not 60:** the editor's Unpublish waits 10 seconds in the browser before it calls the server. At 60, a click at second 55 would arrive after the emails had started.
- The fan-out runs in **its own lane, `notify`**. In the `email` lane it would wait behind a limit pause, and its success would count as a sent email and clear `broken`. `TurnOff` must cancel both lanes, and the fan-out checks `On()` again inside its transaction.
- The fan-out uses the emails' `backoff`. A handler without one fails for good on its first error. A final failure in the `notify` lane also makes `broken` true, or a post could reach nobody while Settings looks healthy; `recovered()` records a success in both lanes.
- The fan-out queues people in random order. In database order the newest accounts would always be last, and would be the ones who miss out when a limit holds things up.
- **The fan-out is one transaction that leaves the post in a state where running it again does nothing**, because delivery is at least once. It reads the post, queues the emails with their notices and sets `lastEmailedAt`. After a crash the second run finds everyone told.
- `changelogs.completedRequests` (JSON list of ids) holds the requests this post completed. `publish` adds to it, and it is never emptied by sending: whom to tell is that list minus who was told. So unpublishing within the minute, attaching one more request and publishing again tells everyone once, about all of them. Ignore ids whose request isn't Completed any more.
- **Only requests still attached are "in this update".** The fan-out announces the ones detached meanwhile with `mail.shipped`, and a changelog email drops ids its post no longer lists when it sends.
- Write `lastEmailedAt` and `completedRequests` with a column update on `tx`, not through the record. They aren't edits, so they must not touch `revision`, `updated` or the live-post checks.
- The post is **due** when `lastEmailedAt` is empty or at least 7 days old. Then it goes to every subscriber not told about it, and `lastEmailedAt` becomes now. Otherwise it goes only to those still owed it, and `lastEmailedAt` stays. In the fan-out, each person gets at most one email. "Untold requests" are ones from `completedRequests` that they wrote or voted for, weren't told about, and want to hear about:

| Person | Gets the post | Doesn't get the post |
|---|---|---|
| has untold requests | `mail.changelog` with those requests first | `mail.shipped` listing them |
| has none | `mail.changelog` | nothing |

- Keys: `changelog:<post>:<user>` and `shipped:<post>:<user>`. Turning `shipped` off leaves the plain post; turning `changelog` off leaves the shipped email.
- **Unpublishing after the emails have started** cancels the ones not sent yet (`CancelPrefix("changelog:<post>:")`), since their link would be dead. On a free plan 400 emails take days, so this is common. Those people are then owed the post, so **publishing again within 7 days sends the rest**. Nobody gets it twice, and a typo fix doesn't cost most people their email. People who signed up in between don't get it.
- Unpublishing leaves `mail.shipped` jobs alone once queued, because those requests stay Completed.
- **An unpublished post still announces what it completed** (owner's decision). `Unpublished` queues `notify.completed` with the post's `completedRequests`, key `completed:<post>`, 24 hours out. It sends each person one `mail.shipped` with the requests they weren't told about. Publishing again cancels it. Deleting the post moves it to now: read the list in the delete's own transaction, before the record goes. The payload holds the ids because the post may be gone by then.
- When email is off, `Published` does nothing, not even `completedRequests`, and `TurnOff` empties that list on every post and deletes the unsent notices: turning email off drops what was waiting for good. Turning email on later and republishing emails everyone, because `lastEmailedAt` is still empty.
- Scheduled posts go through the same `publish`, so the cron needs nothing.

**Replies**
- A public comment by a team profile queues `mail.reply` at once, for the request's author and everyone with an earlier public comment there. Key `reply:<comment>:<user>`. Recipients are few, so no fan-out.
- `onCommentCreate` opens a transaction around `e.Next()`, like `onRequestCreate`, and queues inside it, after the save. A deleted comment makes the job a `Skip`.
- Comments are plain text with line breaks. Escape them and keep the breaks; don't run them through markdown.

**Sending**
- **Check again before every send**, and end as `jobs.Skip` if it no longer holds: email on, person still in the audience, request still Completed and openable, post still published, comment still there and not internal. For a list of requests, drop the ones that fail; skip the email only when none is left. A changelog email whose requests all fail still goes out as the plain post.
- Priorities: reply 10, shipped 11, changelog 12. A reply can't wait five days behind a changelog. Everything expires after **14 days** (owner's decision), about 1,260 emails on Resend's free plan. That is longer than the 7 days between rounds, but publishing again needs an unpublish first, which cancels what is left of the old round. Retries use the existing `backoff`.
- **An expired notification is a lost email, so show it:** `GET /api/lort/email` counts the ones that expired in the last 7 days, and Settings says so.
- `Message-ID` for notifications is `<job id@domain>`, so a duplicate after a crash is recognisable as the same message.
- **No `Resend-Idempotency-Key`.** 3A suggested it, but Resend refuses a reused key whose body differs, and doesn't say what an SMTP client sees then. An edited app name or logo is enough to differ. A crash between sending and saving can send one email twice. Accepted.
- **One dead address isn't a broken mail server.** With real lists, five bad addresses would raise the "Emails aren't going out" banner. Failures of class `recipient` no longer count in `failedLastHour` or `broken` (`Limit.OwnFault`, stored in a new `jobs.ownFault` bool; don't encode it in `lastError`, which already has meanings). Today `steer` returns a temporary recipient failure as a plain error, so wrap that one too, with enough attempts to keep its full backoff. Add `5.1.1`, `5.1.2`, `5.1.3`, `5.1.6` and `5.1.10` to that class at the `RCPT` step only: elsewhere `5.1.x` can mean the sender.
- Each email opens its own SMTP session, as today. 5,000 people take an hour or more; account emails go between them. Reusing sessions is out of scope.
- **`Cleanup` recomputes the lane's latest success for every old row**, with no index on `updated`. With thousands of rows that blocks every other write for seconds. Read each lane's latest success once, then delete.

**The reserve for account emails**
- When a `limit` reply arrives, remember how many emails went out in the provider's day. From then on, notifications stop at that number minus 10. Account emails carry on.
- **The provider's day is the UTC calendar day for Resend, and the last 24 hours for every other server** (owner's decision; Google Workspace and Amazon SES count that way). Use the same window for learning and for checking. For Resend the hold lasts until the next UTC midnight. For others it lasts until enough emails are older than 24 hours to be under the line again; run the check again then. One function returns the window's count and when it frees up.
- Count sent emails from `jobs` (`done`, empty `lastError`, `mail.%`, updated within the window), so a restart doesn't forget them. Store the number in `settings.emailDayLimit` and the time in `emailDayLimitAt`, for the same reason.
- **Learn only from a daily limit.** A monthly limit hit after 12 emails would otherwise hold a board at 2 a day. Learn when the reply says `daily`, `per day` or `24 hour`, or when the provider is Resend and the reply doesn't say `month`. Ignore fewer than 20 emails in the window. **Only when `classify` itself says `limit`**: `steer` also turns the third "too many requests" in a row into a limit, and that says nothing about the day.
- While a learned number is still valid, a lower one doesn't replace it: the owner's app may share the account and use up most of one day.
- Store the number and the time with a column update when the number changes **or the stored one has expired**. The limit is usually the same number again, so comparing numbers alone would leave it expired forever. Saving the whole settings record could overwrite a branding edit made at the same moment.
- **The number expires after 7 days**, or an owner who upgrades their plan stays capped for good. Saving the email settings or turning email off clears it at once. **A successful test clears it only when the window already held at least that many emails before it**, which proves the limit went up. A test that passes below the line proves nothing, and clearing then would let notifications use up what is kept for password resets. So `recovered()`, which both share, has to know which of the two called it.
- The hold belongs in the queue: a handler returns `jobs.Hold{Until, From: 10}`, the job goes back with no attempt used, and `claim` skips jobs with priority ≥ `From` until then. Requeueing 400 jobs one at a time would be 400 writes and would lose their order. It lives in memory; after a restart the first notification sets it again.

**Unsubscribe**
- `unsubscribeToken`: 32 random characters, set by a model-level create hook on `users` so every route gets one, and backfilled in `schema.Ensure` for existing rows. Unique index where not empty. The field is Hidden, so PocketBase never returns it and ignores it from non-superusers.
- The token only switches emails off. It doesn't expire, because people unsubscribe from old emails.
- **Never unsubscribe on GET**: scanners open links. The header's address takes the one-click POST; a GET there redirects (303) to the page, which asks for a button press.
- The one-click POST has the form body `List-Unsubscribe=One-Click`, no cookies and no JSON. Read `token` and `kind` from the query string only, and answer 200 directly, never with a redirect.
- Add `/unsubscribe` and `/api/lort/unsubscribe` to `holdsToken`. The API route doesn't pass through `secure()`, so set `Referrer-Policy: no-referrer` on its redirect itself.
- Re-read the user inside the transaction before changing `notify`, and change only the kinds asked for.
- **`users` records are public** (`ListRule ""`), and hiding `notify` only from the output isn't enough: anyone could still filter the list by it, directly or as `author.notify`. Mark the field **Hidden**, also on existing boards (`add()` skips fields that exist), and `Unhide` it in an `OnRecordEnrich("users")` hook for its owner. Sign-in, `auth-refresh` and the person's own update run that hook. `GET /api/lort/team/me` doesn't, so unhide it there too.
- **PocketBase silently drops Hidden fields from a person's own update**, so the profile sends its switches as `emails`, a key that isn't a field (like `onBehalf`). An `OnRecordUpdateRequest("users")` hook checks that each is a boolean, re-reads the person in a transaction and changes only the kinds sent. Merging on the server also means a switch saved here can't undo an unsubscribe made on another device a moment ago.

**Rendering a post**
- Render with goldmark and GFM, without `WithUnsafe`: raw HTML is dropped and `javascript:` links are emptied. Move the parser setup somewhere both `changelog/excerpt.go` and `mail` can use, rather than making a second one.
- Mail apps drop stylesheets, so styles go inline, as node attributes set by an AST transformer. Fenced and indented code blocks don't render attributes in goldmark v1.8.8, so they need their own renderer. That renderer must escape every line itself: leaving out `WithUnsafe` protects only goldmark's own.
- Same image rule as `markdown.tsx`: only `/api/files/changelogs/` images, made absolute with the `1600x0` thumb (not for GIFs), `max-width:100%`. Drop all others. Site links starting with `/` become absolute.
- **Gmail cuts long emails**, which would hide the unsubscribe link. If the HTML is over 90 KB, send the excerpt and the button instead of the body.
- The text part is the post's markdown with images removed and links absolute. It already reads well.
- Request titles are written by strangers. Escape them, put them on one line, and never make them the link text of anything but their own request.

**Web**
- **The saved user is stale after unsubscribing on another device.** Refresh it when Your profile opens, so the switches show the truth.
- **Each switch saves when it's flipped**, like the switches in Settings: it moves at once, sends only its own kind, and goes back with a message if that fails. It can't be flipped again while it's saving. Name and picture keep the Save button, and a switch must not save or reset what is typed there.
- `completionToast` is the one place for the count. Both callers pass the server's `StatusChange`.
- **The publish menu must never understate what will be sent.** It asks the server (`/audience`) each time it opens. With email on, show a skeleton line of the same height and keep Publish now off until the answer arrives; if it fails, show the sentence without a count and allow publishing.
- **People open these links signed out, on a phone.** An author's hidden request then says "That idea isn't here" with no way in. When the request is a 404 and nobody is signed in, `public-request.tsx` offers Sign in, and loads the request again afterwards.

## Exact Values

**Kinds:** `shipped`, `changelog`, `replies`; `all` for unsubscribing only. **Job kinds:** `mail.shipped`, `mail.changelog`, `mail.reply` (lane `email`), `notify.changelog`, `notify.completed` (lane `notify`).

**Payloads:** `mail.shipped {user, requests[]}`, `mail.changelog {user, post, requests[]}`, `mail.reply {user, comment}`, `notify.changelog {post}`, `notify.completed {requests[]}`.

**API**
- `POST /api/lort/unsubscribe?token=&kind=` → 200 `{}`; unknown token 404; unknown kind 400. No sign-in.
- `GET` on the same address → 303 to `/unsubscribe?token=&kind=`.
- `GET /api/lort/changelogs/{id}/audience` (superuser) → `{people, rest, emailedAt, shipped, shippedIfCompleted}`: how many get this post if it is published now; `rest` is true when they are the ones left over from an earlier round; `emailedAt` is `lastEmailedAt` or null. `shipped` is how many more people get only a shipped email, and `shippedIfCompleted` the same with the completion box ticked. With email off everything is 0, false or null.
- `POST …/status` and `…/roadmap` answers gain `people`. `POST …/publish` gains `people`: everyone who will get an email, each counted once. `POST …/unpublish` gains `stopped`, the emails it cancelled. `PATCH` on one's own user accepts `emails: {shipped?, changelog?, replies?}`.
- `GET /api/lort/email` gains `subscribers`, `resumesAt` (null unless held), `expired`, and `paused` may be `"reserve"`.

**Headers on the three notification emails:** `List-Unsubscribe: <LORT_URL/api/lort/unsubscribe?token=…&kind=…>` and `List-Unsubscribe-Post: List-Unsubscribe=One-Click`. Account emails have neither.

**Emails** (same header, card, button and signature as 3A; no "If the button doesn't work" line)

| Kind | Subject | Body | Button |
|---|---|---|---|
| `mail.shipped`, one, their own | `“<Title>” shipped · <App> feedback board` | `You suggested this, and now it's done:` / the title | `See it on the board` → `/feedback/<id>` |
| `mail.shipped`, one, voted | same | `You voted for this, and now it's done:` / the title | same |
| `mail.shipped`, several | `<N> ideas you wanted shipped · <App> feedback board` | `You wanted these, and now they're done:` / linked titles | `Go to the board` → `/feedback` |
| `mail.changelog` | `<Post title> · <App> feedback board` | if they have shipped requests, `You wanted this, and it's in this update:` (several: `You wanted these, and they're in this update:`) and linked titles; then the post's title, cover and body | `Read it on the board` → `/changelog/<slug>` |
| `mail.reply` | `<Name> replied to “<Title>” · <App> feedback board` | `<Name> from the team replied to “<Title>”:` / the comment | `See the reply` → `/feedback/<id>` |

A reply by someone without a name uses `The team replied to …`.

**Footer**, above "Sent by": the reason, then `Stop these emails` → `/unsubscribe?token=…&kind=<kind>` and `Stop all emails` → `…&kind=all`.
- shipped: `You got this because you suggested or voted for it.`
- changelog: `You got this because you have an account on the <App> feedback board.`
- replies: `You got this because you suggested this or commented on it.`

**Unsubscribe page** (`CardPage`)

| Kind | Heading | What it names |
|---|---|---|
| shipped | `Stop emails about shipped ideas?` | `emails about shipped ideas` |
| changelog | `Stop changelog emails?` | `changelog emails` |
| replies | `Stop emails about replies?` | `emails about replies` |
| all | `Stop all emails?` | |

- Buttons: `Stop these emails` (primary; `Stop all emails` for `all`), and for the three kinds a secondary `Stop all emails`.
- Done: `You're unsubscribed` / `You won't get <what it names> from the <App> feedback board any more.` For all: `You won't get any more emails from the <App> feedback board, except ones you ask for, like a password reset.` Then `Changed your mind? Turn them back on in Your profile.` and `Back to the board`.
- Bad link, and at once when the token is missing or the kind isn't one of the four: `This link doesn't work` / `Sign in and choose your emails in Your profile.`

**Your profile**, a group `Emails` (each switch saves by itself, toast `Saved.`): `It shipped` / `When something you suggested or voted for is done.`; `Changelog` / `New posts about what the team shipped.`; `Replies from the team` / `When the team answers an idea you suggested or commented on.` While the address isn't confirmed, the existing row adds `You'll get these once it is.`

**Other copy** (only when email is on, unless noted)
- Completion toast: `Marked as completed · 61 people will be notified` (`1 person`; nothing added for 0). From the roadmap: `Marked “<Title>” as completed · 17 people will be notified`.
- Publish now, in the menu, with the first that fits (M is `shipped` or `shippedIfCompleted`, following the box):
  - `Goes live and emails <N> verified subscribers.` (`1 verified subscriber`); with M: `Goes live and emails <N> verified subscribers, and <M> more about what shipped.`
  - `rest`: `Goes live and emails the <N> people who haven't had it yet.` (`1 person who hasn't`); with M: `…who haven't had it yet, and <M> more about what shipped.`
  - only M: `Goes live and emails <M> people about what shipped.` (`1 person`)
  - already emailed: `Goes live. Everyone was already emailed on <21 Oct>.`
  - nobody, or email off: `Goes live on the changelog straight away.`
  - the count didn't load: `Goes live and emails your subscribers.`
- Publish toast: `Published. <N> people get it by email in a minute.` (`1 person gets`); with completions, `Published, and 2 requests marked as completed. <N> people get an email in a minute.` (`1 person gets an email`). While sending is paused or held, leave out `in a minute`. With 0 people, today's text.
- Unpublish, once the server answers and `stopped` is above 0: `Stopped <N> emails that hadn't gone out yet.` (`1 email`)
- A request page that is a 404 while signed out adds: `If it's yours, sign in to see it.` with `Sign in`.
- Inbox step: `We're sending a link to <email>. Confirm it so we can tell you when your ideas ship. It can take a few minutes, so check spam too.` and `You can still suggest and vote. You just won't get emails.`
- Sign-up form: `Suggest ideas, stick dots on the ones you want and hear when <App> adds them.`
- Changelog intro: `Everything the team shipped, newest first. Sign in with a verified email to get these in your inbox.`
- Dashboard changelog, no posts: `Verified users get an email when you publish.` The header above it already says `Tell people what you shipped.`; `D-Changelog` should match.
- Settings lede (always): `Account confirmations, password resets, “it shipped” emails, changelog emails and replies from your team.` Row: `Sending as <address> · 412 verified subscribers` (`1 verified subscriber`).
- Settings, held: `<N> emails are waiting. More go out from <02 Jan, 02:00>. Lort keeps the rest of your provider's daily limit for password resets and sign-ups.` The time is local (`dateTime()`).
- Settings, when `expired` is above 0: `<N> emails couldn't go out within 14 days and were dropped. A bigger plan at your provider sends more a day.` (`1 email … was dropped`) The held line isn't a failure, so it has no warning icon; this one has.
- Wizard: `Send emails? (confirming accounts, password resets, news about ideas)`.

## Tasks

### Task 1: Queue additions, notices, switches and unsubscribing
**Files:** `server/internal/jobs/*`, `server/internal/schema/schema.go`, `server/internal/mail/{audience,notices,unsubscribe,hooks}.go`, `server/internal/api/email.go`, `server/internal/web/web.go`
**Interfaces — produces:**
```go
// jobs
func (q *Queue) CancelPrefix(app core.App, prefix string) (int, error)                         // queued only
type Hold struct { Until time.Time; From int; Reason string }                                  // an error a handler returns
// Limit gains OwnFault bool; LaneStatus gains HeldUntil time.Time and HoldReason string

// mail
type Kind string // KindShipped, KindChangelog, KindReplies, KindAll
func (s *Service) Subscribers(app core.App) (int, error)
func (s *Service) Unsubscribe(token string, k Kind) error // ErrBadLink, ErrBadKind
```
**Build:**
- Match key prefixes as a range (`key >= 'p:' AND key < 'p;'`), so the index is used and `_` isn't a wildcard.
- `Reset` also clears a hold. A hold set by a try that began before `Reset` is ignored, as for pauses.
- The audience query takes the kind, and optionally request ids or one user.

**Tests (behaviours):**
- During a hold, a priority-0 job runs and priority-10 and 12 jobs don't; afterwards they run in their original order with no attempts used.
- `Cleanup` with 5,000 old jobs finishes quickly and still keeps each lane's latest success.
- `CancelPrefix("shipped:a:")` leaves `shipped:ab:…` and running jobs alone.
- A notice is on its way, owed or sent in each of these states of its job: queued, running, done, skipped, failed, expired, cancelled, deleted.
- Told about a request: sent yesterday and completed again today, yes; sent 8 days ago and completed again today, no; sent 30 days ago and never reopened, yes.
- Deleting a user deletes their notices.
- An `OwnFault` failure changes neither `FailedLastHour` nor `Broken`.
- `notify` of `null`, `""`, `"x"`, `[]`, `{}` and `{"changelog":true}` counts as on; `{"changelog":false}` is off for changelog only.
- Unverified and banned people are in no audience.
- A GET never changes `notify`; a one-click form POST does; `all` switches off all three; other keys survive.
- Every user has a different token, including ones from before the upgrade and ones made "On behalf of". A user can't set their own.
- A stranger doesn't see `notify`, and a filter or sort on it is refused, on `users` and through `requests` as `author.notify`. The person sees their own after sign-in, refresh, update and `team/me`.
- A profile update with `emails: {changelog: false}` changes that kind only, even when another was switched off after the page loaded. A value that isn't a boolean is refused.
- The token is nowhere in the logs table after opening and posting a link, including a failed one.

**Done when:** `go test ./...` passes.

- [x] Task 1 complete

### Task 2: The three emails
**Files:** `server/internal/mail/{render,message,send,markdown,notify}.go`, `templates/*`, `server/internal/changelog/excerpt.go`
**Interfaces**
- Consumes: Task 1's `Kind`, tokens and audience.
- Produces: handlers for `mail.shipped`, `mail.changelog` and `mail.reply` with the payloads above.

**Build:**
- `compose` currently takes a path and an inviter. Give it one struct with everything an email may need, rather than more parameters. The account emails' output must not change.
- One layout template for all seven kinds. The footer's reason and unsubscribe links appear only on notifications.
- Body text styles follow the 3A card: 15 to 17px, `#1e1a18` and `#4a413c`, links underlined. Content wider than the column (code, tables) must not stretch it.
- Handlers check, write and send as described under Sending.

**Tests (behaviours):**
- Each kind has both parts, its exact subject, both unsubscribe links and the two headers; account emails have no unsubscribe header or link.
- Markdown with every element the editor offers renders with inline styles; raw HTML, `javascript:` links and outside images are gone; `<img src=…>` and `</code>` inside fenced and indented code show as text; `/feedback/x` and post images are absolute.
- A 100,000-character post sends the excerpt and still has its unsubscribe link.
- A title like `<b>x</b>` or with a newline is harmless in the subject, HTML and text. A comment's line breaks survive.
- Between queueing and sending: opted out, banned, unverified, account deleted, request reopened, request hidden (a voter gets nothing, its author still does), post unpublished, comment deleted. None is sent, each ends `done` with a reason, and `broken` doesn't change.
- Two of three listed requests reopened: the email names the third, with the one-request subject.

**Done when:** `go test ./internal/mail ./internal/changelog` passes.

- [x] Task 2 complete

### Task 3: What sends them
**Files:** `server/internal/mail/{notify,settings}.go`, `server/internal/requests/service.go`, `server/internal/changelog/{service,lifecycle}.go`, `server/internal/hooks/hooks.go`, `server/internal/api/{changelog,api}.go`, `server/main.go`
**Interfaces — produces** (both implemented by `*mail.Service`; a nil notifier means no emails):
```go
// requests
type Notifier interface {
	Completed(tx core.App, request, actor *core.Record, cause Cause) (people int, err error) // ByTeam, ByPost
	Uncompleted(tx core.App, requestID string) error
}
// changelog
type Notifier interface {
	Published(tx core.App, post *core.Record, completed []string) (people int, err error)
	Unpublished(tx core.App, post *core.Record) (stopped int, err error)
	Deleted(tx core.App, post *core.Record) error
}
// mail
func (s *Service) Replied(tx core.App, comment, request, author *core.Record) error
func (s *Service) PostAudience(postID string) (Audience, error) // the /audience answer
```
**Build:**
- `Service.Notifier` fields, set in `main.go` after both services exist. `mail` may import `requests` and `changelog`; never the other way.
- All of it checks `On()` inside the transaction it was given.
- A queueing error fails the action: it can only be the database, which the action needs too.
- `publish` returns the ids it completed, not just how many.

**Tests (behaviours):**
- Completing tells the author and voters once each, not the admin who did it, and `people` equals the jobs queued. The same from the roadmap.
- Undo, Reopen and merging away within the minute leave nothing to send. Complete, undo, complete sends one each.
- Reopen and complete again the next day sends nothing; 8 days later it does. The same for triage then a post, a post then triage, and publish, unpublish, reopen, complete, publish.
- Unpublished and left for a day: everyone owed news about a request it completed gets one shipped email. Published again first: only the combined email. Deleted: the shipped emails go out at once. All told already: nothing.
- An admin who voted for a request and completes it, by hand or with a post, isn't told about it.
- A request detached between two publishes is announced on its own, not as part of the update.
- A fan-out that keeps failing is retried, then shows as `broken`.
- Publishing with two attached requests: a voter on both gets one email naming both; a plain subscriber gets the post; someone with changelog off gets one shipped email; someone with shipped off gets the plain post. No other emails.
- Unpublish at second 65 cancels everything. Attaching a third request and publishing again names all three, once.
- Running the fan-out twice queues nothing the second time.
- Unpublish with 300 of 400 unsent, publish again the next day: exactly those 300 get it. On day 8 everyone does, except the ones who got it less than 7 days ago.
- Publishing again on day 2 with a newly attached request tells only its voters; one who is also still owed the post gets a single combined email.
- A scheduled post sends like a manual one.
- A team reply reaches the author and earlier public commenters, once each, not its writer. An internal note, a user's comment and a reply on a hidden request (except to its author and the team) send nothing.
- Email off: no jobs, no notices, no `completedRequests`. Turning email off within the window cancels the fan-out as well, and turning it on and publishing later doesn't announce the old requests.
- A request completed by a post reaches the notifier as `ByPost` and queues nothing itself.
- A rolled-back action leaves no jobs.

**Done when:** `go test ./...` passes.

- [x] Task 3 complete

### Task 4: The reserve
**Files:** `server/internal/mail/{reserve,send,settings,classify}.go`, `server/internal/schema/schema.go`
**Interfaces — produces:** the new `GET /api/lort/email` fields.
**Build:** as in "The reserve for account emails". Check it at the start of a notification's run, before preparing the email. 

**Tests (behaviours):**
- After a daily-limit reply at 100, the next UTC day stops notifications at 90 and still sends a reset and a verification. They resume after midnight UTC.
- The same after a restart.
- A monthly reply, a per-recipient quota, a limit after 12 emails and three "too many requests" in a row teach nothing. A lower number doesn't replace a valid one.
- Learning the same number again after it expired counts from that day.
- With another SMTP server: 300 sent at 14:00 up to the limit hold notifications until 14:00 the next day, not midnight, and `resumesAt` says so.
- The number is ignored after 7 days and cleared by a save and by turning email off. A test at 91 of 100 keeps it; a test that goes through at 100 or more clears it.
- Status says `reserve` with `resumesAt`, and `limit` wins when both apply.

**Done when:** `go test ./...` passes.

- [x] Task 4 complete

### Task 5: The board
**Files:** `web/app/(board)/unsubscribe/page.tsx`, the `components/board` files in the File Map, `web/lib/{api,auth,notify}.ts`
**Build:**
- `/unsubscribe` behaves like `/verify`: nothing happens until a button is pressed; only a 400 or 404 means the link is bad; offline, 429 and 5xx keep the buttons and show `errorMessage(err)`. Focus follows the heading.
- The page works with email off and for someone who isn't signed in. If the person is signed in here, refresh the saved user afterwards.
- Your profile: the `Emails` group uses shadcn's Switch with a label and description each, and is hidden when email is off. The dialog now needs its own `max-h` and scrolling: check 375x600.
- The copy changes listed under Exact Values, removing the comments that point to 3B.

**Tests (behaviours):**
- Opening `/unsubscribe` calls nothing; each button sends its kind; a lost connection keeps the buttons.
- A switch turned off elsewhere shows as off when the dialog opens. Flipping one sends only that kind, at once, and keeps a name that was typed but not saved. A failure puts it back with a message. Saving the name sends no switches.
- `/unsubscribe` without a token or with an unknown kind says at once that the link doesn't work.
- A missing request offers Sign in when signed out, and loads after signing in; signed in, it's as today.
- Email off: no switches, and today's sign-up and changelog copy.

**Done when:** `pnpm typecheck && pnpm lint && pnpm test` pass.

- [x] Task 5 complete

### Task 6: The dashboard
**Files:** the `components/dashboard` files in the File Map, `web/lib/{api,query}.ts`, `server/internal/setup/emailstep.go` (+ test)
**Build:**
- The counts in the completion, publish and roadmap toasts, all through one helper for "1 person" / "N people".
- The publish menu's sentence, from `/audience`, fetched on open and never from a stale cache. The Schedule row doesn't show a count.
- Settings: the lede, the subscriber count, the held line and the expired line.
- The wizard's question.

**Tests (behaviours):**
- Each publish sentence, in singular and plural, with the box on and off. While loading, Publish now is off and the email-off sentence never shows.
- Toasts for 0, 1 and 61 people, with and without a title; Undo still works.
- The expired line shows for 1 and for several, and not for 0.
- The held line shows the local time and no warning icon; `limit` and failures look as before.

**Done when:** `pnpm typecheck && pnpm lint && pnpm test` and `go test ./internal/setup` pass.

- [x] Task 6 complete

### Task 7: End to end, designs and docs
**Files:** `web/e2e/*`, `design/canvas/*`, `README.md`
**Build:**
- `mail-sink.mjs` also returns each message's headers.
- **Don't wait out the minute in tests, and don't add a switch for it to the server.** A helper moves queued jobs' `runAt` to now through the superuser record API on `jobs`.
- `notifications.spec.ts` turns email on and off again like `email.spec.ts`. Specs share one server, so they must not overlap.
- Designs, on the live canvas and in `design/canvas/`: `P-Email` (the three emails, and a changelog one with shipped requests), a new `P-Profile` (the switches, and unconfirmed), a new `P-Unsubscribe` (ask, done, bad link), `D-Settings-Email` (lede, subscribers, held), `D-Changelog-Editor` (the publish sentences). `P-Auth`, `P-Changelog`, `D-Changelog`, `D-Roadmap` and `D-Settings` already show 3B; make them match the exact copy above. Add the new files to `design/canvas/README.md`.
- README: what email covers, the reserve, and the status paragraph at the end.

**Tests (behaviours):** complete → voter's email → unsubscribe page → the next completion sends them nothing; Undo sends nothing; publish with an attached request → one combined email, with both headers; a team reply → email; axe and no sideways scrolling on `/unsubscribe`, Your profile and the publish menu, in both themes.
**Done when:** `pnpm e2e` passes locally and all CI jobs pass.

- [x] Task 7 complete

## Manual Verification Checklist

**Shared setup:** three terminals from the repository root, on a fresh database.
1. `cd web && node e2e/mail-sink.mjs`
2. `cd web && pnpm install && pnpm dev`
3. `cd server`, delete `pb_data`, then in PowerShell: `$env:LORT_ADMIN_EMAIL="admin@lort.test"; $env:LORT_ADMIN_PASSWORD="correcthorse-dev"; go run .`

Browse http://localhost:4052, never :3000. Sign in at `/dashboard` with that admin. In Settings add a public board "Features" if there is none. Turn email on: Settings → Email → Set up email → Other SMTP, host `127.0.0.1`, port `2525`, empty username and password, sender `updates@example.test`, Save. Read mail at `http://127.0.0.1:2526/messages`, filter with `?to=`, and clear it with a DELETE to the same address.

**People:** in separate private windows sign up `ana@example.com` and `ben@example.com` (password `correcthorse`) and confirm both from their emails. Sign up `cleo@example.com` and don't confirm. Ana suggests "Dark mode" and "Offline mode"; Ben and Cleo vote for both. Clear the sink before each check. "Complete" means: open the request in the dashboard and use the triage bar up to Complete.

#### MV-1: It shipped
- **Steps:** complete "Dark mode" and wait 75 seconds.
- **Expected:** the toast says `Marked as completed · 2 people will be notified`. Nothing arrives in the first 60 seconds. Then Ana and Ben each get one email, `“Dark mode” shipped · <App> feedback board`; Ana's says `You suggested this, and now it's done:`, Ben's `You voted for this, and now it's done:`. Cleo and the admin get nothing.
- **Method:** Browser + HTTP

#### MV-2: Undo stops the emails
- **Steps:** reopen "Dark mode". Move "Offline mode" to In progress, complete it, click Undo after about 50 seconds, and wait 2 minutes.
- **Expected:** the request is back in In progress. No emails.
- **Method:** Browser + HTTP

#### MV-3: Completing again doesn't repeat it
- **Steps:** complete "Dark mode" again and wait 75 seconds.
- **Expected:** the toast is `Marked as completed`, with no count. No emails.
- **Method:** Browser + HTTP

#### MV-4: From the roadmap
- **Steps:** on `/dashboard/roadmap`, drag "Offline mode" to Completed, then click Undo.
- **Expected:** `Marked “Offline mode” as completed · 2 people will be notified`. After Undo no email arrives.
- **Method:** Browser

#### MV-5: One combined email per person
- **Steps:** create a post "Faster everything" with a heading, a list, a link, an image, a quote and a code block. Attach "Offline mode", open Publish, tick the completion box, Publish now, and wait 90 seconds.
- **Expected:** the menu says `Goes live and emails 3 verified subscribers.` (Ana, Ben and the admin). The toast is `Published, and 1 request marked as completed. 3 people get an email in a minute.` Ana and Ben each get exactly one email, starting with `You wanted this, and it's in this update:` and "Offline mode", then the whole post. The admin gets the post alone. No separate "shipped" email.
- **Method:** Browser + HTTP

#### MV-6: The email itself
- **Steps:** save the `html` of Ana's message from MV-5 as a file and open it at 600px and 375px wide. Read its `text` and headers.
- **Expected:** all elements are styled and nothing is wider than the card. Links and images start with `http://localhost:4052`. The text part is readable. `list-unsubscribe` and `list-unsubscribe-post: List-Unsubscribe=One-Click` are there. "Lort" appears nowhere.
- **Method:** Browser + HTTP

#### MV-7: Unpublishing within the minute
- **Steps:** publish a new post "Oops", click Unpublish 50 seconds later, and wait 2 minutes. Publish it again and wait 90 seconds.
- **Expected:** no emails after the first publish. After the second, each subscriber gets it once.
- **Method:** Browser + HTTP

#### MV-8: Publishing again within 7 days
- **Steps:** unpublish "Oops", wait for the toast to run out, change a word, open Publish, and publish.
- **Expected:** the menu says `Goes live. Everyone was already emailed on <today>.` The toast is `Published. It's live on the changelog.` No emails.
- **Method:** Browser + HTTP

#### MV-9: Fixing a post halfway through sending
- **Steps:** set the sink to `quota`. Publish "Halfway" and wait 90 seconds. Unpublish it and wait for the toast to run out. Set the sink to `ok`, click Send a test email in Settings, and wait a minute. Open Publish on "Halfway" and publish it. Wait 90 seconds.
- **Expected:** after the test email only the test arrives. The menu then says `Goes live and emails the 3 people who haven't had it yet.` Each gets it once.
- **Method:** Browser + HTTP

#### MV-9b: A post that never comes back
- **Steps:** put a new request by Ana, voted for by Ben, in progress. Attach it to a new post, tick the completion box, publish, unpublish after about 20 seconds, wait 2 minutes, then delete the draft and wait a minute.
- **Expected:** nothing arrives before the delete. Then Ana and Ben each get one shipped email about the request, which is still Completed.
- **Method:** Browser + HTTP

#### MV-10: A scheduled post
- **Steps:** schedule a post 2 minutes ahead and wait 4 minutes.
- **Expected:** it goes live on time. Each subscriber gets one email about 75 seconds later.
- **Method:** Browser + HTTP

#### MV-11: Replies from the team
- **Steps:** Ben comments on a new request by Ana. The admin replies publicly, with two lines of text. Then the admin adds an internal note, and Ben comments again.
- **Expected:** Ana and Ben each get one email, `<Name> replied to “<Title>” · <App> feedback board`, with both lines. The admin gets none. The note and Ben's comment send nothing.
- **Method:** Browser + HTTP

#### MV-12: Hidden requests
- **Steps:** on a new request by Ana that Ben voted for, switch "On the board" off. Reply publicly and then complete it. Wait 75 seconds. Open `See the reply` in a signed-out window and sign in as Ana.
- **Expected:** Ana gets both emails, Ben neither. The signed-out page offers `Sign in`, then shows the request. The toast says `1 person will be notified`.
- **Method:** Browser + HTTP

#### MV-13: Unsubscribing from one kind
- **Steps:** signed out, open `Stop these emails` from Ben's changelog email. Wait 5 seconds, then reload Ben's Your profile in his window. Press `Stop these emails`, then open Your profile again.
- **Expected:** the page asks `Stop changelog emails?`. Opening it changes nothing. After the button: `You're unsubscribed`, and Ben's Changelog switch is off while the other two are on. A new post doesn't reach Ben.
- **Method:** Browser

#### MV-14: The mail app's own unsubscribe button
- **Steps:** take Ana's `list-unsubscribe` address. GET it without following redirects, then POST to it with the form body `List-Unsubscribe=One-Click`.
- **Expected:** the GET answers 303 to `/unsubscribe?…` with `Referrer-Policy: no-referrer` and changes nothing. The POST answers 200 and switches that kind off.
- **Method:** HTTP

#### MV-15: Everything off, and account emails still work
- **Steps:** use `Stop all emails` from one of Ana's emails. Complete a request of hers. Then request a password reset for her.
- **Expected:** all three switches are off. No shipped email. The reset email arrives.
- **Method:** Browser

#### MV-16: Bad links
- **Steps:** open `/unsubscribe?token=bad&kind=changelog` and press the button; open `/unsubscribe`; stop the Go server with a good link open and press the button.
- **Expected:** `This link doesn't work` for the first two. The third keeps the buttons and shows a plain sentence. No raw server text.
- **Method:** Browser

#### MV-17: A stale profile doesn't undo an unsubscribe
- **Steps:** keep Ben's board open. In another browser unsubscribe him from replies with an emailed link. In the first window open Your profile. With it open, unsubscribe him from shipped emails in the other browser too. Then switch Changelog off in the first window and close the dialog with Escape, without saving.
- **Expected:** the replies switch already shows off when the dialog opens. After reloading, all three are off.
- **Method:** Browser

#### MV-18: Unconfirmed people
- **Steps:** as Cleo, open Your profile. Then confirm her address and complete a request she voted for.
- **Expected:** the row says her address isn't confirmed and `You'll get these once it is.` After confirming she gets the shipped email.
- **Method:** Browser

#### MV-19: Email preferences are private
- **Steps:** signed out, GET `/api/collections/users/records`, plain and with each query below. Repeat with Ben's token.
- **Expected:** no `notify` and no `unsubscribeToken` for anyone; with Ben's token, `notify` only on his own record. Adding `?filter=(notify.changelog=false)` or `?sort=notify` is refused or changes nothing in who is listed.
- **Method:** HTTP

#### MV-20: Settings
- **Steps:** open Settings → Email.
- **Expected:** the new lede, and `Sending as updates@example.test · N verified subscribers`, where N matches the people confirmed and opted in, including the admin.
- **Method:** Browser

#### MV-21: The reserve
- **Setup:** with an admin token, create 25 users through `POST /api/collections/users/records` with `verified: true`.
- **Steps:**
  1. Publish a post and wait until all its emails have arrived.
  2. Set the sink to `quota`, note the time, publish a second post and wait 90 seconds.
  3. Set the sink to `ok` and restart the Go server. Don't send a test email.
  4. Look at Settings → Email, then request a password reset for Ben.
  5. Click Send a test email and wait a minute.
- **Expected:** after step 2 Settings shows the sending-limit line. After step 3 no changelog email goes out, and Settings says `N emails are waiting. More go out from <about this time tomorrow>. Lort keeps the rest of your provider's daily limit for password resets and sign-ups.` The reset email arrives. In step 5 the test arrives, and because it went through beyond the learned limit, the waiting emails all go out and the line disappears. (A test below the limit keeping the number, and a Save clearing it, are covered by Task 4's tests.)
- **Method:** Browser + HTTP

#### MV-22: One bad address doesn't raise the alarm
- **Steps:** set the sink to `mailbox`. Create 6 verified users named `full1@example.com` to `full6@example.com`. Publish a post and wait 3 minutes.
- **Expected:** everyone else gets it. No "Emails aren't going out" banner and no failure line in Settings.
- **Method:** Browser + HTTP

#### MV-23: The queue survives a restart
- **Steps:** complete a request, kill the Go server within 20 seconds, wait a minute and start it. Publish a post and do the same.
- **Expected:** each person gets each email once, soon after the restart.
- **Method:** CLI + HTTP

#### MV-24: Email off
- **Steps:** publish a post and turn email off within 30 seconds. Wait 2 minutes. Complete a request, look at the publish menu, the changelog page, the sign-up form and Your profile. Open an old unsubscribe link and press the button.
- **Expected:** no emails. No count in the toast, `Goes live on the changelog straight away.`, no mention of email on the changelog or sign-up form, no switches. The unsubscribe link still works.
- **Method:** Browser

#### MV-25: Upgrading a 3A board
- **Steps:** check out `main`, start it on a fresh database, sign up and confirm a user, complete a request. Stop it, switch to the branch and start it on the same database with email on.
- **Expected:** it starts. Nothing is sent about the old request. The user's switches are all on, and an emailed unsubscribe link for them works.
- **Method:** CLI + Browser

#### MV-26: Keyboard, phone and both themes
- **Steps:** go through Your profile, `/unsubscribe` and the publish menu with the keyboard only, at 375x600, in light and dark.
- **Expected:** focus is always visible and follows each new heading, switches say their name and state, nothing overflows, every button can be reached, axe reports no violations.
- **Method:** Browser

#### MV-27: Every existing page still works
- **Steps:** click through each public and dashboard page and control, and repeat sign-up, verification, password reset and an admin invite.
- **Expected:** no console errors. The account emails look as before and have no unsubscribe link.
- **Method:** Browser

#### MV-28: A real inbox `[user-only]`: needs your Resend account, domain and a Gmail address
- **Status: Pending (owner only).** Local SMTP and container checks do not cover this real-inbox test.
- **Steps:** on a board served over HTTPS, publish a post with an image and complete a request you voted for. Use Gmail's own Unsubscribe next to the sender.
- **Expected:** both look right in light and dark and aren't in spam. Gmail may not show its button for a small sender; if it does, it switches off that one kind.

## Out of Scope

- The `email.failed` webhook (Phase 4).
- Digests, per-request mute or follow, and a delay or grouping for several replies in a row.
- Emails to the team about new requests and comments.
- Bounce and complaint handling, open and click tracking, a per-day limit setting.
- Sending many emails over one SMTP session.
- Resend's real wording at its limit (3A's MV-24) is still unconfirmed. If the log ever shows one that `limit` or the daily rule misses, add it.
- Showing the team who was told what; `notices` only drives the rules above.
- The older bugs listed in 3A's "Left open".

## Differences in execution

**Interfaces**
- `mail.PostAudience(postID, actor)` takes the publishing admin as well, because the count leaves out whoever completes a request (Task 3).
- `changelog.Bind(app, svc)` takes the service (nil in tests), so the delete hook can reach its notifier. `changelog.Service.Requests` is the requests service that completes attached requests. `changelog.Unpublish` returns `UnpublishResult` (a `TeamPost` with `stopped`).
- `hooks.Register(app, svc, notifier)` takes a small `Notifier` with `Replied`; nil means no emails. `jobs.Expired` is exported.
- `changelog.NewMarkdown(opts…)` is the shared parser setup.
- The three send handlers' checks are in `mail/prepare.go`; `mail/notify.go` has the notifiers and the fan-out.

**Behaviour**
- **One person can get two emails from one publish, in one case:** they get the post and also wanted a request that was detached since it was completed. The plan asks for one email per person, and for detached requests to be announced with `mail.shipped` and never as part of the update. Both can't hold here, so the detached one goes out on its own. The toast still counts the person once.
- `stopped` counts queued emails only. Unpublishing before the fan-out has run answers 0, so no toast shows then.
- `rest` in `/audience` is true whenever the post is within its 7 days, also when nobody is left over. The menu needs that to choose the "already emailed" sentence.
- A save of the email settings is recorded in the queue as `check`, not `mail.test`: no email goes out, and the daily count reads `mail.%` rows.
- Resend's day applies whenever the host is `smtp.resend.com`, also when it was set up as Other SMTP.
- A profile update always reads `notify` again, with or without `emails`: PocketBase saves every column, so saving a name could undo an unsubscribe.
- With email off, the unsubscribe page leaves out the two sentences about Your profile, which has no switches then.
- Held, one email: `1 email is waiting. It goes out from …`.
- Publish now uses `aria-disabled` while it counts, and a profile switch is read-only while it saves. Disabling them would move the keyboard focus.
- Opening the publish menu saves pending edits first, so a request attached a moment ago is counted.

**Checks**
- Playwright's Chromium for this version (`chromium_headless_shell-1260`) isn't installed on this machine. The suite ran with the installed 1259 through a temporary config that isn't committed. `pnpm exec playwright install chromium` makes plain `pnpm e2e` work again.

## Differences after verification

**Behaviour** (round one passed every check; these are its notes on small phone screens)
- Your profile (Exact Values): a flipped switch no longer shows the toast `Saved.`, which covered the Replies switch. `✓ Saved` appears beside the `Emails` heading instead. A failure is still a toast.
- Post editor: the save state has a width of its own, so the Publish button and its open menu no longer move when `Saved` appears. The header is a container: from 920px of its own width it is one row, and below that two (back link and Publish; save state, Preview and "…") with the address underneath. A scheduled post's long button and `Back to editing` fit that too, from 360px.
- The calendar works by keyboard (`web/components/ui/calendar.tsx`). This was older than the phase, and shadcn's current calendar has the same two faults: the day button never got its `ref`, so arrow keys moved nothing, and the inline `components` mounted the calendar again on every pick, which dropped the focus. Updating it from the CLI would bring both back.
- `DialogContent` and the publish menu have scroll padding, so a control that Tab scrolls to shows its whole focus ring.
- The publish menu is at most as tall as the space on its side of the button, and scrolls inside itself.

**Tests**
- `seedPerson` in `web/e2e/helpers.ts` makes people already confirmed. It used to confirm them just after sign-up, which raced the confirmation email: now and then a test found one email too many. The app was right.
- New end-to-end tests: the phone publish menu stays put, scrolls, and works by keyboard with whole focus rings (`expectWholeFocusRing` in the helpers); and the editor's header keeps its buttons in place from 360 to 1280px, with the sidebar open and closed (in `changelog.spec.ts`, where email is off). The unsubscribe test also flips two switches in a row at 375x600.

**Designs**
- The changed boards were rendered with the canvas's own runtime. Fixed: full-width buttons on `P-Auth` and `P-Unsubscribe`, the empty state's width on `D-Changelog`, and the order, rows and cut-off frame of `D-Settings-Email`. `P-Profile` and `D-Changelog-Editor` show the changes above. The canvas has the same files.

**Checks**
- `chromium_headless_shell-1260` is installed now, so plain `pnpm e2e` works and the temporary config under `Differences in execution` isn't needed.

## Differences after review rounds

**Round 1**
- Notices (Key Decisions, "Who was told what"): leaving Completed now deletes the request's unsent notices (`dropWaiting` in `notices.go`), so emails still waiting stop naming it and the next completion queues its own.
- Changelog: a fan-out that queues no post email leaves `lastEmailedAt` alone. A `notify` job does nothing when a newer one with its key is queued (`jobs.Queue.HasQueued`), and `notify.completed` does nothing while its post is published.
- Sending: a `mail.changelog` job whose person has switched the changelog off goes out as the shipped email when they still want requests it carried (`mailTo.as`). The post's notice stays unsent.
- Reserve: new field `settings.emailAccountAt`, set when a save changes the server, username or key. Emails sent before it don't count toward the daily limit.
- Profile: an update that holds only `emails` saves a record read inside the transaction.

**Round 2**
- Profile updates apply the fields PocketBase accepted to a fresh record inside the write transaction, including when the save combines profile fields and switches.
- If a request is reopened after an email was prepared, waiting jobs stop naming it. An email SMTP accepts still records its delivery, so a subsequent completion can't send a duplicate within the deduplication window.
- Fan-out and fallback jobs check which replacement was enqueued later. Retrying an older job can't suppress a newer publish or the immediate fallback on deletion.
- The first accepted changelog email starts the seven-day cooldown. A round that sends only shipped emails, or sends nothing because its subscribers opted out, doesn't start it.
- Each SMTP attempt uses a durable account ID. Changing endpoint (including port) or credentials gives it a new ID; late sends or quota replies from the previous account don't count toward the new limit.
- Container CI lets Docker choose available host ports rather than guessing them before starting a container.
