import { ClientResponseError } from "pocketbase"
import { afterEach, describe, expect, it, vi } from "vitest"
import { errorMessage, fieldMessage, isAbort, isAuthError, UserError } from "@/lib/errors"

const err = (status: number, response: object = {}, isAbort = false) =>
  new ClientResponseError({ status, response, isAbort })

/** The body PocketBase sends for a refused field: { code, message } per field name. */
const fields = (data: Record<string, { code?: string; message?: string }>, message = "An error occurred while submitting the form.") =>
  err(400, { status: 400, message, data })

afterEach(() => vi.restoreAllMocks())

describe("errorMessage: connection and server trouble", () => {
  it("says so when the connection is the problem", () => {
    const lost = "Couldn't reach the board. Check your connection and try again."
    expect(errorMessage(err(0))).toBe(lost)
    // The browser's own wording for a request that never got an answer, on each engine.
    for (const raw of ["Failed to fetch", "Load failed", "NetworkError when attempting to fetch resource."]) {
      expect(errorMessage(new TypeError(raw))).toBe(lost)
    }
  })

  it("says the device is offline when the browser knows it", () => {
    vi.spyOn(navigator, "onLine", "get").mockReturnValue(false)
    expect(errorMessage(err(0))).toBe("You're offline. Reconnect, then try again.")
    expect(errorMessage(new TypeError("Failed to fetch"))).toBe("You're offline. Reconnect, then try again.")
  })

  it("never shows a server's own words for a 5xx", () => {
    const boom = { message: "Something went wrong while processing your request." }
    expect(errorMessage(err(500, boom))).toBe("Something went wrong on our end. Try again in a moment.")
    expect(errorMessage(err(500, { message: "sql: database is locked" }))).toBe(
      "Something went wrong on our end. Try again in a moment."
    )
    // A proxy in front of Lort answering instead of it: no JSON body at all.
    expect(errorMessage(err(502))).toBe("The board is briefly unavailable. Try again in a moment.")
    expect(errorMessage(err(503))).toBe("The board is briefly unavailable. Try again in a moment.")
    expect(errorMessage(err(504))).toBe("The board took too long to answer. Try again.")
  })

  it("is friendly for rate limits", () => {
    expect(errorMessage(err(429, { message: "Too Many Requests." }))).toBe("Slow down a little. Try again in a minute.")
  })
})

