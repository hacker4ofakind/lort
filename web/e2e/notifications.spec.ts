import { expect, test, type APIRequestContext, type Page } from "@playwright/test"
import {
  adminToken,
  API,
  boardIds,
  clearMail,
  expectAccessible,
  expectNoSidewaysScroll,
  expectWholeFocusRing,
  linkIn,
  mailsFor,
  putOnRoadmap,
  runJobs,
  seedPerson,
  seedPost,
  setEmail,
  setMailMode,
  signInAdmin,
  teamToken,
  triage,
  unique,
} from "./helpers"

// Email is on for this file only, as in email.spec.ts.
test.beforeAll(async ({ request }) => {
  await setMailMode(request, "ok")
  await setEmail(request, true)
})
test.afterAll(async ({ request }) => setEmail(request, false))
test.beforeEach(async ({ request }) => clearMail(request))

const BOARD = "Driftnote feedback board"

type Person = Awaited<ReturnType<typeof seedPerson>>

/** A request by author that voter wants too, in progress. */
async function wanted(request: APIRequestContext, title: string, author: Person, voter: Person): Promise<string> {
  const res = await request.post(`${API}/api/collections/requests/records`, {
    headers: { Authorization: author.token },
    data: { board: (await boardIds(request)).features, title, body: "Please." },
  })
  expect(res.ok(), await res.text()).toBeTruthy()
  const { id } = await res.json()
  expect((await request.post(`${API}/api/lort/requests/${id}/vote`, { headers: { Authorization: voter.token } })).ok()).toBeTruthy()
  await putOnRoadmap(request, id, "progress")
  return id
}

async function signIn(page: Page, who: Person) {
  await page.goto("/feedback")
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await dialog.getByLabel("Email").fill(who.email)
  await dialog.getByLabel("Password").fill("correcthorse")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(page.getByRole("button", { name: /your account/ })).toBeVisible()
}

async function openProfile(page: Page) {
  await page.getByRole("button", { name: /your account/ }).click()
  await page.getByRole("menuitem", { name: "Your profile" }).click()
  await expect(page.getByRole("dialog", { name: "Your profile" })).toBeVisible()
}

/** At a phone's size nothing sticks out and axe finds nothing; then back to the desktop. */
async function checkOnPhone(page: Page) {
  const desktop = page.viewportSize()!
  await page.setViewportSize({ width: 375, height: 600 })
  await expectNoSidewaysScroll(page)
  await expectAccessible(page)
  await page.setViewportSize(desktop)
}

test("it shipped: the toast, the email, unsubscribing, and then nothing more", async ({ page, request, browser }) => {
  const [ana, ben] = [await seedPerson(request, "ana"), await seedPerson(request, "ben")]
  const title = `Dark mode ${unique()}`
  const id = await wanted(request, title, ana, ben)
  await signInAdmin(page)
  await page.goto(`/dashboard/requests/${id}`)
  await page.getByRole("button", { name: /^Complete/ }).click()
  await expect(page.getByText("Marked as completed · 2 people will be notified")).toBeVisible()
  await runJobs(request)
  const [mine, ...more] = await mailsFor(request, ana.email)
  expect(more).toHaveLength(0)
  expect(mine.subject).toBe(`“${title}” shipped · ${BOARD}`)
  expect(mine.text).toContain("You suggested this, and now it's done:")
  const [theirs] = await mailsFor(request, ben.email)
  expect(theirs.text).toContain("You voted for this, and now it's done:")

  // Ben's board is open while he unsubscribes on his phone, signed out.
  const device = await browser.newContext({ colorScheme: test.info().project.use.colorScheme })
  const board = await device.newPage()
  await signIn(board, ben)
  const phone = await (await browser.newContext({ colorScheme: test.info().project.use.colorScheme })).newPage()
  await phone.goto(linkIn(theirs, "/unsubscribe?token="))
  await expect(phone.getByRole("heading", { name: "Stop emails about shipped ideas?" })).toBeVisible()
  await expectAccessible(phone)
  await checkOnPhone(phone)
  await phone.getByRole("button", { name: "Stop these emails" }).click()
  await expect(phone.getByRole("heading", { name: "You're unsubscribed" })).toBeFocused()
  await expectAccessible(phone)
  await checkOnPhone(phone)
  await phone.context().close()

  await openProfile(board)
  await expect(board.getByRole("switch", { name: "It shipped" })).not.toBeChecked()
  await expect(board.getByRole("switch", { name: "Changelog" })).toBeChecked()
  await expectAccessible(board)
  await checkOnPhone(board)

  // On a phone, saving a switch leaves every switch uncovered.
  await board.setViewportSize({ width: 375, height: 600 })
  await board.getByRole("switch", { name: "Changelog" }).click()
  await expect(board.getByRole("dialog").getByText("Saved", { exact: true })).toBeVisible()
  const replies = board.getByRole("switch", { name: "Replies from the team" })
  await replies.click({ timeout: 2000 }) // fails while anything lies over it
  await expect(replies).not.toBeChecked()
  // Tabbing from the last button back up to the close button scrolls all of its ring into view.
  const profile = board.getByRole("dialog")
  await profile.getByRole("button", { name: "Save", exact: true }).focus()
  await board.keyboard.press("Tab")
  await expect(profile.getByRole("button", { name: "Close" })).toBeFocused()
  await expectWholeFocusRing(profile)
  await device.close()

  await clearMail(request)
  const next = await wanted(request, `Offline mode ${unique()}`, ana, ben)
  await triage(request, next, "complete")
  await runJobs(request)
  expect(await mailsFor(request, ana.email)).toHaveLength(1)
  expect(await mailsFor(request, ben.email)).toHaveLength(0)
})

