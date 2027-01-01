import { StrictMode } from "react"
import { act, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { ClientResponseError } from "pocketbase"
import { toast } from "sonner"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { AccountMenu } from "@/components/board/account-menu"
import { AuthGateProvider } from "@/components/board/auth-gate"
import { ProfileDialog } from "@/components/board/profile-dialog"
import { SuggestDialog } from "@/components/board/suggest-dialog"
import { useVote } from "@/components/board/use-vote"
import { DEFAULT_CONFIG } from "@/lib/config"
import { pb } from "@/lib/pocketbase"
import { fakeToken, person, signIn } from "@/test/session"

const { config, vote } = vi.hoisted(() => ({ config: { email: true }, vote: vi.fn() }))
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn(), refresh: vi.fn() }) }))
vi.mock("sonner", () => ({ toast: vi.fn() }))
vi.mock("@/app/providers", () => ({
  useConfig: () => ({ ...DEFAULT_CONFIG, appName: "Driftnote", features: { ...DEFAULT_CONFIG.features, email: config.email } }),
}))
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/api")>()),
  vote,
  getRequest: async () => ({ id: "r1", voted: false }),
}))

// The server, as far as these flows see it.
let verified = false
let sent: string[] = []
let failWith: number | null = null
let notify: Record<string, boolean> = {}
let patches: unknown[] = []

beforeEach(() => {
  config.email = true
  verified = false
  sent = []
  failWith = null
  notify = {}
  patches = []
  vi.mocked(toast).mockClear()
  vote.mockReset().mockResolvedValue({ voted: true, votes: 1 })
  pb.authStore.clear()
  let current = person()
  vi.spyOn(pb, "send").mockImplementation(async (path: string, options: { body?: unknown }) => {
    if (failWith !== null) throw new ClientResponseError({ status: failWith })
    const body = (typeof options.body === "string" ? JSON.parse(options.body) : options.body) as { email?: string; identity?: string }
    if (path.endsWith("/users/records")) {
      current = person({ email: body.email })
      return current
    }
    if (path.includes("/users/records/")) {
      patches.push(body)
      notify = { ...notify, ...(body as { emails?: Record<string, boolean> }).emails }
      return { ...current, verified, notify }
    }
    if (path.endsWith("/auth-with-password")) current = person({ email: body.identity })
    if (path.endsWith("/auth-with-password") || path.endsWith("/auth-refresh")) return { token: fakeToken(), record: { ...current, verified, notify } }
    if (path.endsWith("/request-verification")) sent.push(`verify ${body.email}`)
    if (path.endsWith("/request-password-reset")) sent.push(`reset ${body.email}`)
    return true
  })
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

const wrap = (ui: React.ReactNode) => <QueryClientProvider client={new QueryClient()}>{ui}</QueryClientProvider>

function Sticker() {
  const onVote = useVote()
  return <button onClick={() => onVote("r1")}>Vote</button>
}

let n = 0
async function signUp() {
  const email = `p${++n}@example.com` // the resend cooldown is kept per person
  await userEvent.type(await screen.findByLabelText("Email"), email)
  await userEvent.type(screen.getByLabelText("Password"), "correcthorse")
  await userEvent.click(screen.getByRole("button", { name: "Create account" }))
  return email
}

const board = () => render(wrap(<AuthGateProvider><Sticker /></AuthGateProvider>))

describe("signing up from a sticker", () => {
  it("votes at once and shows the inbox step, which can just be closed", async () => {
    board()
    await userEvent.click(screen.getByRole("button", { name: "Vote" }))
    const email = await signUp()
    const heading = await screen.findByRole("heading", { name: "Check your inbox" })
    expect(screen.getByRole("dialog", { name: "Check your inbox" })).toBeInTheDocument()
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.getByText(email)).toBeInTheDocument()
    await waitFor(() => expect(vote).toHaveBeenCalledWith(expect.anything(), "r1"))
    await userEvent.keyboard("{Escape}")
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    expect(vote).toHaveBeenCalledTimes(1)
  })

  it("has no inbox step and no forgot link when email is off", async () => {
    config.email = false
    board()
    await userEvent.click(screen.getByRole("button", { name: "Vote" }))
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    expect(screen.queryByText("Forgot your password?")).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Create an account" }))
    await signUp()
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    expect(screen.queryByText("Check your inbox")).toBeNull()
  })

  it("notices when the address is confirmed on another device", async () => {
    board()
    await userEvent.click(screen.getByRole("button", { name: "Vote" }))
    await signUp()
    await screen.findByRole("heading", { name: "Check your inbox" })
    // The first email has just gone, so sending another waits.
    expect(screen.getByRole("button", { name: /Resend the email \(\d+ s\)/ })).toHaveAttribute("aria-disabled", "true")
    verified = true
    act(() => void window.dispatchEvent(new Event("focus")))
    expect(await screen.findByText("Your email is confirmed.")).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: "Continue" }))
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  })
})

