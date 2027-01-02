import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { ClientResponseError } from "pocketbase"
import { toast } from "sonner"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { EmailBanner } from "@/components/dashboard/email-banner"
import { addressLine, EmailSection, expiredLine, heldLine, sendingProblem } from "@/components/dashboard/settings/email-section"
import { TeamSection } from "@/components/dashboard/settings/team-section"
import type { EmailStatus } from "@/lib/api"
import { DEFAULT_CONFIG } from "@/lib/config"

const { api, refresh, features } = vi.hoisted(() => ({
  api: { emailStatus: vi.fn(), saveEmail: vi.fn(), testEmail: vi.fn(), turnOffEmail: vi.fn(), invite: vi.fn(), teamList: vi.fn() },
  refresh: vi.fn(),
  features: { email: true },
}))
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<typeof import("@/lib/api")>()), ...api }))
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh }) }))
vi.mock("sonner", () => ({ toast: vi.fn() }))
vi.mock("@/app/providers", () => ({ useConfig: () => ({ ...DEFAULT_CONFIG, features: { ...DEFAULT_CONFIG.features, ...features } }) }))

const off: EmailStatus = {
  on: false, provider: "resend", from: "", suggestedFrom: "updates@feedback.driftnote.app", host: "", port: 0, username: "",
  hasSecret: false, waiting: 0, paused: "", failedLastHour: 0, broken: false, subscribers: 0, resumesAt: null, expired: 0, postalAddress: "",
}
const on: EmailStatus = {
  ...off, on: true, provider: "smtp", from: "updates@driftnote.app", host: "mail.driftnote.app", port: 587, username: "me", hasSecret: true, subscribers: 412,
  postalAddress: "Driftnote GmbH\n1 Main Street",
}

const show = (ui: React.ReactNode) =>
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{ui}</QueryClientProvider>)

beforeEach(() => {
  features.email = true
  for (const f of [...Object.values(api), refresh, vi.mocked(toast)]) f.mockReset()
  api.emailStatus.mockResolvedValue(off)
})

