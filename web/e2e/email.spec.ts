import { expect, test, type Page } from "@playwright/test"
import { ADMIN, clearMail, expectAccessible, expectNoSidewaysScroll, linkIn, mailFor, POSTAL, setEmail, setMailMode, signInAdmin, testEmail, unique } from "./helpers"

// Email is on for this file only: the other specs sign people up and expect no inbox step.
test.beforeAll(async ({ request }) => {
  await setMailMode(request, "ok")
  await clearMail(request)
  await setEmail(request, true)
})
test.afterAll(async ({ request }) => {
  await setMailMode(request, "ok")
  await setEmail(request, false)
})

const PASSWORD = "correcthorse"

async function signUp(page: Page, email: string) {
  await page.goto("/feedback")
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByLabel("Email").fill(email)
  await dialog.getByLabel("Password").fill(PASSWORD)
  await dialog.getByRole("button", { name: "Create account" }).click()
  await expect(page.getByRole("dialog", { name: "Check your inbox" })).toBeVisible()
}

test("sign up, confirm from the email on another device, and the first page notices", async ({ page, request, browser }) => {
  const email = `new-${unique()}@example.com`
  await signUp(page, email)
  await expect(page.getByRole("heading", { name: "Check your inbox" })).toBeFocused()
  await expect(page.getByRole("button", { name: /Resend the email \(\d+ s\)/ })).toBeVisible()
  await expectAccessible(page)

  const mail = await mailFor(request, email)
  expect(mail.subject).toBe("Confirm your email for the Driftnote feedback board")
  expect(mail.html).toContain("Confirm my email")

  const device = await browser.newContext({ colorScheme: test.info().project.use.colorScheme })
  const phone = await device.newPage()
  await phone.goto(linkIn(mail, "/verify?token="))
  await expect(phone.getByRole("heading", { name: "Confirm your email" })).toBeVisible()
  await expectAccessible(phone)
  await expect(page.getByText("Your email is confirmed.")).toHaveCount(0) // opening the link isn't enough
  await phone.getByRole("button", { name: "Confirm my email" }).click()
  await expect(phone.getByRole("heading", { name: "Your email is confirmed" })).toBeVisible()
  await expectAccessible(phone)
  await device.close()

  await expect(page.getByText("Your email is confirmed.")).toBeVisible({ timeout: 10_000 })
  await expectAccessible(page)
  await page.getByRole("button", { name: "Continue" }).click()
  await expect(page.getByRole("dialog")).toBeHidden()
  await expect(page.getByRole("button", { name: /your account/ })).toBeFocused() // Sign in is gone
})

