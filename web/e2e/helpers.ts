import { readFileSync } from "node:fs"
import { join } from "node:path"

import AxeBuilder from "@axe-core/playwright"
import { expect, type APIRequestContext, type Locator, type Page } from "@playwright/test"

export const API = "http://127.0.0.1:4052"

// The e2e admin lives in test/e2e.env, which the scripts that start Lort read too.
const e2eEnv = Object.fromEntries(
  readFileSync(join(import.meta.dirname, "..", "..", "test", "e2e.env"), "utf8")
    .split(/\r?\n/)
    .filter((l) => l.includes("="))
    .map((l) => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)]),
)
export const ADMIN = { email: e2eEnv.LORT_ADMIN_EMAIL, password: e2eEnv.LORT_ADMIN_PASSWORD }

/** A suffix that keeps names unique across tests and both theme projects. */
export const unique = () => `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`

export async function adminToken(request: APIRequestContext): Promise<string> {
  const res = await request.post(`${API}/api/collections/_superusers/auth-with-password`, {
    data: { identity: ADMIN.email, password: ADMIN.password },
  })
  expect(res.ok()).toBeTruthy()
  return (await res.json()).token
}

export async function boardIds(request: APIRequestContext): Promise<{ features: string; bugs: string }> {
  const token = await adminToken(request)
  const res = await request.get(`${API}/api/collections/boards/records?sort=order`, { headers: { Authorization: token } })
  const items: Array<{ id: string; name: string }> = (await res.json()).items
  return { features: items.find((b) => b.name === "Features")!.id, bugs: items.find((b) => b.name === "Bugs")!.id }
}

/** A board user and a request of theirs, made through the API (faster than the UI where the UI isn't under test). */
export async function seedRequest(request: APIRequestContext, title: string, board?: string): Promise<{ id: string; token: string }> {
  const email = `seed-${unique()}@example.com`
  await request.post(`${API}/api/collections/users/records`, {
    data: { email, password: "correcthorse", passwordConfirm: "correcthorse" },
  })
  const auth = await (
    await request.post(`${API}/api/collections/users/auth-with-password`, { data: { identity: email, password: "correcthorse" } })
  ).json()
  const res = await request.post(`${API}/api/collections/requests/records`, {
    headers: { Authorization: auth.token },
    data: { board: board ?? (await boardIds(request)).features, title, body: `Details for ${title}.` },
  })
  expect(res.ok()).toBeTruthy()
  return { id: (await res.json()).id, token: auth.token }
}

export async function signInAdmin(page: Page) {
  await page.goto("/dashboard/login")
  await page.getByLabel("Email").fill(ADMIN.email)
  await page.getByLabel("Password").fill(ADMIN.password)
  await page.getByRole("button", { name: "Sign in" }).click()
  await page.waitForURL(/\/dashboard\/requests/)
}

/** Nothing makes the page itself scroll sideways. Polls, since popovers move a frame after a resize. */
export async function expectNoSidewaysScroll(page: Page) {
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
}

/** The focused control shows its whole focus ring inside this scrolling box: no side of it is cut off. */
export async function expectWholeFocusRing(box: Locator) {
  await expect(async () => {
    const cut = await box.evaluate((el) => {
      const edge = el.getBoundingClientRect()
      let rings = 0
      for (let at = document.activeElement; at && at !== el; at = at.parentElement) {
        const css = getComputedStyle(at)
        if (css.outlineStyle === "none" || !parseFloat(css.outlineWidth)) continue
        rings++
        const out = parseFloat(css.outlineWidth) + parseFloat(css.outlineOffset)
        const r = at.getBoundingClientRect()
        if (r.top - out < edge.top || r.bottom + out > edge.bottom || r.left - out < edge.left || r.right + out > edge.right)
          return `${at.outerHTML.slice(0, 120)}: ${r.top - out} to ${r.bottom + out}, in ${edge.top} to ${edge.bottom}`
      }
      return rings ? "" : `no ring on ${document.activeElement?.outerHTML.slice(0, 200)}`
    })
    expect(cut).toBe("")
  }).toPass({ timeout: 3000 })
}

