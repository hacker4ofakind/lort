import { ClientResponseError } from "pocketbase"

// Turns anything that can go wrong into a sentence for the person who hit it. Everything the UI
// shows about a failure goes through errorMessage: a server's stock wording ("Failed to
// authenticate.", "The request requires valid record authorization token."), a browser's
// ("Failed to fetch") and a stack trace's never reach the screen.

const FALLBACK = "Something went wrong. Please try again."

const MESSAGES = {
  offline: "You're offline. Reconnect, then try again.",
  network: "Couldn't reach the board. Check your connection and try again.",
  rateLimit: "Slow down a little. Try again in a minute.",
  server: "Something went wrong on our end. Try again in a moment.",
  unavailable: "The board is briefly unavailable. Try again in a moment.",
  timeout: "The board took too long to answer. Try again.",
  signedOut: "You've been signed out. Sign in again, then try once more.",
  forbidden: "You don't have permission to do that.",
  notFound: "We couldn't find that. It may have been deleted. Refresh the page and try again.",
  conflict: "Someone else changed this at the same time. Refresh the page and try again.",
  tooBig: "That's too big to send. Try something smaller.",
  fileType: "That file type isn't supported.",
  expiredLink: "That link has expired. Ask for a new one.",
}

/** A failure whose message Lort wrote for the person. Any other Error's message stays hidden. */
export class UserError extends Error {
  constructor(message: string) {
    super(message)
    this.name = "UserError"
  }
}

/**
 * Sentences PocketBase and the proxies in front of it use for every failure of a kind. They say
 * nothing the person can act on, so the caller's fallback or the status's own message replaces them.
 */
const STOCK = [
  /^something went wrong/i,
  /^failed to \w+/i, // authenticate, create/update/delete record, load the requested resource…
  /^an error occurred while/i,
  /^the request requires valid/i,
  /^the authorized (record|model)/i,
  /^only (superusers|admins|authenticated)/i,
  /^you are not allowed/i,
  /^the requested resource/i,
  /^missing or invalid/i,
  /^invalid (request|collection|filter|sort|expand|fields|view)/i,
  /^too many requests/i,
  /^the request was aborted/i,
  /^(bad request|unauthorized|forbidden|not found|conflict|bad gateway|service unavailable|gateway time-?out|internal server error|request entity too large|payload too large)\W*$/i,
]

/** Wording from code, not from a person: queries, paths, stack frames, markup, JSON. */
const TECHNICAL =
  /\b(sql|sqlite|database|constraint|panic|stack ?trace|exception|undefined|nil|null|runtime error|errno|econn\w*|enotfound|etimedout|typeerror|syntaxerror|referenceerror|rangeerror|json|unexpected token|raw error|no such (table|column))\b|0x[0-9a-f]{4,}|[{}<>]|\bat \S+:\d+/i