describe("Settings → Email", () => {
  it("shows bones, then an error with a retry", async () => {
    api.emailStatus.mockRejectedValueOnce(new ClientResponseError({ status: 500 }))
    const { container } = show(<EmailSection />)
    expect(container.querySelector("[aria-busy=true]")).not.toBeNull()
    await userEvent.click(await screen.findByRole("button", { name: "Try again" }))
    expect(await screen.findByText("Email is off")).toBeInTheDocument()
  })

  it("sets up Resend from off", async () => {
    show(<EmailSection />)
    expect(await screen.findByText("People can still sign up, suggest and vote.")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Send a test email" })).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Set up email" }))
    expect(await screen.findByLabelText("Send emails from")).toHaveValue("updates@feedback.driftnote.app")
    expect(screen.queryByRole("button", { name: "Turn off email" })).toBeNull()

    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Paste your Resend API key.")).toBeInTheDocument()
    expect(screen.getByText("Enter your name or business name and your postal address.")).toBeInTheDocument()
    expect(api.saveEmail).not.toHaveBeenCalled()

    await userEvent.type(screen.getByLabelText("Resend API key"), "re_wrong")
    await userEvent.type(screen.getByLabelText("Your name and postal address"), "Driftnote GmbH{Enter}1 Main Street{Enter}")
    api.saveEmail.mockRejectedValueOnce(
      new ClientResponseError({ status: 400, response: { message: "Resend doesn't recognise that API key. Copy it again from Resend.", data: {} } })
    )
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Resend doesn't recognise that API key. Copy it again from Resend.")).toBeInTheDocument()

    let finish: (s: EmailStatus) => void = () => {}
    api.saveEmail.mockReturnValueOnce(new Promise((r) => (finish = r)))
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    expect(screen.getByRole("button", { name: "Checking the connection…" })).toHaveAttribute("aria-disabled", "true")
    expect(api.saveEmail).toHaveBeenLastCalledWith(expect.anything(), expect.objectContaining({ postalAddress: "Driftnote GmbH\n1 Main Street" }))
    finish({ ...on, provider: "resend", from: "updates@feedback.driftnote.app" })
    await waitFor(() => expect(toast).toHaveBeenCalledWith("Email is on."))
    expect(refresh).toHaveBeenCalled()
    expect(await screen.findByText("Connected through Resend")).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  })

  it("keeps the saved password for the same server only, and never has it", async () => {
    api.emailStatus.mockResolvedValue(on)
    show(<EmailSection />)
    expect(await screen.findByText("Connected to mail.driftnote.app")).toBeInTheDocument()
    expect(screen.getByText("Sending as updates@driftnote.app · 412 verified subscribers")).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: "Change" }))
    const password = await screen.findByLabelText("Password")
    expect(password).toHaveValue("")
    expect(password).toHaveAttribute("placeholder", "Saved. Leave empty to keep it.")

    await userEvent.type(screen.getByLabelText("Host"), ".example")
    expect(password).not.toHaveAttribute("placeholder")
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Enter the password for this mail server.")).toBeInTheDocument()
    expect(api.saveEmail).not.toHaveBeenCalled()
  })

  it("turns off behind a confirm", async () => {
    api.emailStatus.mockResolvedValue(on)
    api.turnOffEmail.mockResolvedValue(undefined)
    show(<EmailSection />)
    await userEvent.click(await screen.findByRole("button", { name: "Change" }))
    await userEvent.click(await screen.findByRole("button", { name: "Turn off email" }))
    expect(await screen.findByText("Emails that are still waiting won't be sent.")).toBeInTheDocument()
    expect(api.turnOffEmail).not.toHaveBeenCalled()
    api.emailStatus.mockResolvedValue({ ...on, on: false })
    await userEvent.click(screen.getByRole("button", { name: "Turn off" }))
    expect(await screen.findByText("Email is off")).toBeInTheDocument()
    expect(refresh).toHaveBeenCalled()
  })

  it("sends a test email", async () => {
    api.emailStatus.mockResolvedValue(on)
    api.testEmail.mockResolvedValue({ to: "luk@driftnote.app" })
    show(<EmailSection />)
    await userEvent.click(await screen.findByRole("button", { name: "Send a test email" }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith("Sent a test email to luk@driftnote.app."))
  })

  it("counts one subscriber", async () => {
    api.emailStatus.mockResolvedValue({ ...on, subscribers: 1 })
    show(<EmailSection />)
    expect(await screen.findByText("Sending as updates@driftnote.app · 1 verified subscriber")).toBeInTheDocument()
  })

  it("says when held emails go on, in local time and without a warning", async () => {
    const resumesAt = new Date(2027, 0, 2, 2, 0).toISOString()
    api.emailStatus.mockResolvedValue({ ...on, paused: "reserve", waiting: 300, resumesAt })
    show(<EmailSection />)
    const line = await screen.findByText(
      "300 emails are waiting. More go out from 02 Jan, 02:00. Lort keeps the rest of your provider's daily limit for password resets and sign-ups."
    )
    expect(line.closest("[role=status]")!.querySelector("svg")).toBeNull()
    expect(heldLine({ ...on, paused: "reserve", waiting: 1, resumesAt })).toMatch(/^1 email is waiting\. It goes out from 02 Jan, 02:00\./)
    expect(heldLine({ ...on, paused: "limit", waiting: 3 })).toBeNull()
  })

  it("says how many emails were dropped", async () => {
    expect(expiredLine(on)).toBeNull()
    expect(expiredLine({ ...on, expired: 1 })).toBe(
      "1 email couldn't go out within 14 days and was dropped. A bigger plan at your provider sends more a day."
    )
    api.emailStatus.mockResolvedValue({ ...on, expired: 12 })
    show(<EmailSection />)
    const line = await screen.findByText(/^12 emails couldn't go out within 14 days and were dropped\./)
    expect(line.querySelector("svg")).not.toBeNull()
  })

  it("asks for the postal address when a board has none", async () => {
    expect(addressLine(on)).toBeNull()
    expect(expiredLine({ ...on, postalAddress: "", expired: 3 })).toBeNull()
    api.emailStatus.mockResolvedValue({ ...on, postalAddress: "", paused: "address", waiting: 2 })
    show(<EmailSection />)
    const line = await screen.findByText("News and changelog emails wait until you add your postal address. Choose Change to add it.")
    expect(line.querySelector("svg")).not.toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Change" }))
    expect(await screen.findByLabelText("Your name and postal address")).toHaveValue("")
  })

  it("says what's wrong with sending", () => {
    expect(sendingProblem(on)).toBeNull()
    expect(sendingProblem({ ...on, paused: "limit", waiting: 2 })).toBe(
      "Your provider's sending limit is reached. 2 emails are waiting and go out when it resets."
    )
    expect(sendingProblem({ ...on, paused: "limit", waiting: 1 })).toBe(
      "Your provider's sending limit is reached. 1 email is waiting and goes out when it resets."
    )
    expect(sendingProblem({ ...on, failedLastHour: 1, waiting: 3 })).toBe("The last emails didn't go out. 3 are waiting.")
    expect(sendingProblem({ ...on, broken: true })).toBe("The last emails didn't go out.")
  })
})