/** axe on the current page: no WCAG 2.2 A/AA violations, and sound landmarks. */
export async function expectAccessible(page: Page) {
  // Let opening animations (dialogs fade and zoom in over 150 ms) finish first: axe measures
  // contrast on what's painted, and a half-faded dialog reads as low contrast. Infinite
  // animations (skeleton bones) never finish, so they're skipped.
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        .filter((a) => a.effect?.getComputedTiming().endTime !== Infinity)
        .map((a) => a.finished.catch(() => undefined))
    )
  )
  const results = await new AxeBuilder({ page })
    .options({
      runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"] },
      // Best practices rather than WCAG, but a page has one <main>, and nothing outside its landmarks.
      rules: Object.fromEntries(["landmark-main-is-top-level", "landmark-no-duplicate-main", "landmark-unique", "region"].map((r) => [r, { enabled: true }])),
    })
    .analyze()
  if (process.env.AXE_DEBUG)
    for (const v of results.violations)
      for (const n of v.nodes) console.log(`[axe] ${page.url()} ${v.id}\n${n.html}\n${n.failureSummary}\n`)
  expect(results.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`)).toEqual([])
}

/** The admin's board profile token (a users record with isAdmin), for acting as the team on the record API. */
export async function teamToken(request: APIRequestContext): Promise<string> {
  const res = await request.get(`${API}/api/lort/team/me`, { headers: { Authorization: await adminToken(request) } })
  expect(res.ok()).toBeTruthy()
  return (await res.json()).token
}

/** Applies triage actions to a request as the team. */
export async function triage(request: APIRequestContext, id: string, ...actions: string[]) {
  const token = await adminToken(request)
  for (const action of actions) {
    const res = await request.post(`${API}/api/lort/requests/${id}/status`, { headers: { Authorization: token }, data: { action } })
    expect(res.ok(), `${action}: ${await res.text()}`).toBeTruthy()
  }
}

const TO_ROADMAP = {
  planned: ["accept", "roadmap"],
  progress: ["accept", "roadmap", "start"],
  completed: ["accept", "roadmap", "start", "complete"],
}

/** Moves a pending request onto the roadmap, as the triage bar would. */
export async function putOnRoadmap(request: APIRequestContext, id: string, to: keyof typeof TO_ROADMAP) {
  await triage(request, id, ...TO_ROADMAP[to])
}

/** A seeded request that is already in a roadmap column. */
export async function seedRoadmapRequest(request: APIRequestContext, title: string, to: keyof typeof TO_ROADMAP, board?: string) {
  const seeded = await seedRequest(request, title, board)
  await putOnRoadmap(request, seeded.id, to)
  return seeded
}

/** An internal (hidden) request the team created straight into a roadmap column. */
export async function seedHiddenRoadmapRequest(request: APIRequestContext, title: string, to: "planned" | "progress") {
  const res = await request.post(`${API}/api/collections/requests/records`, {
    headers: { Authorization: await teamToken(request) },
    data: { board: (await boardIds(request)).features, title, internal: true, roadmapStatus: to },
  })
  expect(res.ok(), await res.text()).toBeTruthy()
  return (await res.json()).id as string
}

/** Sets roadmapPublic straight through the API, to put things back after a test that flipped it. */
export async function setRoadmapPublic(request: APIRequestContext, on: boolean) {
  const token = await adminToken(request)
  const list = await (await request.get(`${API}/api/collections/settings/records`, { headers: { Authorization: token } })).json()
  const res = await request.patch(`${API}/api/collections/settings/records/${list.items[0].id}`, {
    headers: { Authorization: token },
    data: { roadmapPublic: on },
  })
  expect(res.ok()).toBeTruthy()
}

/** A roadmap move made by "a teammate", straight through the API. */
export async function moveViaApi(request: APIRequestContext, id: string, from: string, to: string) {
  const res = await request.post(`${API}/api/lort/requests/${id}/roadmap`, {
    headers: { Authorization: await adminToken(request) },
    data: { from, to },
  })
  expect(res.ok(), await res.text()).toBeTruthy()
}

/** A changelog post made through the team API: created, written through the record API, optionally published. */
export async function seedPost(
  request: APIRequestContext,
  data: { title: string; body?: string; labels?: string[]; requests?: string[]; completeAttached?: boolean },
  publish = false
): Promise<{ id: string; slug: string }> {
  const token = await adminToken(request)
  const created = await request.post(`${API}/api/lort/changelogs`, { headers: { Authorization: token } })
  expect(created.ok(), await created.text()).toBeTruthy()
  const { id } = await created.json()
  const saved = await request.patch(`${API}/api/collections/changelogs/records/${id}`, { headers: { Authorization: token }, data })
  expect(saved.ok(), await saved.text()).toBeTruthy()
  const { slug } = await saved.json()
  if (publish) {
    const res = await request.post(`${API}/api/lort/changelogs/${id}/publish`, { headers: { Authorization: token } })
    expect(res.ok(), await res.text()).toBeTruthy()
  }
  return { id, slug }
}

// Email: Lort sends to e2e/mail-sink.mjs, which Playwright starts.

const SINK = "http://127.0.0.1:2526"
const SINK_HOST = process.env.LORT_E2E_CONTAINER === "1" ? "host.docker.internal" : "127.0.0.1"

export const POSTAL = "Driftnote GmbH\n1 Main Street\nVienna, Austria"

export interface SunkMail {
  to: string
  subject: string
  text: string
  html: string
  links: string[]
  headers: Record<string, string> // lower-case names
}

/** Turns email on (through the sink) or off, straight through the API. */
export async function setEmail(request: APIRequestContext, on: boolean) {
  const headers = { Authorization: await adminToken(request) }
  const res = on
    ? await request.put(`${API}/api/lort/email`, {
        headers,
        data: { provider: "smtp", from: "updates@example.test", host: SINK_HOST, port: 2525, username: "", secret: "", postalAddress: POSTAL },
      })
    : await request.delete(`${API}/api/lort/email`, { headers })
  expect(res.ok(), await res.text()).toBeTruthy()
}

/** Sends the test email. Lort allows one every 10 seconds, so it waits its turn. */
export async function testEmail(request: APIRequestContext) {
  const headers = { Authorization: await adminToken(request) }
  await expect(async () => {
    const res = await request.post(`${API}/api/lort/email/test`, { headers })
    expect(res.ok(), await res.text()).toBeTruthy()
  }).toPass({ timeout: 20_000, intervals: [2000] })
}

export async function setMailMode(request: APIRequestContext, mode: "ok" | "quota" | "mailbox" | "reject") {
  expect((await request.post(`${SINK}/mode`, { data: mode, headers: { "Content-Type": "text/plain" } })).ok()).toBeTruthy()
}

export async function clearMail(request: APIRequestContext) {
  expect((await request.delete(`${SINK}/messages`)).ok()).toBeTruthy()
}

/** Waits for an email to this address (with this subject) and returns the latest one. */
export async function mailFor(request: APIRequestContext, to: string, subject?: string): Promise<SunkMail> {
  let mails: SunkMail[] = []
  await expect(async () => {
    const all: SunkMail[] = await (await request.get(`${SINK}/messages?to=${encodeURIComponent(to)}`)).json()
    mails = all.filter((m) => !subject || m.subject === subject)
    expect(mails.length).toBeGreaterThan(0)
  }).toPass({ timeout: 15_000 })
  return mails[mails.length - 1]
}

/** Everything that arrived for this address so far. */
export async function mailsFor(request: APIRequestContext, to: string): Promise<SunkMail[]> {
  return (await request.get(`${SINK}/messages?to=${encodeURIComponent(to)}`)).json()
}

/**
 * Runs every waiting job now instead of after its minute, and waits until none is left: the emails
 * that are due, and for a changelog post first the job that works out who gets them.
 */
export async function runJobs(request: APIRequestContext) {
  const headers = { Authorization: await adminToken(request) }
  await expect(async () => {
    const res = await request.get(`${API}/api/collections/jobs/records?perPage=200&filter=${encodeURIComponent("state = 'queued' || state = 'running'")}`, { headers })
    const { items } = (await res.json()) as { items: { id: string; runAt: string; state: string }[] }
    const now = new Date().toISOString().replace("T", " ")
    for (const j of items.filter((j) => j.state === "queued" && j.runAt > now))
      await request.patch(`${API}/api/collections/jobs/records/${j.id}`, { headers, data: { runAt: now } })
    expect(items).toHaveLength(0)
  }).toPass({ timeout: 30_000, intervals: [500] })
}

/** A board user whose address is confirmed, with their token. */
export async function seedPerson(request: APIRequestContext, name: string): Promise<{ id: string; email: string; token: string }> {
  const email = `${name}-${unique()}@example.com`
  // Confirmed from the start: confirming after a sign-up races the email that asks for it.
  const made = await request.post(`${API}/api/collections/users/records`, {
    headers: { Authorization: await adminToken(request) },
    data: { email, password: "correcthorse", passwordConfirm: "correcthorse", verified: true },
  })
  expect(made.ok(), await made.text()).toBeTruthy()
  const { id } = await made.json()
  const auth = await request.post(`${API}/api/collections/users/auth-with-password`, { data: { identity: email, password: "correcthorse" } })
  return { id, email, token: (await auth.json()).token }
}

/** The path and query of the email's link to this page. */
export function linkIn(mail: SunkMail, path: string): string {
  const link = mail.links.find((l) => l.includes(path))
  expect(link, mail.text).toBeTruthy()
  const u = new URL(link!)
  return u.pathname + u.search
}