test("Undo sends nothing", async ({ page, request }) => {
  const [ana, ben] = [await seedPerson(request, "ana"), await seedPerson(request, "ben")]
  const id = await wanted(request, `Second thoughts ${unique()}`, ana, ben)
  await signInAdmin(page)
  await page.goto(`/dashboard/requests/${id}`)
  await page.getByRole("button", { name: /^Complete/ }).click()
  await page.getByRole("button", { name: /^Undo/ }).click()
  await expect(page.getByText("Moved back to In progress")).toBeVisible()
  await runJobs(request)
  expect([...(await mailsFor(request, ana.email)), ...(await mailsFor(request, ben.email))]).toHaveLength(0)
})

test("publishing a post with a request sends one combined email", async ({ page, request }) => {
  const [ana, ben] = [await seedPerson(request, "ana"), await seedPerson(request, "ben")]
  const wish = `Dark mode ${unique()}`
  const title = `Faster everything ${unique()}`
  const requests = [await wanted(request, wish, ana, ben)]
  const post = await seedPost(request, { title, body: "## What changed\n\nIt is **better**, [see](/feedback).", requests, completeAttached: true })
  const headers = { Authorization: await adminToken(request) }
  const { people } = await (await request.get(`${API}/api/lort/changelogs/${post.id}/audience`, { headers })).json()

  await signInAdmin(page)
  await page.goto(`/dashboard/changelog/${post.id}`)
  await page.getByRole("button", { name: "Publish", exact: true }).click()
  await expect(page.getByText(`Goes live and emails ${people} verified subscribers.`)).toBeVisible()
  await expectAccessible(page)
  await checkOnPhone(page)
  await page.getByRole("button", { name: /^Publish now/ }).click()
  await expect(page.getByText(`Published, and 1 request marked as completed. ${people} people get an email in a minute.`)).toBeVisible()
  await runJobs(request)

  const mails = await mailsFor(request, ben.email)
  expect(mails.map((m) => m.subject)).toEqual([`${title} · ${BOARD}`])
  const [mail] = mails
  expect(mail.text).toContain("You wanted this, and it's in this update:")
  expect(mail.text).toContain(wish)
  expect(mail.html).toContain("<strong")
  expect(linkIn(mail, "/changelog/")).toBe(`/changelog/${post.slug}`)
  expect(mail.headers["list-unsubscribe"]).toMatch(/^<http:\/\/.+\/api\/lort\/unsubscribe\?token=\w{32}&kind=changelog>$/)
  expect(mail.headers["list-unsubscribe-post"]).toBe("List-Unsubscribe=One-Click")
  expect(mail.text + mail.html + mail.subject).not.toContain("Lort")
  expect(await mailsFor(request, ana.email)).toHaveLength(1)

  // The mail app's own button: no page, no session.
  const url = new URL(mail.headers["list-unsubscribe"].slice(1, -1))
  const oneClick = await request.post(`${API}${url.pathname}${url.search}`, { form: { "List-Unsubscribe": "One-Click" } })
  expect(oneClick.status()).toBe(200)
})