test("signing up inside Suggest something shows the inbox step, then the form", async ({ page }) => {
  await page.goto("/feedback")
  await page.getByRole("button", { name: "Suggest something" }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByLabel("Email").fill(`suggest-${unique()}@example.com`)
  await dialog.getByLabel("Password").fill(PASSWORD)
  await dialog.getByRole("button", { name: "Create account" }).click()
  await expect(dialog.getByRole("heading", { name: "Check your inbox" })).toBeVisible()
  await expect(dialog.getByLabel("Title")).toHaveCount(0)
  await dialog.getByRole("button", { name: "Skip for now" }).click()
  await expect(dialog.getByLabel("Title")).toBeFocused()
  await page.keyboard.press("Escape")

  // Not confirmed yet, so Your profile offers the email again.
  await page.getByRole("button", { name: /your account/ }).click()
  await page.getByRole("menuitem", { name: "Your profile" }).click()
  await expect(page.getByText(/isn't confirmed yet/)).toBeVisible()
  await expectAccessible(page)
})

test("a forgotten password is reset from the email, once", async ({ page, request }) => {
  const email = `forgot-${unique()}@example.com`
  await signUp(page, email)
  await page.keyboard.press("Escape")
  await page.getByRole("button", { name: /your account/ }).click()
  await page.getByRole("menuitem", { name: "Sign out" }).click()
  await mailFor(request, email) // the verification

  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await dialog.getByLabel("Email").fill(email)
  await dialog.getByRole("button", { name: "Forgot your password?" }).click()
  await expect(dialog.getByLabel("Email")).toHaveValue(email)
  await dialog.getByRole("button", { name: "Send the link" }).click()
  await expect(dialog.getByText(`If there's an account for ${email}, a link is on its way. It works for 30 minutes.`)).toBeVisible()
  await expectAccessible(page)

  const link = linkIn(await mailFor(request, email, "Reset your Driftnote feedback board password"), "/reset-password?token=")
  const choose = async (password: string) => {
    await page.goto(link)
    await page.getByLabel("New password").fill(password)
    await page.getByLabel("Type it again").fill(password)
    await page.getByRole("button", { name: "Save password" }).click()
  }
  await choose("newpassword1")
  await expect(page.getByRole("heading", { name: "You're all set" })).toBeVisible()
  await expectAccessible(page)

  await page.getByRole("link", { name: "Back to the board" }).click()
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await dialog.getByLabel("Email").fill(email)
  await dialog.getByLabel("Password").fill("newpassword1")
  await dialog.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(page.getByRole("button", { name: /your account/ })).toBeVisible()

  await choose("newpassword2") // the link worked once
  await expect(page.getByRole("heading", { name: "This link has expired" })).toBeVisible()
  await expectAccessible(page)
  await page.getByRole("button", { name: "Send a new link" }).click()
  await expect(page.getByRole("dialog").getByLabel("Email")).toHaveValue(email)
  await expectAccessible(page)
})

test("a dead verification link says so", async ({ page }) => {
  await page.goto("/verify?token=bad")
  await page.getByRole("button", { name: "Confirm my email" }).click()
  await expect(page.getByRole("heading", { name: "This link has expired" })).toBeVisible()
  await expect(page.getByText("Sign in, then send a new one from Your profile.")).toBeVisible()
  await expectAccessible(page)
})

test("an invite arrives by email and leads into the dashboard", async ({ page, request, browser }) => {
  // As long as addresses get, with nowhere natural to break.
  const email = `sofia-${unique()}.with.a.very.long.name.and.department@aratherlongcompanynameofsomekind.example.com`
  await signInAdmin(page)
  await page.goto("/dashboard/settings")
  await page.getByRole("button", { name: "Invite an admin" }).click()
  await page.getByLabel("Their email").fill(ADMIN.email)
  await page.getByRole("button", { name: "Send invite" }).click()
  await expect(page.getByText("You're already on the team.")).toBeVisible()
  await page.getByLabel("Their email").fill(email)
  await page.getByRole("button", { name: "Send invite" }).click()
  const sent = page.getByRole("dialog", { name: "Invite sent" })
  await expect(sent).toBeVisible()
  await expectAccessible(page)
  const desktop = page.viewportSize()!
  await page.setViewportSize({ width: 375, height: 812 })
  expect(await sent.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
  for (const inside of [sent.getByText(email), sent.getByLabel("Invite link"), sent.getByRole("button", { name: "Copy link" })]) {
    const box = (await inside.boundingBox())!
    expect(box.x + box.width).toBeLessThanOrEqual(375)
  }
  await page.setViewportSize(desktop)

  const mail = await mailFor(request, email)
  expect(mail.subject).toMatch(/ invited you to the Driftnote feedback board team$/)
  const invitee = await browser.newPage()
  await invitee.goto(linkIn(mail, "/dashboard/invite?token="))
  await invitee.getByLabel("Choose a password").fill("correcthorse-sofia")
  await invitee.getByLabel("Type it again").fill("correcthorse-sofia")
  await invitee.getByRole("button", { name: "Join the team" }).click()
  await invitee.waitForURL(/\/dashboard\/requests/)
  await invitee.close()

  // Settings fits a phone, and the narrow column beside both sidebars.
  await page.getByRole("button", { name: "Done" }).click()
  for (const width of [375, 768, 1024]) {
    await page.setViewportSize({ width, height: 812 })
    await expect(page.getByRole("button", { name: "Copy invite link" }).last()).toBeVisible()
    await expect(page.getByRole("button", { name: "Send a test email" })).toBeVisible()
    await expectNoSidewaysScroll(page)
    // Each board's name has room to be read.
    for (const name of await page.locator("#boards input[aria-label^='Name of']").all()) expect((await name.boundingBox())!.width).toBeGreaterThan(75)
    await expectAccessible(page)
  }
})

test("the settings: wrong details, a test email, and off and on again", async ({ page, request }) => {
  await signInAdmin(page)
  await page.goto("/dashboard/settings#email")
  const section = page.locator("#email")
  await expect(section.getByText("Sending as updates@example.test")).toBeVisible()
  await expectAccessible(page)

  await section.getByRole("button", { name: "Change" }).click()
  const dialog = page.getByRole("dialog", { name: "Change how email is sent" })
  await dialog.getByLabel("Port").fill("2599")
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog.getByText("Couldn't reach the mail server. Check the host and port.")).toBeVisible({ timeout: 15_000 })
  await expectAccessible(page)
  await dialog.getByLabel("Port").fill("2525")
  const address = dialog.getByLabel("Your name and postal address")
  await expect(address).toHaveValue(POSTAL)
  await address.fill("")
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(dialog.getByText("Enter your name or business name and your postal address.")).toBeVisible()
  await expectAccessible(page)
  await address.fill(POSTAL)
  await dialog.getByRole("button", { name: "Save" }).click()
  await expect(page.getByText("Email is on.")).toBeVisible()
  await expect(dialog).toBeHidden()

  await clearMail(request)
  await section.getByRole("button", { name: "Send a test email" }).click()
  await expect(page.getByText(`Sent a test email to ${ADMIN.email}.`)).toBeVisible()
  expect((await mailFor(request, ADMIN.email)).subject).toBe("Email works on the Driftnote feedback board")

  await section.getByRole("button", { name: "Change" }).click()
  await dialog.getByRole("button", { name: "Turn off email" }).click()
  await expect(page.getByRole("alertdialog")).toBeVisible()
  await expectAccessible(page)
  await page.getByRole("button", { name: "Turn off", exact: true }).click()
  await expect(section.getByText("Email is off")).toBeVisible()
  await section.getByRole("button", { name: "Set up email" }).click()
  await expect(page.getByLabel("Port")).toHaveValue("2525") // the details are kept
  await page.setViewportSize({ width: 375, height: 600 })
  await page.getByRole("button", { name: "Save" }).scrollIntoViewIfNeeded()
  await expect(page.getByRole("button", { name: "Save" })).toBeInViewport()
  await expectAccessible(page)
  await page.getByRole("button", { name: "Save" }).click()
  await expect(section.getByText("Sending as updates@example.test")).toBeVisible()
})

test("the provider's limit pauses the emails, and they go out once it lifts", async ({ page, request }) => {
  const people = [`first-${unique()}@example.com`, `second-${unique()}@example.com`]
  await setMailMode(request, "quota")
  for (const email of people) {
    await signUp(page, email)
    await page.keyboard.press("Escape")
    await page.getByRole("button", { name: /your account/ }).click()
    await page.getByRole("menuitem", { name: "Sign out" }).click()
  }
  await signInAdmin(page)
  await page.goto("/dashboard/settings#email")
  const paused = page.getByText("Your provider's sending limit is reached. 2 emails are waiting and go out when it resets.")
  await expect(async () => {
    await page.reload()
    await expect(paused).toBeVisible({ timeout: 2000 })
  }).toPass({ timeout: 20_000 })
  await expectAccessible(page)

  await setMailMode(request, "ok")
  await testEmail(request)
  for (const email of people) expect((await mailFor(request, email)).links).toHaveLength(2)
  await page.reload()
  await expect(page.locator("#email").getByText("Sending as updates@example.test")).toBeVisible()
  await expect(paused).toHaveCount(0)
})