describe("closing the inbox step", () => {
  it("gives the focus back to what opened it", async () => {
    board()
    await userEvent.click(screen.getByRole("button", { name: "Vote" }))
    await signUp()
    await userEvent.click(await screen.findByRole("button", { name: "Skip for now" }))
    await waitFor(() => expect(screen.getByRole("button", { name: "Vote" })).toHaveFocus())
  })

  it("moves the focus to the account menu when Sign in opened it and is gone", async () => {
    render(wrap(<AuthGateProvider><AccountMenu /></AuthGateProvider>))
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    await signUp()
    await screen.findByRole("heading", { name: "Check your inbox" })
    verified = true
    act(() => void window.dispatchEvent(new Event("focus")))
    await userEvent.click(await screen.findByRole("button", { name: "Continue" }))
    await waitFor(() => expect(screen.getByRole("button", { name: /your account/ })).toHaveFocus())
  })
})

describe("Suggest something", () => {
  const seen: string[] = []
  const dialog = (open: boolean) => wrap(<SuggestDialog open={open} onOpenChange={() => {}} boards={[{ id: "b1", name: "Features" }]} />)

  it("shows the inbox step before the form, never the form first, and only once", async () => {
    const watch = new MutationObserver(() => {
      if (screen.queryByLabelText("Title")) seen.push("form")
      if (screen.queryByText("Check your inbox")) seen.push("inbox")
    })
    watch.observe(document.body, { childList: true, subtree: true })
    const view = render(dialog(true))
    await signUp()
    await screen.findByRole("heading", { name: "Check your inbox" })
    await userEvent.click(screen.getByRole("button", { name: "Skip for now" }))
    expect(await screen.findByLabelText("Title")).toHaveFocus()
    watch.disconnect()
    expect(seen[0]).toBe("inbox")

    view.rerender(dialog(false))
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    view.rerender(dialog(true))
    expect(await screen.findByLabelText("Title")).toBeInTheDocument()
    expect(screen.queryByText("Check your inbox")).toBeNull()
  })

  it("forgets the inbox step when the dialog is closed on it", async () => {
    const view = render(dialog(true))
    await signUp()
    await screen.findByRole("heading", { name: "Check your inbox" })
    view.rerender(dialog(false))
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    view.rerender(dialog(true))
    expect(await screen.findByLabelText("Title")).toBeInTheDocument()
  })

  it("goes straight to the form after signing in", async () => {
    render(dialog(true))
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    await userEvent.type(screen.getByLabelText("Email"), "mara@example.com")
    await userEvent.type(screen.getByLabelText("Password"), "correcthorse")
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    expect(await screen.findByLabelText("Title")).toBeInTheDocument()
  })
})

describe("Forgot your password?", () => {
  it("keeps the typed email, answers the same for everyone and goes back", async () => {
    board()
    await userEvent.click(screen.getByRole("button", { name: "Vote" }))
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }))
    await userEvent.type(screen.getByLabelText("Email"), "forgot@example.com")
    await userEvent.click(screen.getByRole("button", { name: "Forgot your password?" }))
    await waitFor(() => expect(screen.getByRole("heading", { name: "Forgot your password?" })).toHaveFocus())
    expect(screen.getByLabelText("Email")).toHaveValue("forgot@example.com")

    failWith = 429
    await userEvent.click(screen.getByRole("button", { name: "Send the link" }))
    expect(await screen.findByRole("alert")).toHaveTextContent("Slow down a little.")
    failWith = null
    await userEvent.click(screen.getByRole("button", { name: "Send the link" }))
    expect(await screen.findByText("If there's an account for forgot@example.com, a link is on its way. It works for 30 minutes.")).toBeInTheDocument()
    expect(sent).toEqual(["reset forgot@example.com"])
    expect(screen.getByRole("button", { name: /Send the link \(\d+ s\)/ })).toHaveAttribute("aria-disabled", "true")

    await userEvent.click(screen.getByRole("button", { name: "Back to sign in" }))
    expect(screen.getByRole("heading", { name: "Welcome back" })).toHaveFocus()
    expect(screen.getByLabelText("Email")).toHaveValue("forgot@example.com")
  })
})