test("on a phone the publish menu stays put while the post saves, and scrolls inside the screen", async ({ page, request }) => {
  const post = await seedPost(request, { title: `Small screens ${unique()}`, body: "Hello." })
  await signInAdmin(page)
  await page.setViewportSize({ width: 375, height: 600 })
  await page.goto(`/dashboard/changelog/${post.id}`)
  const publish = page.getByRole("button", { name: "Publish", exact: true })
  const before = await publish.boundingBox()
  await page.getByRole("textbox", { name: "Title" }).pressSequentially("!")
  await publish.click() // saves what was typed first
  await expect(page.getByText("Saved", { exact: true })).toBeVisible()
  expect(await publish.boundingBox()).toEqual(before)

  const menu = page.getByRole("dialog", { name: "Publish" })
  const pageScroll = await page.evaluate(() => window.scrollY)
  await menu.getByRole("button", { name: /^Schedule…/ }).click()
  const schedule = menu.getByRole("button", { name: /^Schedule for/ })
  await expect(schedule).toBeAttached()
  await expect(menu).toBeInViewport({ ratio: 1 })
  const { top, remaining } = await menu.evaluate((el) => ({
    top: el.scrollTop,
    remaining: el.scrollHeight - el.clientHeight - el.scrollTop,
  }))
  expect(remaining).toBeGreaterThan(0)
  // Exercise scrolling over the menu itself. scrollIntoViewIfNeeded can scroll outer ancestors too.
  await menu.hover()
  await page.mouse.wheel(0, remaining)
  await expect.poll(() => menu.evaluate((el) => el.scrollTop)).toBeGreaterThan(top)
  await expect(schedule).toBeInViewport({ ratio: 1 })
  expect(await page.evaluate(() => window.scrollY)).toBe(pageScroll)
  await expectNoSidewaysScroll(page)
  await expectAccessible(page)

  // By keyboard: Enter keeps the focus on the day, and the arrows move it.
  const today = menu.getByRole("button", { name: /, selected$/ })
  await today.focus()
  await page.keyboard.press("Enter")
  await expect(today).toBeFocused()
  const first = await today.getAttribute("aria-label")
  await page.keyboard.press("ArrowRight")
  await page.keyboard.press("ArrowDown")
  await expect(today).not.toBeFocused()
  await page.keyboard.press("Enter")
  await expect(today).toBeFocused()
  expect(await today.getAttribute("aria-label")).not.toBe(first)
  await expectWholeFocusRing(menu)

  // Each control that Tab brings in from below the edge shows its whole ring.
  const controls = [menu.getByRole("textbox", { name: "Hour" }), menu.getByRole("textbox", { name: "Minute" }), menu.getByRole("button", { name: /^Schedule for/ })]
  let from = today
  for (const control of controls) {
    await from.focus()
    await control.evaluate((el) => {
      const box = el.closest("[data-slot=popover-content]")!
      box.scrollTop += el.getBoundingClientRect().bottom - box.getBoundingClientRect().bottom - 1
    })
    await page.keyboard.press("Tab")
    await expect(control).toBeFocused()
    await expectWholeFocusRing(menu)
    from = control
  }
})

test("a team reply reaches the author and the commenters", async ({ page, request }) => {
  const [ana, ben] = [await seedPerson(request, "ana"), await seedPerson(request, "ben")]
  const title = `Sync ${unique()}`
  const id = await wanted(request, title, ana, ben)
  const say = async (token: string, body: string) => {
    const res = await request.post(`${API}/api/collections/comments/records`, { headers: { Authorization: token }, data: { request: id, body } })
    expect(res.ok(), await res.text()).toBeTruthy()
  }
  await say(ben.token, "Any news?")
  await say(await teamToken(request), "On it.\nNext week.")
  await runJobs(request)
  for (const who of [ana, ben]) {
    const mails = await mailsFor(request, who.email)
    expect(mails).toHaveLength(1)
    expect(mails[0].subject).toContain(`replied to “${title}” · ${BOARD}`)
    expect(mails[0].text).toContain("On it.\r\nNext week.")
  }

  const [mail] = await mailsFor(request, ana.email)
  await page.goto(linkIn(mail, `/feedback/${id}`))
  await expect(page.getByText("Next week.")).toBeVisible()
})

test("links that don't work, and a hidden idea behind a sign-in", async ({ page, request }) => {
  await page.goto("/unsubscribe?token=bad&kind=changelog")
  await page.getByRole("button", { name: "Stop these emails" }).click()
  await expect(page.getByRole("heading", { name: "This link doesn't work" })).toBeFocused()
  await expectAccessible(page)

  const [ana, ben] = [await seedPerson(request, "ana"), await seedPerson(request, "ben")]
  const title = `Hidden ${unique()}`
  const id = await wanted(request, title, ana, ben)
  const headers = { Authorization: await adminToken(request) }
  expect((await request.patch(`${API}/api/collections/requests/records/${id}`, { headers, data: { visible: false } })).ok()).toBeTruthy()
  await page.goto(`/feedback/${id}`)
  await expect(page.getByText("If it's yours, sign in to see it.")).toBeVisible()
  await expectAccessible(page)
  await page.getByRole("main").getByRole("button", { name: "Sign in" }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await dialog.getByLabel("Email").fill(ana.email)
  await dialog.getByLabel("Password").fill("correcthorse")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(page.getByRole("heading", { name: title })).toBeVisible()
})
