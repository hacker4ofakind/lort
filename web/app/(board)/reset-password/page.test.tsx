import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { ClientResponseError } from "pocketbase"
import { beforeEach, describe, expect, it, vi } from "vitest"
import ResetPasswordPage from "@/app/(board)/reset-password/page"
import { DEFAULT_CONFIG } from "@/lib/config"
import { fakeToken } from "@/test/session"

const confirmPasswordReset = vi.fn()
const { features } = vi.hoisted(() => ({ features: { email: true } }))
const { authStore, send } = vi.hoisted(() => ({ authStore: { token: "", record: null as null | { id: string }, clear: vi.fn() }, send: vi.fn() }))
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams({ token: fakeToken({ id: "u1", email: "mara@example.com", exp: 1 }) }) }))
vi.mock("@/app/providers", () => ({ useConfig: () => ({ ...DEFAULT_CONFIG, features: { ...DEFAULT_CONFIG.features, ...features } }) }))
vi.mock("@/lib/pocketbase", () => ({ pb: { authStore, send, collection: () => ({ confirmPasswordReset }) } }))

beforeEach(() => {
  features.email = true
  authStore.token = ""
  authStore.record = null
  authStore.clear.mockReset()
  send.mockReset()
})

async function submit() {
  render(<ResetPasswordPage />)
  await userEvent.type(screen.getByLabelText("New password"), "correct horse")
  await userEvent.type(screen.getByLabelText("Type it again"), "correct horse")
  await userEvent.click(screen.getByRole("button", { name: "Save password" }))
}
async function submitRefusedWith(response: object, status = 400) {
  confirmPasswordReset.mockRejectedValueOnce(new ClientResponseError({ status, response }))
  await submit()
}
/**
 * Signs in as `id`, resets u1's password, and says whether that session was dropped. The server
 * accepts only the token "new".
 */
async function resetSignedInAs(id: string, during = () => {}) {
  authStore.token = "old"
  authStore.record = { id }
  confirmPasswordReset.mockImplementationOnce(async () => during())
  send.mockImplementation(async () => {
    if (authStore.token !== "new") throw new ClientResponseError({ status: 401 })
  })
  await submit()
  await screen.findByRole("heading", { name: "You're all set" })
  return authStore.clear.mock.calls.length > 0
}
const tokenRefused = { data: { token: { code: "validation_invalid_token", message: "Invalid or expired token." } } }

describe("ResetPasswordPage", () => {
  it("signs out the session the new password ended", async () => {
    expect(await resetSignedInAs("u1")).toBe(true)
  })

  it("leaves someone else signed in", async () => {
    expect(await resetSignedInAs("u2")).toBe(false)
  })

  it("signs out a session that was only refreshed while the password was saving", async () => {
    expect(await resetSignedInAs("u1", () => void (authStore.token = "refreshed"))).toBe(true)
  })

  it("leaves a sign-in made while the password was saving", async () => {
    expect(await resetSignedInAs("u1", () => void (authStore.token = "new"))).toBe(false)
  })

  it("asks for a retry, not a new link, when the password can't be saved", async () => {
    await submitRefusedWith({ message: "Failed to set new password.", data: {} })
    expect(await screen.findByText("We couldn't save your new password. Please try again.")).toBeInTheDocument()
    expect(screen.queryByText(/expired/i)).toBeNull()
  })

  it("keeps the form when the server is down", async () => {
    await submitRefusedWith({}, 503)
    expect(await screen.findByRole("alert")).toHaveTextContent("briefly unavailable")
    expect(screen.getByLabelText("New password")).toHaveValue("correct horse")
  })

  it("offers a new link, for the same address, when the token is refused", async () => {
    await submitRefusedWith(tokenRefused)
    expect(await screen.findByRole("heading", { name: "This link has expired" })).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: "Send a new link" }))
    expect(await screen.findByLabelText("Email")).toHaveValue("mara@example.com")
  })

  it("points to the team when email is off", async () => {
    features.email = false
    await submitRefusedWith(tokenRefused)
    expect(await screen.findByText("Ask the team for a new one.")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Send a new link" })).toBeNull()
  })
})
