// A mail server for tests and local development: it accepts every email and shows it over HTTP.
//   SMTP on :2525 (no sign-in, no TLS)
//   GET  http://127.0.0.1:2526/messages[?to=name@example.com]   what arrived, oldest first, with its headers
//   DELETE /messages                                            forget it all
//   POST /mode with ok, quota, mailbox or reject as the body    how to answer from now on
// Set LORT_E2E_CONTAINER=1 to let a container reach it through host.docker.internal.
import { createServer as createHttp } from "node:http"
import { createServer as createTcp } from "node:net"

const HOST = process.env.LORT_E2E_CONTAINER === "1" ? "0.0.0.0" : "127.0.0.1"
const MODES = ["ok", "quota", "mailbox", "reject"]
let mode = "ok"
let messages = []

/** The refusal for this step in the current mode, or undefined to accept. */
function refusal(step, to) {
  if (mode === "quota" && step === "data") return "450 You have exceeded your daily email sending quota."
  if (mode === "reject" && step === "data") return "554 Rejected by the test server."
  if (mode === "mailbox" && step === "rcpt" && to.startsWith("full")) return "452 4.2.2 Mailbox quota exceeded"
}

function unquote(s) {
  const bytes = s
    .replace(/=\r?\n/g, "")
    .replace(/=([0-9A-F]{2})/gi, (_, h) => String.fromCharCode(parseInt(h, 16)))
  return Buffer.from(bytes, "latin1").toString("utf8")
}

const decodeHeader = (s) => s.replace(/\?=\s+=\?/g, "?==?").replace(/=\?utf-8\?q\?(.*?)\?=/gi, (_, q) => unquote(q.replace(/_/g, " ")))

function split(raw) {
  const at = raw.indexOf("\r\n\r\n")
  const headers = {}
  for (const line of raw.slice(0, at).replace(/\r\n[ \t]+/g, " ").split("\r\n")) {
    const i = line.indexOf(":")
    if (i > 0) headers[line.slice(0, i).toLowerCase()] = line.slice(i + 1).trim()
  }
  return { headers, body: raw.slice(at + 4) }
}

function parse(raw, from, to) {
  const { headers, body } = split(raw)
  const boundary = /boundary="?([^";]+)"?/.exec(headers["content-type"] ?? "")?.[1]
  const message = { from, to, subject: decodeHeader(headers.subject ?? ""), sender: decodeHeader(headers.from ?? ""), headers, text: "", html: "" }
  for (const part of boundary ? body.split(`--${boundary}`).slice(1, -1) : []) {
    const p = split(part.replace(/^\r\n/, ""))
    message[p.headers["content-type"]?.startsWith("text/html") ? "html" : "text"] = unquote(p.body).trim()
  }
  message.links = message.text.match(/https?:\/\/\S+/g) ?? []
  return message
}

createTcp((socket) => {
  const say = (line) => socket.write(`${line}\r\n`)
  let buffer = ""
  let data = null // the lines of a message being received
  let from = ""
  let to = ""
  socket.setEncoding("latin1")
  socket.on("error", () => {})
  socket.on("data", (chunk) => {
    buffer += chunk
    for (let at; (at = buffer.indexOf("\r\n")) >= 0; ) {
      const line = buffer.slice(0, at)
      buffer = buffer.slice(at + 2)
      if (data) {
        if (line !== ".") {
          data.push(line.replace(/^\./, ""))
          continue
        }
        const refused = refusal("data", to)
        if (!refused) messages.push(parse(data.join("\r\n"), from, to))
        data = null
        say(refused ?? "250 Accepted")
        continue
      }
      const address = /<([^>]*)>/.exec(line)?.[1] ?? ""
      switch (line.split(" ")[0].toUpperCase()) {
        case "MAIL":
          from = address
          say("250 OK")
          break
        case "RCPT":
          to = address
          say(refusal("rcpt", to) ?? "250 OK")
          break
        case "DATA":
          data = []
          say("354 Go ahead")
          break
        case "QUIT":
          say("221 Bye")
          socket.end()
          break
        default:
          say("250 OK")
      }
    }
  })
  say("220 mail-sink")
}).listen(2525, HOST, () => console.log(`mail-sink: SMTP on ${HOST}:2525, messages at http://127.0.0.1:2526/messages`))

createHttp((req, res) => {
  const url = new URL(req.url, "http://127.0.0.1:2526")
  const answer = (status, body) => {
    res.writeHead(status, { "Content-Type": "application/json" })
    res.end(body === undefined ? undefined : JSON.stringify(body, null, 2))
  }
  if (url.pathname === "/messages" && req.method === "GET") {
    const to = url.searchParams.get("to")
    return answer(200, to ? messages.filter((m) => m.to === to) : messages)
  }
  if (url.pathname === "/messages" && req.method === "DELETE") {
    messages = []
    return answer(204)
  }
  if (url.pathname === "/mode" && req.method === "POST") {
    let body = ""
    req.on("data", (c) => (body += c))
    req.on("end", () => {
      if (!MODES.includes(body.trim())) return answer(400, { modes: MODES })
      mode = body.trim()
      answer(200, { mode })
    })
    return
  }
  answer(404, { try: ["GET /messages?to=", "DELETE /messages", "POST /mode"] })
}).listen(2526, "127.0.0.1")