describe("errorMessage: refused requests", () => {
  it("replaces PocketBase's stock sentences with plain ones", () => {
    expect(errorMessage(err(401, { message: "The request requires valid record authorization token." }))).toBe(
      "You've been signed out. Sign in again, then try once more."
    )
    expect(errorMessage(err(403, { message: "The authorized record is not allowed to perform this action." }))).toBe(
      "You don't have permission to do that."
    )
    expect(errorMessage(err(403, { message: "You are not allowed to perform this request." }))).toBe(
      "You don't have permission to do that."
    )
    expect(errorMessage(err(404, { message: "The requested resource wasn't found." }))).toBe(
      "We couldn't find that. It may have been deleted. Refresh the page and try again."
    )
    expect(errorMessage(err(409))).toBe("Someone else changed this at the same time. Refresh the page and try again.")
    expect(errorMessage(err(413))).toBe("That's too big to send. Try something smaller.")
    expect(errorMessage(err(415))).toBe("That file type isn't supported.")
  })

  it("uses the caller's wording when a 400 says nothing useful", () => {
    const login = "That email and password don't match a team account."
    expect(errorMessage(err(400, { message: "Failed to authenticate.", data: {} }), login)).toBe(login)
    expect(errorMessage(err(400, { message: "Failed to create record." }), "Try again.")).toBe("Try again.")
    expect(errorMessage(err(422), "Try again.")).toBe("Try again.")
    expect(errorMessage(err(400))).toBe("Something went wrong. Please try again.")
  })

  it("does not let a caller's 400 wording hide an outage or a rate limit", () => {
    const login = "That email and password don't match."
    expect(errorMessage(err(0), login)).toMatch(/Couldn't reach the board/)
    expect(errorMessage(err(500), login)).toMatch(/on our end/)
    expect(errorMessage(err(429), login)).toMatch(/Slow down/)
  })

  it("keeps messages Lort wrote for people", () => {
    expect(errorMessage(err(403, { message: "Your account can't vote on this board." }))).toBe(
      "Your account can't vote on this board."
    )
    expect(errorMessage(err(409, { message: "Someone moved that card meanwhile." }))).toBe("Someone moved that card meanwhile.")
    expect(errorMessage(err(404, { message: "That request is gone." }))).toBe("That request is gone.")
  })

  it("drops a message that reads like a stack trace or a query", () => {
    for (const message of [
      "sql: no rows in result set",
      "UNIQUE constraint failed: requests.id",
      "runtime error: invalid memory address or nil pointer dereference",
      "Invalid view query. Raw error: near \"FROM\": syntax error",
      "open /pb_data/data.db: permission denied errno 13",
      'Unexpected token < in JSON at position 0',
      "x".repeat(400),
    ]) {
      expect(errorMessage(err(400, { message }), "Try again.")).toBe("Try again.")
    }
  })
})

describe("errorMessage: refused fields", () => {
  it("names a missing value", () => {
    expect(errorMessage(fields({ title: { code: "validation_required", message: "Cannot be blank." } }))).toBe("Fill in the title.")
    expect(errorMessage(fields({ password: { code: "validation_required", message: "Missing required value." } }))).toBe(
      "Fill in the password."
    )
    expect(errorMessage(fields({ mystery: { code: "validation_required" } }))).toBe("Fill in this field.")
  })

  it("explains a bad or taken email", () => {
    expect(errorMessage(fields({ email: { code: "validation_is_email", message: "Must be a valid email address." } }))).toBe(
      "Enter an email address like name@example.com."
    )
    expect(errorMessage(fields({ email: { code: "validation_not_unique", message: "Value must be unique." } }))).toBe(
      "There's already an account with that email address. Try signing in instead."
    )
    expect(errorMessage(fields({ name: { code: "validation_not_unique", message: "Value must be unique." } }))).toBe(
      "That name is already taken."
    )
  })

  it("explains length limits with the numbers", () => {
    expect(errorMessage(fields({ password: { code: "validation_length_out_of_range", message: "The length must be between 8 and 72." } }))).toBe(
      "Use 8 to 72 characters for the password."
    )
    expect(errorMessage(fields({ password: { code: "validation_min_text_constraint", message: "Must be at least 8 character(s)." } }))).toBe(
      "Use at least 8 characters for the password."
    )
    expect(errorMessage(fields({ body: { code: "validation_max_text_constraint", message: "Must be no more than 100000 character(s)." } }))).toBe(
      "Keep the text to 100,000 characters or fewer."
    )
    // Same meaning without a code.
    expect(errorMessage(fields({ title: { message: "Must be no more than 200 character(s)." } }))).toBe(
      "Keep the title to 200 characters or fewer."
    )
  })

  it("explains mismatched passwords, bad links and bad files", () => {
    expect(errorMessage(fields({ passwordConfirm: { code: "validation_values_mismatch", message: "Values don't match." } }))).toBe(
      "The two passwords don't match."
    )
    expect(errorMessage(fields({ token: { code: "validation_invalid_token", message: "Invalid or expired token." } }))).toBe(
      "That link has expired. Ask for a new one."
    )
    expect(errorMessage(fields({ cover: { code: "validation_file_size_limit", message: "The maximum allowed file size is 5242880 bytes." } }))).toBe(
      "That file is too big. The limit is 5 MB."
    )
    expect(errorMessage(fields({ cover: { code: "validation_invalid_mime_type", message: 'The following mime types are allowed: image/png.' } }))).toBe(
      "That file type isn't supported."
    )
  })

  it("keeps a field message Lort wrote, and replaces a strange one", () => {
    expect(
      errorMessage(fields({ slug: { code: "validation_invalid_slug", message: "Another post already uses this address." } }))
    ).toBe("Another post already uses this address.")
    expect(fieldMessage("slug", { code: "validation_invalid_slug", message: "Another post already uses this address." })).toBe(
      "Another post already uses this address."
    )
    expect(fieldMessage("title", { code: "validation_weird", message: "pq: invalid input syntax {x}" })).toBe(
      "Check the title and try again."
    )
    expect(fieldMessage("title", {})).toBe("Check the title and try again.")
  })

  it("reports the first refused field", () => {
    expect(
      errorMessage(
        fields({
          email: { code: "validation_is_email", message: "Must be a valid email address." },
          password: { code: "validation_required", message: "Cannot be blank." },
        })
      )
    ).toBe("Enter an email address like name@example.com.")
  })
})

describe("errorMessage: things that aren't responses", () => {
  it("shows what Lort wrote for the person, and hides everything else", () => {
    expect(errorMessage(new UserError("Pick a board for your idea."))).toBe("Pick a board for your idea.")
    expect(errorMessage(new Error("Cannot read properties of undefined (reading 'id')"))).toBe(
      "Something went wrong. Please try again."
    )
    expect(errorMessage(new Error("Cannot read properties of undefined"), "Fallback.")).toBe("Fallback.")
    expect(errorMessage("weird", "Fallback.")).toBe("Fallback.")
    expect(errorMessage(undefined)).toBe("Something went wrong. Please try again.")
  })

  it("gives an abort the fallback rather than a scary message", () => {
    expect(errorMessage(err(0, {}, true), "Fallback.")).toBe("Fallback.")
  })
})

describe("error kinds", () => {
  it("tells aborts and auth failures apart from blips", () => {
    expect(isAbort(err(0, {}, true))).toBe(true)
    expect(isAbort(err(0))).toBe(false)
    expect(isAuthError(err(401))).toBe(true)
    expect(isAuthError(err(403))).toBe(true)
    expect(isAuthError(err(0, {}, true))).toBe(false)
    expect(isAuthError(err(500))).toBe(false)
  })
})

describe("odd server answers", () => {
  const answer = (response: object) => new ClientResponseError({ status: 400, response })

  it("never shows a file path or a system error", () => {
    for (const message of ["open /pb_data/data.db: permission denied", "write C:\\lort\\pb_data: no space left on device"]) {
      expect(errorMessage(answer({ message }), "Try again.")).toBe("Try again.")
    }
  })

  it("skips field entries that say nothing, and survives values that aren't text", () => {
    const data = { expand: {}, meta: { message: 42 }, title: { code: "validation_required" } }
    expect(errorMessage(answer({ data }))).toBe("Fill in the title.")
    expect(errorMessage(answer({ data: { meta: { message: { a: 1 } } } }), "Try again.")).toBe("Try again.")
  })
})
