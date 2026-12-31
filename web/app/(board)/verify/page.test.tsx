import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { ClientResponseError } from "pocketbase"
import { beforeEach, describe, expect, it, vi } from "vitest"
import VerifyPage from "@/app/(board)/verify/page"
import { DEFAULT_CONFIG } from "@/lib/config"
import { pb } from "@/lib/pocketbase"
import { signIn } from "@/test/session"

vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams("token=abc") }))
vi.mock("@/app/providers", () => ({ useConfig: () => ({ ...DEFAULT_CONFIG, features: { ...DEFAULT_CONFIG.features, email: true } }) }))

const send = vi.spyOn(pb, "send")
beforeEach(() => {
  pb.authStore.clear()
  send.mockReset()
})
const press = () => userEvent.click(screen.getByRole("button", { name: "Confirm my email" }))

describe("VerifyPage", () => {
  it("calls nothing until the button is pressed", async () => {
    send.mockResolvedValue(true)
    render(<VerifyPage />)
    expect(screen.getByRole("heading", { name: "Confirm your email" })).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 50))
    expect(send).not.toHaveBeenCalled()
    await press()
    await waitFor(() => expect(screen.getByRole("heading", { name: "Your email is confirmed" })).toHaveFocus())
    expect(send).toHaveBeenCalledTimes(1)
  })

  it.each([0, 429, 500])("keeps the button when the link wasn't refused (%i)", async (status) => {
    send.mockRejectedValue(new ClientResponseError({ status }))
    render(<VerifyPage />)
    await press()
    expect(await screen.findByRole("alert")).toBeInTheDocument()
    expect(screen.queryByText(/expired/)).toBeNull()
    expect(screen.getByRole("button", { name: "Confirm my email" })).toBeEnabled()
  })

  it("says an old link expired, with a way forward", async () => {
    send.mockRejectedValue(new ClientResponseError({ status: 400, response: { message: "raw server words" } }))
    const view = render(<VerifyPage />)
    await press()
    expect(await screen.findByRole("heading", { name: "This link has expired" })).toBeInTheDocument()
    expect(screen.getByText("Sign in, then send a new one from Your profile.")).toBeInTheDocument()
    expect(screen.queryByText(/raw server/)).toBeNull()
    view.unmount()

    signIn()
    render(<VerifyPage />)
    await press()
    expect(await screen.findByRole("button", { name: "Send a new one" })).toBeInTheDocument()
  })
})
