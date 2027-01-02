# Lort

A free, open-source feedback board for small apps, which you host yourself. Think of it as free UserJot: people suggest ideas and stick a dot on the ones they want, and you build what gets the most dots.

## Where it runs

Lort runs on any server or Docker host with a persistent volume: a VPS (Hetzner, DigitalOcean and the like), Railway or Fly. **Vercel and Netlify are not supported**, because Lort is one long-running container with its own database.

You need:

- Docker and git.
- At least 1 GB of RAM. Building the image needs about 2.5 GB of RAM and swap together, and setup tells you how to add swap if you're short.
- A subdomain you can point at the server, like `feedback.yoursite.com`.

## Quick start

1. At your DNS provider, add an A record for `feedback.yoursite.com` pointing at your server's address.
2. On the server:

   ```bash
   git clone https://github.com/hacker4ofakind/lort.git
   cd lort
   ./setup.sh
   ```

   On Windows, run `./setup.ps1` in PowerShell 7.4 or later.

3. Setup checks your machine and builds the image (a few minutes the first time). Then it asks for your board's address, checking its DNS record, whether to send emails, and an email and password for your admin account. Your settings go into `.env` in this folder; the admin password doesn't.
4. Run the `docker run` line setup prints at the end. Then open your board, and sign in to `/dashboard` with your admin account.

That's it. Setup picks how Lort meets the internet:

- **Ports 80 and 443 free:** Lort gets its own HTTPS certificate from Let's Encrypt.
- **Ports taken (you already run nginx or Caddy):** Lort listens on `127.0.0.1:4052`. Setup prints a ready-to-paste nginx block, a Caddy block, and a one-line prompt you can hand to your coding agent.

Running setup again offers each saved answer, so you can change one thing and keep the rest. If Lort is already running, or a stopped `lort` container is still around, setup tells you to remove it before running the new line. Your data stays in the `lort_data` volume.

### Email (optional)

With email on, people can confirm their address and reset a forgotten password, and admin invites arrive by email. People who confirmed their address also hear when an idea they suggested or voted for ships, when you publish a changelog post and when your team replies. They can switch off any of these in Your profile, or with one click from the email. Without email, all of that stays hidden and the board works the same.