describe("EmailBanner", () => {
  const text = "Emails aren't going out. Check your email settings."
  it.each([
    [{ failedLastHour: 4 }, false],
    [{ failedLastHour: 5 }, true],
    [{ broken: true }, true],
  ])("with %o shows: %s", async (over, shows) => {
    api.emailStatus.mockResolvedValue({ ...on, ...over })
    show(<EmailBanner />)
    await waitFor(() => expect(api.emailStatus).toHaveBeenCalled())
    if (shows) expect(await screen.findByText(text)).toBeInTheDocument()
    else {
      await new Promise((r) => setTimeout(r, 30))
      expect(screen.queryByText(text)).toBeNull()
    }
  })

  it("doesn't even ask while email is off", () => {
    features.email = false
    show(<EmailBanner />)
    expect(api.emailStatus).not.toHaveBeenCalled()
  })
})

describe("Invite an admin", () => {
  const open = async () => {
    api.teamList.mockResolvedValue({ items: [], you: "" })
    show(<TeamSection />)
    await userEvent.click(screen.getByRole("button", { name: "Invite an admin" }))
    await userEvent.type(await screen.findByLabelText("Their email"), "sofia@driftnote.app")
  }

  it("emails the invite, and still shows the link", async () => {
    api.invite.mockResolvedValue({ link: "https://f.example/x", emailed: true })
    await open()
    await userEvent.click(screen.getByRole("button", { name: "Send invite" }))
    expect(await screen.findByText("Invite sent")).toBeInTheDocument()
    expect(screen.getByText(/An email is on its way to sofia@driftnote.app\./)).toBeInTheDocument()
    expect(screen.getByLabelText("Invite link")).toHaveValue("https://f.example/x")
    expect(api.invite).toHaveBeenCalledWith(expect.anything(), "sofia@driftnote.app", true)
  })

  it("shows why it was refused, in the form", async () => {
    api.invite.mockRejectedValue(new ClientResponseError({ status: 400, response: { message: "You're already on the team.", data: {} } }))
    await open()
    await userEvent.click(screen.getByRole("button", { name: "Send invite" }))
    expect(await screen.findByText("You're already on the team.")).toBeInTheDocument()
    expect(screen.queryByText("Invite sent")).toBeNull()
  })

  it("only makes a link when email is off", async () => {
    features.email = false
    api.invite.mockResolvedValue({ link: "https://f.example/x", emailed: false })
    await open()
    await userEvent.click(screen.getByRole("button", { name: "Create invite link" }))
    expect(await screen.findByText("Send them this link")).toBeInTheDocument()
  })
})
