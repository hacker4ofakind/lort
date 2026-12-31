import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { ClientResponseError } from "pocketbase"
import { beforeEach, describe, expect, it, vi } from "vitest"
import ResetPasswordPage from "@/app/(board)/reset-password/page"
import { DEFAULT_CONFIG } from "@/lib/config"
import { fakeToken } from "@/test/session"

const confirmPasswordReset = vi.fn()
const { features } = vi.hoisted(() => ({ features: { email: true } }))
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams({ token: fakeToken({ email: "mara@example.com", exp: 1 }) }) }))
vi.mock("@/app/providers", () => ({ useConfig: () => ({ ...DEFAULT_CONFIG, features: { ...DEFAULT_CONFIG.features, ...features } }) }))
vi.mock("@/lib/pocketbase", () => ({ pb: { collection: () => ({ confirmPasswordReset }) } }))

beforeEach(() => void (features.email = true))

async function submitRefusedWith(response: object, status = 400) {
  confirmPasswordReset.mockRejectedValueOnce(new ClientResponseError({ status, response }))
  render(<ResetPasswordPage />)
  await userEvent.type(screen.getByLabelText("New password"), "correct horse")
  await userEvent.type(screen.getByLabelText("Type it again"), "correct horse")
  await userEvent.click(screen.getByRole("button", { name: "Save password" }))
}
const tokenRefused = { data: { token: { code: "validation_invalid_token", message: "Invalid or expired token." } } }

describe("ResetPasswordPage", () => {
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