Setup asks "Send emails?" and walks you through [Resend](https://resend.com), which is free for small boards: add your domain, add its DNS records, and paste an API key. To use any other mail server, type `smtp` instead of a key and enter its host, port, username, password and sender. You can also set it up, change it or turn it off later in Settings → Email.

News and changelog emails end with your name (or your business's) and a postal address, because anti-spam laws such as CAN-SPAM require one. Setup and Settings → Email ask for it, and those emails wait until you've added it. Gmail and Yahoo also expect your domain to have SPF, DKIM and DMARC records. Your email provider gives you the first two; for DMARC, add a TXT record named `_dmarc` with the value `v=DMARC1; p=none`.

The answers go into `.env` (`LORT_EMAIL_FROM` with `LORT_RESEND_KEY`, or with `LORT_SMTP_HOST`, `LORT_SMTP_PORT`, `LORT_SMTP_USERNAME` and `LORT_SMTP_PASSWORD`, plus `LORT_POSTAL_ADDRESS`). They only turn email on the first time: once it has been set up or turned off in Settings, Settings wins.

Lort encrypts the connection whenever the server offers it, and refuses a public mail server that doesn't. When your provider's daily limit is reached, emails wait and go out once it resets. From then on Lort keeps the last 10 emails of each day for password resets and sign-ups, so a changelog to a long list can't use them all up. It forgets the limit after a week, or when you save the email settings. News that can't go out within 14 days is dropped, and Settings → Email says how much.

### Keep `.env` safe

`.env` holds `LORT_ENCRYPTION_KEY`, the key to your board's settings. Keep a copy somewhere safe. Without it, a new key can't read your existing data. Setup refuses to make a new key for a board that already has data, and tells you where the old key might still be (a copy of `.env`, `.env.previous` next to it, or `docker inspect lort`).

Setup keeps `.env` readable by you alone and never empties it. It saves the previous version as `.env.previous` whenever it writes.

## Forgot the admin password?

On the server, in the `lort` folder:

```bash
./setup.sh --reset-admin
```

It asks for the admin's email and a new password. The password is never shown, saved in a file or passed on the command line, and every old dashboard session is signed out.

## Try it on your own computer

Run `./setup.sh` and type `localhost` as the address. Lort will run at http://localhost:4052, with no DNS or HTTPS needed.

## Development

The Go server is in `server/` and the Next.js app in `web/` (pnpm only). You need Go, Node and pnpm; you don't need Docker.

### Run it by hand

Run the two servers side by side, without a Docker build. Go serves the board on port 4052 and proxies every page to Next on port 3000, so always browse http://localhost:4052, not :3000.

In one terminal, start Next with hot reload:

```bash
cd web
pnpm install
pnpm dev
```

In a second terminal, start the Go server. `LORT_ADMIN_EMAIL` and `LORT_ADMIN_PASSWORD` create your admin account the first time it runs, so use any values you like.

```bash
cd server
LORT_ADMIN_EMAIL=admin@lort.test LORT_ADMIN_PASSWORD=correcthorse-dev go run .
```

In PowerShell:

```powershell
cd server
$env:LORT_ADMIN_EMAIL = "admin@lort.test"; $env:LORT_ADMIN_PASSWORD = "correcthorse-dev"; go run .
```

Open http://localhost:4052 for the board and http://localhost:4052/dashboard to sign in. Edits under `web/` show up straight away. Restart `go run .` after you change anything under `server/`.

The database lives in `server/pb_data` (git-ignored). To start again from nothing, stop the Go server and delete that folder. The admin variables only matter on a fresh database, and a dev run needs no `.env` or encryption key. Add `LORT_PB_ADMIN=1` to also open PocketBase's own admin at http://localhost:4052/_/.

### Tests

```bash
cd server && go test ./...
```

```bash
cd web && pnpm install && pnpm test
```

The Playwright suite starts its own servers from the source:

```bash
cd web && pnpm e2e
```

It needs ports 3000, 4052, 2525 and 2526. If another project is using 3000, set `LORT_E2E_WEB_PORT` to a free port. `node e2e/mail-sink.mjs` (in `web/`) is the mail server the suite uses. Run it by hand to try email locally: in Settings → Email pick Other SMTP with host `127.0.0.1` and port `2525`, then read the emails at http://127.0.0.1:2526/messages.

Or run it against a built image, the way CI does:

```bash
docker build -t lort .
bash test/container.sh lort
bash test/e2e-container.sh lort
cd web && LORT_E2E_CONTAINER=1 pnpm e2e
```

`test/container.sh` checks the image the way an owner runs it: the exact run line, a root-owned volume, bad settings, a wrong key, a graceful stop, a writable Next cache in a read-only app tree, and the setup wizard. `test/e2e-container.sh` starts the image on port 4052 for Playwright (`--stop` removes it). The setup scripts have their own tests: `bash test/wrapper.test.sh` and `Invoke-Pester test/wrapper.Tests.ps1`.

## Security notes

- Lort runs as an unprivileged user (uid 10001), with every Linux capability dropped except the few its start-up needs.
- Secrets never go into the image, command lines or logs. The admin password isn't stored in `.env` either.
- The Next.js server doesn't receive `LORT_ENCRYPTION_KEY`. That's hygiene, not isolation: it runs as the same user, so a compromised web server could still read the key from the Lort process or open the database. Anyone with Docker access can also see the key with `docker inspect lort`.
- Behind a reverse proxy, Lort trusts `X-Forwarded-For` only from loopback and private addresses, which is why the proxy run line binds `127.0.0.1`.

## Status

Lort is early. Phases 1 to 3 work today: the public board and request pages, accounts, the dashboard with triage and merging, the public roadmap (with a shipped list) and a drag-and-drop roadmap in the dashboard, the changelog (a Notion-style editor with scheduling in the dashboard, public posts with link previews), account emails (confirming an address, password resets and admin invites), news by email (shipped ideas, changelog posts and replies, each with an unsubscribe link), settings for branding, boards, tags, the roadmap, the team and email, and this setup. Next come webhooks and an MCP server, voice dictation, the embeddable widget and backups.

## Licence

GPL-3.0. See [LICENSE](LICENSE).
