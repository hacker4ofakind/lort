import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { afterEach, describe, expect, it, vi } from "vitest"
import ErrorPage from "@/app/error"

afterEach(() => vi.restoreAllMocks())

describe("ErrorPage", () => {
  it("shows a sentence and a way to retry, never the error itself", async () => {
    const log = vi.spyOn(console, "error").mockImplementation(() => undefined)
    const retry = vi.fn()
    const error = Object.assign(new Error("Cannot read properties of undefined (reading 'items')"), { digest: "abc123" })
    render(<ErrorPage error={error} retry={retry} />)

    expect(screen.getByText("This page hit a problem")).toBeInTheDocument()
    expect(screen.queryByText(/Cannot read properties/)).toBeNull()
    expect(screen.queryByText(/abc123/)).toBeNull()
    // It still goes to the console for whoever runs the board.
    expect(log).toHaveBeenCalledWith(error)

    await userEvent.click(screen.getByRole("button", { name: "Try again" }))
    expect(retry).toHaveBeenCalledTimes(1)
  })
})