describe("Your profile", () => {
  const profile = () => render(wrap(<ProfileDialog open onOpenChange={() => {}} />))

  it("offers to send the email while the address isn't confirmed", async () => {
    signIn({ email: "old@example.com" })
    await pb.collection("users").authWithPassword("old@example.com", "x") // the fake server's current person
    profile()
    await userEvent.click(await screen.findByRole("button", { name: "Send the email" }))
    expect(await screen.findByText("On its way to old@example.com")).toBeInTheDocument()
    expect(sent).toEqual(["verify old@example.com"])
  })

  it("offers it too when two refreshes overlap, as in development", async () => {
    signIn({ email: "twice@example.com" })
    await pb.collection("users").authWithPassword("twice@example.com", "x")
    // Every answer carries a new token, as the real server's do a second apart.
    const real = vi.mocked(pb.send).getMockImplementation()!
    let answers = 0
    vi.mocked(pb.send).mockImplementation(async (path, options) =>
      path.endsWith("/auth-refresh") ? { ...((await real(path, options)) as object), token: fakeToken({ n: ++answers }) } : real(path, options)
    )
    render(<StrictMode>{wrap(<ProfileDialog open onOpenChange={() => {}} />)}</StrictMode>)
    expect(await screen.findByRole("button", { name: "Send the email" })).toBeInTheDocument()
    expect(answers).toBe(2)
  })

  it("has no row once a fresh record says it's confirmed, or when email is off", async () => {
    signIn()
    verified = true
    const view = profile()
    await waitFor(() => expect(pb.authStore.record?.verified).toBe(true))
    expect(screen.queryByText(/isn't confirmed yet/)).toBeNull()
    view.unmount()

    config.email = false
    verified = false
    signIn()
    profile()
    await screen.findByRole("dialog")
    expect(screen.queryByRole("button", { name: "Send the email" })).toBeNull()
    expect(screen.queryByRole("switch")).toBeNull()
  })

  it("shows what was switched off elsewhere, and saves each switch by itself", async () => {
    signIn()
    verified = true
    notify = { replies: false } // from an emailed link on another device
    profile()
    const toggle = (name: string) => screen.getByRole("switch", { name })
    await waitFor(() => expect(toggle("Replies from the team")).not.toBeChecked())
    expect(toggle("It shipped")).toBeChecked()
    expect(toggle("It shipped")).toHaveAccessibleDescription("When something you suggested or voted for is done.")
    expect(toggle("Changelog")).not.toHaveAccessibleDescription()
    expect(toggle("Replies from the team")).not.toHaveAccessibleDescription()
    expect(toggle("Changelog")).toBeChecked()

    await userEvent.type(screen.getByLabelText("Name"), " B")
    await userEvent.click(toggle("Changelog"))
    expect(toggle("Changelog")).not.toBeChecked()
    await waitFor(() => expect(patches).toEqual([{ emails: { changelog: false } }]))
    expect(screen.getByLabelText("Name")).toHaveValue("Mara B")
    // Said inside the dialog, not in a toast: on a phone a toast covers the switches.
    expect(await screen.findByText("Saved")).toBeInTheDocument()
    expect(toast).not.toHaveBeenCalled()

    await waitFor(() => expect(toggle("It shipped")).toHaveAttribute("aria-busy", "false"))
    failWith = 500
    await userEvent.click(toggle("It shipped"))
    await waitFor(() => expect(toggle("It shipped")).toBeChecked())
    expect(toast).toHaveBeenLastCalledWith("Something went wrong on our end. Try again in a moment.")
    expect(screen.queryByText("Saved")).toBeNull()

    failWith = null
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(patches).toHaveLength(2))
    expect(patches[1]).toEqual({ name: "Mara B" })
  })

  it("can't flip a switch again while it saves", async () => {
    signIn()
    profile()
    const real = vi.mocked(pb.send).getMockImplementation()!
    let finish = () => {}
    vi.mocked(pb.send).mockImplementation(async (path, options) => {
      if (path.includes("/users/records/")) await new Promise<void>((r) => (finish = r))
      return real(path, options)
    })
    const s = screen.getByRole("switch", { name: "Changelog" })
    await userEvent.click(s)
    await userEvent.click(s)
    expect(s).not.toBeChecked()
    finish()
    await waitFor(() => expect(patches).toEqual([{ emails: { changelog: false } }]))
  })

  it("says the emails wait for the address to be confirmed", async () => {
    signIn()
    profile()
    expect(await screen.findByText(/isn't confirmed yet\. You'll get these once it is\./)).toBeInTheDocument()
  })
})
