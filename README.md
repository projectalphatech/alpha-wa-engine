# alpha-wa-engine

A WhatsApp engine in one Go binary, built on [whatsmeow](https://github.com/tulir/whatsmeow). It links to a normal WhatsApp account as a linked device and exposes a small local HTTP API to read and send messages.

It was built to replace a Node/Baileys bridge under [Hermes](https://github.com/NousResearch/hermes-agent) without changing Hermes. It also runs on its own, and can serve many numbers from one process.

What it adds over a plain bridge:

- **Durable inbox.** Inbound messages are kept in SQLite until a client takes them, so a crash loses nothing.
- **Delivery and read tracking.** Delivered, read and played times per sent message, with a webhook per change.
- **Ban-risk guard.** Daily cap on new chats, warm-up for new numbers, a gap between sends, and human-like typing.
- **Self-healing.** Detects a connection that sends but no longer receives, and reconnects. A 0–100 health score per number. Nightly database snapshots.
- **Link cards.** Links go out with a preview card (title, description, thumbnail).
- **Voice notes with waveforms.** Audio is sent as an ogg/opus voice note with its length and a 64-bar waveform.
- **Many numbers, one process.** A manager API and a live dashboard with QR linking.
- **Webhooks and alerts.** Signed webhooks with retries; optional alerts to a chat when a number is logged out, banned or down.

No cgo: SQLite is `modernc.org/sqlite`, so it cross-compiles anywhere Go does.

> **Use at your own risk.** This is an unofficial client. WhatsApp can ban numbers that send spam or bulk messages. Use it only with people who expect your messages, and keep the ban guard on.

## Quick start

Needs Go 1.26+ (see `go.mod`). `ffmpeg` on the `PATH` is optional; it gives voice notes their length and waveform.

```sh
git clone https://github.com/projectalphatech/alpha-wa-engine
cd alpha-wa-engine
go build -o alpha-wa-engine .

# 1. Link your number: scan the QR in WhatsApp > Linked devices > Link a device.
./alpha-wa-engine --pair-only --session ./session
#    Or get an 8-digit code instead of a QR (digits with country code):
./alpha-wa-engine --pair-only --session ./session --pairing-phone 15551234567

# 2. Run it.
WHATSAPP_ALLOWED_USERS='*' ./alpha-wa-engine --mode bot --port 3099 --session ./session

# 3. Read and send.
curl -s 127.0.0.1:3099/messages
curl -s -XPOST 127.0.0.1:3099/send -H 'content-type: application/json' \
  -d '{"chatId":"15557654321@s.whatsapp.net","message":"hello"}'
```

The API listens on `127.0.0.1` only. Put it behind your own auth if you expose it.

The login lives in `<session>/engine.db`. Anyone with that file can use the number: keep it private.

## HTTP API (one number)

| Request | Does |
|---|---|
| `GET /health` | state, jid, queue length, active rules (`"engine":"alpha-wa-go"`) |
| `GET /messages` | hand out queued inbound messages (they leave the queue) |
| `POST /requeue` | put messages back in the queue |
| `POST /send` `{"chatId","message","replyTo"?,"requireExists"?}` | send text; long text is split into chunks |
| `POST /send-media` `{"chatId","filePath","caption"?,"ptt"?}` | image, video, document, audio or voice note |
| `POST /edit`, `/send-poll`, `/send-location` | edit a sent message, send a poll, send a location |
| `POST /typing`, `/read` | typing indicator, read receipts |
| `POST /onwhatsapp` | check numbers |
| `GET /chat/:id` | chat info |
| `GET /labels`, `POST /label` | WhatsApp Business labels (needs `WHATSAPP_LABELS=1`) |
| `GET /receipts?chat=&limit=50` | sent messages with delivered/read/played times |

Inbound message types: text, image, video or gif, audio and voice note, document, sticker, location, contacts, reactions, polls and poll votes. Quotes, mentions and click-to-WhatsApp ad context (`adContext`) are included.

### Flags and env

Flags: `--port` (default 3000, manager 3100), `--session`, `--mode bot|self-chat` (or `WHATSAPP_MODE`), `--pair-only`, `--pairing-phone`, `--manager`, `--data` (manager folder).

| Env | Meaning |
|---|---|
| `WHATSAPP_ALLOWED_USERS` | comma list of numbers allowed to talk to it, or `*`. Unset = nobody |
| `WHATSAPP_DM_POLICY=pairing`, `WHATSAPP_IGNORE_IDS` | DM policy, ids to ignore |
| `WHATSAPP_FORWARD_OWNER_MESSAGES` | also pass on messages you send from the phone |
| `WHATSAPP_SEND_READ_RECEIPTS` | mark inbound messages read |
| `WHATSAPP_MAX_MSG_AGE_SEC` | drop older messages after a reconnect |
| `WHATSAPP_MAX_MESSAGE_LENGTH`, `WHATSAPP_CHUNK_DELAY_MS`, `WHATSAPP_SEND_TIMEOUT_MS` | chunking and timeouts |
| `WHATSAPP_INBOUND_JOURNAL` | JSONL journal of inbound messages; default `<session>/../inbound-journal.jsonl` |

## Manager mode (many numbers, one process)

```sh
export ALPHA_WA_ADMIN_TOKEN=$(openssl rand -hex 24)   # at least 24 characters
./alpha-wa-engine --manager                           # serves 127.0.0.1:3100
```

Every request needs `Authorization: Bearer $ALPHA_WA_ADMIN_TOKEN`.

| Request | Does |
|---|---|
| `GET /sessions` | state, jid, queue, disconnects in 24 h, connected since, health |
| `PUT /sessions/{id}` `{"session","mode","env"}` | register or update a number |
| `DELETE /sessions/{id}` | disconnect and forget; the login stays on disk |
| `POST /sessions/{id}/pair` `{"phone"?}` | start linking; returns an 8-digit code when `phone` is given |
| `GET /sessions/{id}/qr` | current QR as PNG |
| `GET /sessions/{id}/messages` | last 10 inbound messages |
| `GET` / `PUT /sessions/{id}/webhooks` `{"urls":[...]}` | list or replace webhooks (up to 5); an entry is a URL or `{"url","events":[...]}` |
| `GET /metrics` | Prometheus gauges per number: up, logged out, queue, health, disconnects, sent/delivered/read in 24 h, webhook queue |
| `/n/{id}/...` | the single-number API above, for that number |
| `GET /dashboard` | live status page with QR linking; needs no token to load (it shows nothing until you paste one) |

Open the dashboard through an SSH tunnel (`ssh -L 3100:127.0.0.1:3100 your-server`), go to `http://127.0.0.1:3100/dashboard` and paste the token.

- Registrations are saved in `<data>/sessions.json` (default `~/.hermes/alpha-wa-engine`). Each number keeps its own `<session>/engine.db`.
- A number only sees the env registered for it.
- An engine restart affects every number on it.

`alpha-wa-engine.service` is an example systemd unit.

## Using it under Hermes

Hermes starts a WhatsApp bridge script. Point it at `shim.js`:

- `shim.js` starts `alpha-wa-engine` from the same folder (or `$ALPHA_WA_ENGINE`) with Hermes' arguments. Hermes' stale-bridge check passes, and stopping the gateway stops the engine.
- With `ALPHA_WA_MANAGER=http://127.0.0.1:3100` (and the admin token) in the gateway's env, the shim registers the profile with the manager instead. Restarting Hermes then leaves WhatsApp connected.
- The shim forwards the `WHATSAPP_*` keys listed in this README.
- The engine never reads or changes Baileys files in the session folder, so going back is just switching the bridge script back.

## Delivery and read tracking

- Every sent message is kept 30 days in `alpha_receipts` with delivered, read and played times.
- `GET /receipts` shows them, newest first. Use it to tell "seen, no reply" from "never arrived".
- Each first delivered/read/played sends a `message.status` webhook `{"id","chatId","status","at"}`.
- Alert `undelivered`: 3 or more chats still not delivered 10 minutes after sending while connected.

## Ban-risk guard and warm-up

Off until set. Active limits show in `/health` `rules`.

| Env | Limit |
|---|---|
| `WHATSAPP_NEW_CHATS_PER_DAY` | At most N people who never wrote to this number are messaged per day. Over it: `{"success":false,"error":"rate_limited","retryAfter":<s>}`. |
| `WHATSAPP_WARMUP_START` (`YYYY-MM-DD`) | For 14 days the cap starts at 5 and rises daily up to N. Use for a newly linked number. |
| `WHATSAPP_MIN_GAP_MS` | Minimum gap between sends to different chats. |
| `WHATSAPP_HUMAN_TYPING=1` | Show typing for 1–5 s (by message length) before each `/send`. |

Never limited: chats that wrote in the last 24 hours, groups, and `WHATSAPP_FOUNDER_IDS`.

## Self-healing, health score, snapshots

- `WHATSAPP_DEAF_HOURS=N`: if the number sent something but received nothing for N hours, reconnect once; still deaf N hours later, alert `deaf`. Don't set it on a number that is often silent.
- `health` 0–100 in `/sessions` and the dashboard: minus 4 per disconnect in 24 h (max 40), minus 10 per undelivered chat (max 30), minus 20 after a self-heal in 24 h, minus 50 after a temporary ban in 7 days, minus 20 when not connected. Logged out is 0.
- Daily snapshot `<session>/snapshots/engine-YYYY-MM-DD.db`, last 7 kept. A snapshot holds the login. To restore: stop the engine, copy it over `engine.db`, delete `engine.db-wal` and `engine.db-shm`.

## Link cards

`WHATSAPP_LINK_PREVIEW=1`: a `/send` with a link goes out with a preview card from the page's `og:` tags and a 192 px JPEG thumbnail. Page and image together get 3 s; on any failure the text goes plain. The fetch never connects to loopback, private, link-local or CGNAT addresses, including after redirects.

## Webhooks and alerts

- Events: `messages.upsert`, `message.status`, `connection.update`, `qr.updated`, `session.logout`, `call`, sent as `{"event","instance","data","date_time"}`.
- Filter per URL: `{"urls":[{"url":"https://x/hook","events":["messages.upsert","call"]}]}`. No `events` = every event. GET returns `urls` (strings) and `hooks` (with filters).
- With `ALPHA_WA_WEBHOOK_SECRET`, each request has `X-Alpha-Signature: sha256=<HMAC of the body>`.
- A failed delivery is retried after 1 s, 5 s, 30 s, 2 min and 10 min, then marked dead. Delivery can repeat or arrive out of order.
- Alerts: set `ALPHA_WA_HOME_URL` (a `/send` endpoint) and `ALPHA_WA_HOME_CHAT`. The engine posts there on logout, temporary ban, stream replaced, disconnected over 5 minutes, or more than 20 reconnects an hour. One per number per type per 30 minutes.

## Message actions, scheduled sends, calls

- `POST /react` `{"chatId","messageId","emoji","fromMe"?,"participant"?}`: react to a message. Empty `emoji` removes the reaction. In groups, `participant` (who sent it) is required unless `fromMe`.
- `POST /revoke` `{"chatId","messageId"}`: delete one of our own messages for everyone.
- `POST /send-contact` `{"chatId","name","phone"}`: a contact card (vCard).
- `/send-media` with `"mediaType":"sticker"`: webp is sent as is; png/jpg are converted to a 512 px webp (needs ffmpeg with libwebp).
- `POST /schedule` `{"at","repeat"?,"path"?,"body"}`: send later. `at` is RFC 3339 or unix seconds, within 12 months. `repeat` is `daily` or `weekly`. `path` defaults to `/send`; also `/send-media`, `/send-poll`, `/send-location`, `/send-contact`. `body` is that endpoint's request.
  - Kept in `engine.db`, so it survives restarts. At send time it goes through the number's own routes: opt-out, ban guard and send rules apply.
  - Not connected: retried every minute. Rate limited: retried after `retryAfter`. More than 12 h past its time: a one-shot is marked `missed`, a repeat skips to its next run.
  - `GET /schedule` lists (pending first, status, `lastError`); `DELETE /schedule/{id}` removes one. At most 1000 pending per number.
- `WHATSAPP_REJECT_CALLS=1`: 1:1 calls from allowed senders are declined. Each puts a `[call]` event (`nativeType: "call"`) in `/messages` and sends a `call` webhook. `WHATSAPP_CALL_REPLY` is texted to the caller through `/send`.

## Optional send rules

Each is off until its key is set. `/health` lists the active ones.

| Env | Rule |
|---|---|
| `WHATSAPP_LEAK_BLOCK=1` | Internal or system text (tool names, file paths, stack traces) to a client is replaced with a safe line. Groups and `WHATSAPP_FOUNDER_IDS` are exempt. |
| `WHATSAPP_LEAK_ALERT_JID` | Where blocked text is reported. Empty: log only. |
| `WHATSAPP_OPTOUT_FILE` | A client who says stop/وقف is added to this JSON file, and every send to them is refused with `opted_out`. |
| `WHATSAPP_HQ_CHAT` + `WHATSAPP_CRM_BASE` | Messages to the HQ chat that name `lead 0042` get a link `<CRM_BASE>/l/0042`. |
| `WHATSAPP_HQ_QUIET_FILE` + `WHATSAPP_HQ_HELD_FILE` | HQ messages matching a `hold` regex are written to a file instead of sent (`force:true` skips). |
| `WHATSAPP_META_ENV` | `ig:<id>` / `fb:<id>` chats are sent through the Meta Graph API with `META_PAGE_TOKEN` from this file. |

## Build and test

```sh
go vet ./ && go test ./ -count=1
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o alpha-wa-engine-linux-arm64 .
```

CI runs vet and tests on every PR and publishes linux/amd64 and linux/arm64 binaries as a release on every push to `main`.

## License

- Our code: MIT, see `LICENSE`.
- `third_party/whatsmeow` is [tulir/whatsmeow](https://github.com/tulir/whatsmeow), MPL-2.0, with its own `LICENSE`. `go.mod` uses it through a `replace`. Changes to those files stay under MPL-2.0.

Not affiliated with WhatsApp or Meta.