/** A file path or an operating system's complaint. */
const SYSTEM = /(^|[\s"'(])([a-z]:\\|\/[\w.-]+\/)|permission denied|no space left|no such file/i

/** A server's message is usable when a person could read it and act on it. */
function usable(message: unknown): message is string {
  if (typeof message !== "string") return false
  const m = message.trim()
  return m.length > 0 && m.length <= 200 && !STOCK.some((re) => re.test(m)) && !TECHNICAL.test(m) && !SYSTEM.test(m)
}

const offline = () => typeof navigator !== "undefined" && navigator.onLine === false
const lostConnection = () => (offline() ? MESSAGES.offline : MESSAGES.network)

/** What a browser throws when a request never got an answer. Chrome, Firefox and Safari word it differently. */
const FETCH_FAILURE = /failed to fetch|load failed|networkerror|network request failed|fetch failed/i

/** The field names PocketBase reports, as a person would say them after "the". */
const LABELS: Record<string, string> = {
  email: "email address",
  password: "password",
  passwordConfirm: "password confirmation",
  name: "name",
  title: "title",
  body: "text",
  slug: "address",
  board: "board",
  tags: "tags",
  labels: "labels",
  cover: "cover image",
  images: "images",
  avatar: "profile picture",
  token: "link",
}

const text = (value: unknown) => (typeof value === "string" ? value : "")
const the = (field: string) => (LABELS[field] ? `the ${LABELS[field]}` : "this field")
const count = (n: number) => n.toLocaleString("en-US")

function size(bytes: number) {
  const mb = bytes / 1_048_576
  return mb >= 1 ? `${+mb.toFixed(1)} MB` : `${Math.max(1, Math.round(bytes / 1024))} KB`
}

/**
 * One refused field, as a sentence. PocketBase names the rule with a code and words it in a
 * validator's voice ("Value must be unique."); a message Lort wrote itself (the post address) is
 * kept as it is. Anything unrecognised and unreadable becomes "Check the title and try again."
 */
export function fieldMessage(field: string, problem: { code?: unknown; message?: unknown } | undefined): string {
  const code = text(problem?.code)
  const message = text(problem?.message)
  const is = (...codes: string[]) => codes.includes(code)
  const nums = (message.match(/\d+/g) ?? []).map(Number)

  if (is("validation_required") || /^(cannot be blank|missing required value)/i.test(message)) return `Fill in ${the(field)}.`
  if (is("validation_is_email", "validation_invalid_email") || /valid email/i.test(message)) {
    return "Enter an email address like name@example.com."
  }
  if (is("validation_not_unique") || /must be unique|already (exists|in use|taken)/i.test(message)) {
    if (field === "email") return "There's already an account with that email address. Try signing in instead."
    return `That ${LABELS[field] ?? "value"} is already taken.`
  }
  if (is("validation_values_mismatch") || /values? (don'?t|do not) match/i.test(message)) {
    return field.startsWith("password") ? "The two passwords don't match." : "Those two don't match."
  }
  if ((is("validation_length_out_of_range") || /length must be between/i.test(message)) && nums.length >= 2) {
    return `Use ${count(nums[0])} to ${count(nums[1])} characters for ${the(field)}.`
  }
  if ((is("validation_min_text_constraint", "validation_length_too_short") || /at least \d+ char|no less than \d+ char/i.test(message)) && nums.length) {
    return `Use at least ${count(nums[0])} characters for ${the(field)}.`
  }
  if ((is("validation_max_text_constraint", "validation_length_too_long") || /no more than \d+ char|at most \d+ char/i.test(message)) && nums.length) {
    return `Keep ${the(field)} to ${count(nums[0])} characters or fewer.`
  }
  if (is("validation_file_size_limit") || /file size/i.test(message)) {
    return nums.length ? `That file is too big. The limit is ${size(nums[0])}.` : "That file is too big."
  }
  if (is("validation_invalid_mime_type") || /mime type/i.test(message)) return MESSAGES.fileType
  if (field === "token" || is("validation_invalid_token") || /invalid or expired token/i.test(message)) return MESSAGES.expiredLink
  if (is("validation_invalid_format", "validation_match_invalid", "validation_is_url", "validation_invalid_url") || /invalid (value )?format|valid url/i.test(message)) {
    return `That ${LABELS[field] ?? "value"} doesn't look right.`
  }
  return usable(message) ? message : `Check ${the(field)} and try again.`
}

/** The first refused field in a PocketBase answer ({ data: { title: { code, message } } }), as a sentence. */
function refusedField(err: ClientResponseError): string | undefined {
  const data = err.response?.data
  if (!data || typeof data !== "object") return undefined
  for (const [field, problem] of Object.entries(data as Record<string, unknown>)) {
    // Entries with neither a code nor a message say nothing; a later one might.
    const { code, message } = (problem ?? {}) as { code?: unknown; message?: unknown }
    if (text(code) || text(message)) return fieldMessage(field, { code, message })
  }
  return undefined
}

function fromResponse(err: ClientResponseError, fallback: string): string {
  const { status } = err
  if (err.isAbort) return fallback
  if (status === 0) return lostConnection()
  // These don't depend on what was being attempted, so a caller's wording must not replace them.
  if (status === 429) return MESSAGES.rateLimit
  if (status === 502 || status === 503) return MESSAGES.unavailable
  if (status === 504) return MESSAGES.timeout
  if (status >= 500) return MESSAGES.server

  const field = refusedField(err)
  if (field) return field
  const own = err.response?.message
  if (usable(own)) return own

  if (status === 401) return MESSAGES.signedOut
  if (status === 403) return MESSAGES.forbidden
  if (status === 404) return MESSAGES.notFound
  if (status === 408) return MESSAGES.timeout
  if (status === 409 || status === 412) return MESSAGES.conflict
  if (status === 413) return MESSAGES.tooBig
  if (status === 415) return MESSAGES.fileType
  // A 400 or 422 with nothing to say: only the caller knows what was being attempted.
  return fallback
}

/**
 * A friendly, sentence-case message for any error from PocketBase, the network or Lort. fallback
 * is what to say when the server refused with nothing readable (a wrong sign-in, say).
 */
export function errorMessage(err: unknown, fallback = FALLBACK): string {
  if (err instanceof UserError) return err.message
  if (err instanceof ClientResponseError) return fromResponse(err, fallback)
  if (err instanceof Error && FETCH_FAILURE.test(err.message) && (err instanceof TypeError || err.name === "NetworkError")) {
    return lostConnection()
  }
  return fallback
}

/** True for a request the client gave up on (navigation, unmount), which is not a failure. */
export function isAbort(err: unknown): boolean {
  return err instanceof ClientResponseError && err.isAbort
}

/** True when the server says the session is no longer valid. */
export function isAuthError(err: unknown): boolean {
  return err instanceof ClientResponseError && (err.status === 401 || err.status === 403)
}

/** True when the server says the thing isn't there (the public roadmap switched off, a deleted request). */
export function isNotFound(err: unknown): boolean {
  return err instanceof ClientResponseError && err.status === 404
}
