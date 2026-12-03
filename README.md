<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/hero-dark.svg">
  <img src="docs/assets/hero-light.svg" alt="alpha-wa-engine: WhatsApp for AI agents. One Go binary with a built-in MCP server, REST API and ban guard." width="100%">
</picture>

[![CI](https://github.com/projectalphatech/alpha-wa-engine/actions/workflows/ci.yml/badge.svg)](https://github.com/projectalphatech/alpha-wa-engine/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/projectalphatech/alpha-wa-engine?include_prereleases&sort=semver)](https://github.com/projectalphatech/alpha-wa-engine/releases)
[![Go](https://img.shields.io/github/go-mod/go-version/projectalphatech/alpha-wa-engine)](go.mod)
[![Licence: MIT](https://img.shields.io/badge/licence-MIT-25d366)](LICENSE)
[![Stars](https://img.shields.io/github/stars/projectalphatech/alpha-wa-engine?style=flat)](https://github.com/projectalphatech/alpha-wa-engine/stargazers)

**Give your AI agent a WhatsApp number in one command.**<br>
A single Go binary that links to WhatsApp as a device and gives agents an MCP server, apps a REST API,<br>
and your number a ban guard so it stays alive.

[Quick start](#quick-start) · [Claude + MCP](#use-it-from-claude) · [Features](#features) · [Compare](#how-it-compares) · [API](docs/api.md) · [Config](docs/config.md) · [FAQ](#faq)

</div>

## Quick start

```sh
export TOKEN=$(openssl rand -hex 24) AUTH="Authorization: Bearer $TOKEN"
docker run -d -p 127.0.0.1:3100:3100 -v wa:/data -e ALPHA_WA_ADMIN_TOKEN=$TOKEN \
  ghcr.io/projectalphatech/alpha-wa-engine

# Register a number, then open http://127.0.0.1:3100/dashboard, paste the token and scan the QR.
# Linking also imports the last 6 months of chats into history.
curl -sX PUT localhost:3100/sessions/shop -H "$AUTH" -d '{"session":"/data/shop","mode":"bot"}'

# Send.
curl -s localhost:3100/n/shop/send -H "$AUTH" \
  -d '{"chatId":"15557654321@s.whatsapp.net","message":"Your order ships today"}'
```

<img src="docs/assets/demo-quickstart.svg" alt="Terminal: start the image, register a number, send a message and read its delivery receipt." width="100%">

No Docker? Grab a binary from [releases](https://github.com/projectalphatech/alpha-wa-engine/releases) and run `./alpha-wa-engine --manager`. More in [operations](docs/operations.md).

## Use it from Claude

The engine is an MCP server. Add it once and Claude (or any MCP client) can read, search and send WhatsApp:

```sh
claude mcp add --transport http whatsapp http://127.0.0.1:3100/mcp --header "$AUTH"
```

<img src="docs/assets/demo-mcp.svg" alt="Terminal: Claude searches WhatsApp for an order question, reads the chat, replies and schedules a reminder." width="100%">

13 tools: `list_numbers`, `list_chats`, `read_chat`, `search_messages`, `send_text`, `send_media`, `react`, `schedule_send`, `list_scheduled`, `check_number`, `delivery_status`, `number_health`, `wait_for_message`. `GET /mcp` streams new messages live. Every send goes through the same opt-out, ban guard and send rules as the REST API, so an agent can't spam its way into a ban. Optional [takeover, approval queue and auto-reply](docs/config.md#agent-safety-takeover-approval-auto-reply) keep a human in charge.

Giving an agent or a client one number only? Make a [per-number key](docs/api.md#per-number-api-keys) instead of sharing the admin token.

## Tappable menus

Send a menu people tap instead of type. A tap comes back as a plain text message, so your bot or agent needs no new code.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/menu-dark.svg"><img src="docs/assets/menu-light.svg" alt="A numbered keycap menu sent through /send turns into WhatsApp reply buttons; the customer taps one and the choice arrives as a text message." width="100%"></picture>

- `POST /send-menu` `{"chatId","text","options":[...],"style":"poll"|"buttons"}` sends a poll or reply buttons.
- `WHATSAPP_MENU=1` turns a 1️⃣ 2️⃣ 3️⃣ list inside a normal `/send` into buttons, so an existing bot gets them with no change. If the button send fails, the text goes out as written.
- A tap or vote arrives with the option as the body and `menuReply` in the metadata.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/arch-dark.svg">
  <img src="docs/assets/arch-light.svg" alt="Agents call /mcp and apps call REST. The engine applies opt-out, ban guard and send rules, keeps SQLite state, talks to WhatsApp as a linked device and posts signed webhooks." width="100%">
</picture>

## Features

<table>
<tr>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-guard-dark.svg"><img src="docs/assets/card-guard-light.svg" alt="Ban guard: warm-up autopilot, spam check, ban warning, standby failover" width="100%"></picture></td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-mcp-dark.svg"><img src="docs/assets/card-mcp-light.svg" alt="Built-in MCP server: 13 tools for Claude and other agents" width="100%"></picture></td>
</tr>
<tr>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-receipts-dark.svg"><img src="docs/assets/card-receipts-light.svg" alt="Delivery and read receipts per message, with webhooks" width="100%"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-schedule-dark.svg"><img src="docs/assets/card-schedule-light.svg" alt="Scheduled sends: one-shot, daily or weekly, survive restarts" width="100%"></picture></td>
</tr>
<tr>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-heal-dark.svg"><img src="docs/assets/card-heal-light.svg" alt="Self-healing: finds a deaf socket and reconnects; health score per number" width="100%"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-multi-dark.svg"><img src="docs/assets/card-multi-light.svg" alt="Many numbers in one process, live dashboard with QR linking, per-number API keys" width="100%"></picture></td>
</tr>
<tr>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-menu-dark.svg"><img src="docs/assets/card-menu-light.svg" alt="Tappable menus: polls or reply buttons; taps come back as plain text" width="100%"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-human-dark.svg"><img src="docs/assets/card-human-light.svg" alt="Human in charge: owner takeover, approval queue, no-code auto-reply" width="100%"></picture></td>
</tr>
<tr>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-history-dark.svg"><img src="docs/assets/card-history-light.svg" alt="Old chats come with it: linking by QR imports the last 6 months into history, /chats and MCP" width="100%"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/card-voice-dark.svg"><img src="docs/assets/card-voice-light.svg" alt="Voice notes to text through any Whisper-style endpoint" width="100%"></picture></td>
</tr>
</table>

And the basics, done properly:

- **Durable inbox.** Inbound messages stay in SQLite until a client takes them, so a crash loses nothing.
- **Message history and search** for every chat, kept 180 days by default. Linking a number imports its last 6 months of chats.
- **Every message type** in and out: text, media, voice notes with waveforms, stickers, polls, locations, contacts, reactions, edits, deletes.
- **Signed webhooks** (HMAC-SHA256) with retries and per-URL event filters.
- **Link cards** with title, description and thumbnail, fetched safely.
- **Voice notes as text**, through any OpenAI-compatible transcription endpoint (optional).
- **Prometheus `/metrics`**, an OpenAPI spec, and nightly database snapshots.
- **No cgo.** Pure-Go SQLite, so it cross-compiles anywhere Go does.

## How it compares

Checked against each project's own README and docs in December 2026. "–" means we found no mention of it, not that it can't be done. Corrections welcome.

| | **alpha-wa-engine** | [Evolution API](https://github.com/EvolutionAPI/evolution-api) | [WAHA](https://github.com/devlikeapro/waha) | [GOWA](https://github.com/aldinokemal/go-whatsapp-web-multidevice) | [whatsapp-mcp](https://github.com/lharries/whatsapp-mcp) |
|---|:-:|:-:|:-:|:-:|:-:|
| Runtime | Go, one binary | Node | Node (+ Chromium for WEBJS) | Go | Go + Python |
| Built-in MCP server | ✅ HTTP | – | – | ✅ HTTP | ✅ stdio |
| Many numbers, one process | ✅ | ✅ | ✅ | ✅ | – |
| Ban guard (new-chat cap, warm-up autopilot, spam check, ban warning, standby failover) | ✅ | – | – | – | – |
| Opt-out list enforced on every send | ✅ | – | – | – | – |
| Message history with search API | ✅ | partial | – | partial | ✅ via MCP |
| Delivery and read receipts | ✅ | ✅ | ✅ | ✅ | – |
| Scheduled sends | ✅ | – | – | ✅ | – |
| HMAC-signed webhooks | ✅ | – | – | ✅ | – |
| Per-number API keys | ✅ | partial | – | – | – |
| Voice-note transcription | ✅ optional | ✅ OpenAI | – | – | – |
| OpenAPI spec | ✅ | – | ✅ Swagger | ✅ | – |
| Licence | MIT | Apache-2.0 + terms | Apache-2.0 | MIT | MIT |

They are all good projects; pick the one that fits. Ours is built for one job: letting agents talk to customers on WhatsApp without losing the number.

## Configuration

Everything is off until you set it. The ones most people want:

| Env | Does |
|---|---|
| `ALPHA_WA_ADMIN_TOKEN` | admin token for manager mode (24+ characters) |
| `WHATSAPP_NEW_CHATS_PER_DAY`, `WHATSAPP_WARMUP_START` or `WHATSAPP_WARMUP_AUTO=1` | ban guard: daily cap on new chats, 14-day warm-up |
| `WHATSAPP_RISK=warn\|block` | spam-risk check on sends to new chats |
| `WHATSAPP_ALLOWED_USERS` | who the number answers in bot mode (`*` = everyone) |
| `WHATSAPP_OPTOUT_FILE` | contacts who say stop are never messaged again |
| `ALPHA_WA_WEBHOOK_SECRET` | sign webhooks |
| `WHATSAPP_TRANSCRIBE_URL` | turn voice notes into text |
| `WHATSAPP_MENU=1` | numbered 1️⃣ 2️⃣ menus in `/send` go out as tap-to-pick buttons |
| `WHATSAPP_TAKEOVER_MIN`, `WHATSAPP_APPROVAL`, `WHATSAPP_AUTOREPLY_URL` | owner takeover, approval queue, no-code auto-reply |

All of it: [docs/config.md](docs/config.md). The full HTTP API: [docs/api.md](docs/api.md) and [`openapi.yaml`](openapi.yaml).

## FAQ

**Will my number get banned?**
It can. This uses WhatsApp's multi-device protocol, not the official Business API, and WhatsApp bans numbers that send spam or bulk messages. The ban guard lowers the risk; it does not remove it. Message only people who expect you, warm up new numbers, and never use a number you can't afford to lose.

**Is this the official WhatsApp API?**
No. It's an unofficial client built on [whatsmeow](https://github.com/tulir/whatsmeow). It is not affiliated with or endorsed by WhatsApp or Meta. For bulk marketing, use the official WhatsApp Business Platform.

**Does it need a phone?**
Only to link once: the engine is a linked device, like WhatsApp Web. After that the phone can be offline for up to about two weeks, as with any linked device.

**Where is my data?**
On your machine, in SQLite: `sessions.json` and one `engine.db` per number. Nothing is sent anywhere except WhatsApp and the webhooks you set. `engine.db` holds the login, so keep it private.

**Can I expose it to the internet?**
It listens on `127.0.0.1` by default. Put it behind a reverse proxy with TLS, use per-number keys for anything that isn't you, and keep the admin token secret.

## Contributing

Issues and PRs are welcome. Run `go vet ./ && go test ./ -count=1` before you push; tests use a fake WhatsApp client, so they need no number. For larger changes, open an issue first.

## Licence

- Our code: MIT, see [`LICENSE`](LICENSE).
- `third_party/whatsmeow` is [tulir/whatsmeow](https://github.com/tulir/whatsmeow), MPL-2.0, with its own `LICENSE`. `go.mod` uses it through a `replace`. Changes to those files stay under MPL-2.0.

Not affiliated with WhatsApp or Meta. WhatsApp is a trademark of Meta Platforms, Inc.
