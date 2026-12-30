import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { ClientResponseError } from "pocketbase"
import { describe, expect, it, vi } from "vitest"
import ResetPasswordPage from "@/app/(board)/reset-password/page"

const confirmPasswordReset = vi.fn()
vi.mock("next/navigation", () => ({ useSearchParams: () => new URLSearchParams("token=abc") }))
vi.mock("@/lib/pocketbase", () => ({ pb: { collection: () => ({ confirmPasswordReset }) } }))

async function submitRefusedWith(response: object) {
  confirmPasswordReset.mockRejectedValueOnce(new ClientResponseError({ status: 400, response }))
  render(<ResetPasswordPage />)
  await userEvent.type(screen.getByLabelText("New password"), "correct horse")
  await userEvent.type(screen.getByLabelText("Type it again"), "correct horse")
  await userEvent.click(screen.getByRole("button", { name: "Save password" }))
}

describe("ResetPasswordPage", () => {
  it("asks for a retry, not a new link, when the password can't be saved", async () => {
    await submitRefusedWith({ message: "Failed to set new password.", data: {} })
    expect(await screen.findByText("We couldn't save your new password. Please try again.")).toBeInTheDocument()
    expect(screen.queryByText(/expired/i)).toBeNull()
  })

  it("says the link expired when the token is refused", async () => {
    await submitRefusedWith({ data: { token: { code: "validation_invalid_token", message: "Invalid or expired token." } } })
    expect(await screen.findByText("That link has expired. Ask for a new one.")).toBeInTheDocument()
  })
})
