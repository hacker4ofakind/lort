import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { ClientResponseError } from "pocketbase"
import { beforeEach, describe, expect, it, vi } from "vitest"
import UnsubscribePage from "@/app/(board)/unsubscribe/page"
import { DEFAULT_CONFIG } from "@/lib/config"
import { pb } from "@/lib/pocketbase"
import { fakeToken, person, signIn } from "@/test/session"

const at = vi.hoisted(() => ({ query: "", email: true }))
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams(at.query) }))
vi.mock("@/app/providers", () => ({
  useConfig: () => ({ ...DEFAULT_CONFIG, appName: "Driftnote", features: { ...DEFAULT_CONFIG.features, email: at.email } }),
}))

const send = vi.spyOn(pb, "send")
beforeEach(() => {
  at.query = "token=abc&kind=changelog"
  at.email = true
  pb.authStore.clear()
  send.mockReset()
})
const press = (name: string) => userEvent.click(screen.getByRole("button", { name }))
const asked = (kind: string) => expect(send).toHaveBeenCalledWith("/api/lort/unsubscribe", { method: "POST", query: { token: "abc", kind } })

describe("UnsubscribePage", () => {
  it.each([
    ["shipped", "Stop emails about shipped ideas?", "emails about shipped ideas"],
    ["changelog", "Stop changelog emails?", "changelog emails"],
    ["replies", "Stop emails about replies?", "emails about replies"],
  ])("asks before it stops %s", async (kind, question, names) => {
    at.query = `token=abc&kind=${kind}`
    send.mockResolvedValue({})
    render(<UnsubscribePage />)
    expect(screen.getByRole("heading", { name: question })).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 50))
    expect(send).not.toHaveBeenCalled()
    await press("Stop these emails")
    await waitFor(() => expect(screen.getByRole("heading", { name: "You're unsubscribed" })).toHaveFocus())
    asked(kind)
    expect(send).toHaveBeenCalledTimes(1)
    expect(screen.getByText(`You won't get ${names} from the Driftnote feedback board any more.`)).toBeInTheDocument()
    expect(screen.getByText("Changed your mind? Turn them back on in Your profile.")).toBeInTheDocument()
    expect(screen.getByRole("link", { name: "Back to the board" })).toHaveAttribute("href", "/feedback")
  })

  it("stops all emails from either link", async () => {
    send.mockResolvedValue({})
    const view = render(<UnsubscribePage />)
    await press("Stop all emails")
    expect(await screen.findByText(/^You won't get any more emails from the Driftnote feedback board, except/)).toBeInTheDocument()
    asked("all")
    view.unmount()
    at.query = "token=abc&kind=all"
    render(<UnsubscribePage />)
    expect(screen.getByRole("heading", { name: "Stop all emails?" })).toBeInTheDocument()
    expect(screen.getAllByRole("button")).toHaveLength(1)
  })

  it("refreshes the saved person when someone is signed in here", async () => {
    signIn()
    send.mockImplementation(async (path: string) =>
      path.endsWith("/auth-refresh") ? { token: fakeToken(), record: person({ notify: { changelog: false } }) } : {}
    )
    render(<UnsubscribePage />)
    await press("Stop these emails")
    await waitFor(() => expect(pb.authStore.record?.notify).toEqual({ changelog: false }))
  })

  it.each([0, 429, 500])("keeps the buttons when the link wasn't refused (%i)", async (status) => {
    send.mockRejectedValue(new ClientResponseError({ status }))
    render(<UnsubscribePage />)
    await press("Stop these emails")
    expect(await screen.findByRole("alert")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Stop these emails" })).toBeEnabled()
    expect(screen.getByRole("button", { name: "Stop all emails" })).toBeEnabled()
  })

  it.each([400, 404])("says so when the link is bad (%i)", async (status) => {
    send.mockRejectedValue(new ClientResponseError({ status, response: { message: "raw server words" } }))
    render(<UnsubscribePage />)
    await press("Stop these emails")
    await waitFor(() => expect(screen.getByRole("heading", { name: "This link doesn't work" })).toHaveFocus())
    expect(screen.getByText("Sign in and choose your emails in Your profile.")).toBeInTheDocument()
    expect(screen.queryByText(/raw server/)).toBeNull()
  })

  it.each(["", "token=abc", "kind=changelog", "token=abc&kind=news", "token=abc&kind=toString"])("says so at once for ?%s", (query) => {
    at.query = query
    render(<UnsubscribePage />)
    expect(screen.getByRole("heading", { name: "This link doesn't work" })).toBeInTheDocument()
    expect(screen.queryByRole("button")).toBeNull()
    expect(send).not.toHaveBeenCalled()
  })

  it("still works with email off", async () => {
    at.email = false
    send.mockResolvedValue({})
    render(<UnsubscribePage />)
    await press("Stop these emails")
    expect(await screen.findByRole("heading", { name: "You're unsubscribed" })).toBeInTheDocument()
    expect(screen.queryByText(/Your profile/)).toBeNull()
  })
})
