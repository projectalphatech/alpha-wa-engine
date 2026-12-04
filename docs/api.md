# HTTP API

The full spec is [`openapi.yaml`](../openapi.yaml). A running engine also serves it at `GET /openapi.yaml`, with no token.

- **Single mode** (one number): the routes below are served at the root, on `127.0.0.1`.
- **Manager mode** (many numbers): the same routes are served under `/n/{id}/` for each number, plus the manager routes. Every request needs `Authorization: Bearer <admin token or number key>`.

Chat ids are JIDs: `15557654321@s.whatsapp.net` (a person), `...@lid` (a person, privacy id) or `...@g.us` (a group).

## Messages

| Request | Does |
|---|---|
| `GET /health` | state, jid, queue length, active rules (`"engine":"alpha-wa-go"`) |
| `GET /messages` | hand out queued inbound messages (they leave the queue) |
| `POST /requeue` | put messages back in the queue |
| `POST /send` `{"chatId","message","replyTo"?,"requireExists"?}` | send text; long text is split into chunks |
| `POST /send-media` `{"chatId","filePath"\|"url"\|"base64","mediaType"?,"caption"?,"fileName"?,"replyTo"?,"voice"?}` | image, video, document, audio, voice note or sticker (see below) |
| `POST /send-menu` `{"chatId","text"?,"title"?,"options","style"?}` | tappable menu: `poll` (default) or `buttons` (reply buttons). A tap arrives as a text message with the option as the body and `menuReply` in the metadata |
| `POST /edit`, `/send-poll`, `/send-location`, `/send-contact` | edit a sent message, send a poll, a location or a contact card |
| `POST /react` `{"chatId","messageId","emoji","fromMe"?,"participant"?}` | react; empty `emoji` removes it. In groups, `participant` is required unless `fromMe` |
| `POST /revoke` `{"chatId","messageId"}` | delete one of our own messages for everyone |
| `POST /typing`, `/read` | typing indicator, read receipts |
| `POST /onwhatsapp` | check numbers |
| `GET /chat/:id` | chat info |
| `GET /labels`, `POST /label` | WhatsApp Business labels (needs `WHATSAPP_LABELS=1`) |
| `GET /receipts?chat=&limit=50` | sent messages with delivered, read and played times |

Inbound message types: text, image, video or GIF, audio and voice note, document, sticker, location, contacts, reactions, polls and poll votes. Quotes, mentions and click-to-WhatsApp ad context (`adContext`) are included.

Media: give exactly one of `filePath`, `url` or `base64`. `url` is a public http(s) link (private and loopback addresses are refused, 100 MB max). `base64` may be a `data:` URI (up to ~15 MB). Images and videos get a preview, size and length. Images over 5 MB or 1600 px are shrunk to JPEG. Non-mp4 or non-H.264 video is re-encoded to H.264 mp4 so iPhones play it. Audio is a voice note unless `"voice":false` (then a music file: mp3/m4a/aac/ogg/amr as is, others to mp3); `mediaType:"voice"` forces a voice note. `replyTo` quotes a message. Limits after conversion: image 5 MB, video/audio 64 MB, document 100 MB, sticker 500 KB; over that is HTTP 413.

Stickers: `/send-media` with `"mediaType":"sticker"`. WebP is sent as is; PNG and JPEG are converted to a 512 px WebP (needs ffmpeg with libwebp, so use the `-ffmpeg` image).

## History

Every message in and out is kept in `engine.db` for `WHATSAPP_HISTORY_DAYS` days (default 180, `0` = off). When a number links (QR or code), the phone sends its older chats and they are stored here with their original times, up to the same number of days. They are history only: never handed out on `/messages`, sent to webhooks or auto-replied.

| Request | Does |
|---|---|
| `GET /chats?limit` | chats, newest first, with the last message and a count |
| `GET /history?chatId&q&before&limit` | messages, newest first. `q` searches the text; `before` is unix seconds, for paging |

A 1:1 chat that arrives under a `@lid` id is merged with its phone id once a message shows the pair, so one person stays one chat.

## Scheduled sends

`POST /schedule` `{"at","repeat"?,"path"?,"body"}` sends later.

- `at` is RFC 3339 or unix seconds, within 12 months. `repeat` is `daily` or `weekly`.
- `path` defaults to `/send`; also `/send-media`, `/send-poll`, `/send-location`, `/send-contact`. `body` is that endpoint's request.
- Kept in `engine.db`, so it survives restarts. At send time it goes through the number's own routes, so opt-out, the ban guard and send rules apply.
- Not connected: retried every minute. Rate limited: retried after `retryAfter`. More than 12 h past its time: a one-shot is marked `missed`, a repeat skips to its next run.
- `GET /schedule` lists (pending first, with status and `lastError`). `DELETE /schedule/{id}` removes one. At most 1000 pending per number.

## Manager routes

| Request | Does |
|---|---|
| `GET /sessions` | state, jid, queue, disconnects in 24 h, connected since, health |
| `PUT /sessions/{id}` `{"session","mode","env"}` | register or update a number. `session` is an absolute folder, `mode` is `bot` or `self-chat` |
| `DELETE /sessions/{id}` | disconnect and forget; the login stays on disk |
| `POST /sessions/{id}/pair` `{"phone"?}` | start linking; returns an 8-digit code when `phone` is given |
| `GET /sessions/{id}/qr` | current QR as a PNG card (Project Alpha logo, code with a small badge, scan path) |
| `GET /sessions/{id}/messages` | last 10 inbound messages |
| `GET` / `PUT /sessions/{id}/webhooks` `{"urls":[...]}` | list or replace webhooks (up to 5); an entry is a URL or `{"url","events":[...]}` |
| `PUT /sessions/{id}/standby` `{"standby"}` | set a standby number (below); `""` clears it |
| `POST /sessions/{id}/keys` | make a per-number API key (below) |
| `GET /sessions/{id}/keys`, `DELETE /sessions/{id}/keys/{prefix}` | list key prefixes, revoke one |
| `POST /mcp` | MCP server (below) |
| `GET /metrics` | Prometheus gauges per number: up, logged out, queue, health, disconnects, sent/delivered/read in 24 h, webhook queue |
| `GET /dashboard` | live status page with QR linking. It loads without a token and shows nothing until you paste one |
| `GET /openapi.yaml` | this API as OpenAPI 3 (no token) |

## Standby failover

With a standby set, while a number is logged out or temporarily banned, its sends (`/send`, `/send-media`, `/send-poll`, `/send-location`, `/send-contact`, through REST or MCP) go out from the standby. The response then has the header `X-Alpha-Failover: <standby>`.

- The number's own opt-out and send rules run first. The standby then applies its own guard and rules.
- One hop only. A standby of itself, an unknown number or a loop is refused.
- A `failover` webhook and alert, at most every 30 minutes.
- Scheduled sends wait for the number instead.

## Per-number API keys

`POST /sessions/{id}/keys` returns a key `awk_...` once. Only its SHA-256 is stored, up to 20 per number.

- A key opens `/n/{id}/...` and `POST /mcp` for that number only. Other numbers and the manager routes return 403; a revoked or unknown key gets 401.
- A key can call `/send-media` (directly or through `/schedule`) only with `url` or `base64`. A `filePath` reads files on the host, so it needs the admin token.

Give a key to a client or a single agent; keep the admin token for yourself.

## MCP server

`POST /mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) server over Streamable HTTP (JSON responses). Protocol versions `2025-06-18`, `2025-03-26` and `2024-11-05`.

```sh
claude mcp add --transport http whatsapp http://127.0.0.1:3100/mcp \
  --header "Authorization: Bearer $ALPHA_WA_ADMIN_TOKEN"
```

| Tool | Does |
|---|---|
| `list_numbers` | numbers with connection state and health |
| `list_chats` | recent chats with their last message |
| `read_chat` | messages of one chat, newest first |
| `search_messages` | text search across chats |
| `send_text` | send a message |
| `send_media` | send a file from the host (admin token only) |
| `react` | react to a message |
| `schedule_send` | send later, once or daily/weekly |
| `list_scheduled` | scheduled sends and their status |
| `check_number` | is this number on WhatsApp |
| `delivery_status` | delivered and read times of sent messages |
| `number_health` | state, queue, rules, health score |
| `wait_for_message` | wait for the next inbound message (`number`, `chatId`, `timeout` s, default 30, max 120) |

- `number` may be left out when the engine runs one number (or when a number key is used).
- Chat ids also take bare phone digits.
- Every tool goes through the number's own routes, so opt-out, the ban guard and send rules apply. A refused send comes back with `isError: true`.
- `GET /mcp` is an SSE stream of `notifications/message` (logger `whatsapp`) for each new inbound message on the numbers the key can see. A message that lands between two `wait_for_message` calls is missed; `read_chat` catches up.
- With an [approval queue](config.md#agent-safety-takeover-approval-auto-reply) on, `send_text` may return `pending_approval`; during a takeover sends return `human_active`.

## Webhooks

- Events: `messages.upsert`, `message.status`, `connection.update`, `qr.updated`, `session.logout`, `call`, `ban.risk`, `failover`, sent as `{"event","instance","data","date_time"}`.
- Filter per URL: `{"urls":[{"url":"https://x/hook","events":["messages.upsert","call"]}]}`. No `events` means every event. GET returns `urls` (strings) and `hooks` (with filters).
- With `ALPHA_WA_WEBHOOK_SECRET`, each request has `X-Alpha-Signature: sha256=<HMAC of the body>`.
- A failed delivery is retried after 1 s, 5 s, 30 s, 2 min and 10 min, then marked dead. Delivery can repeat or arrive out of order.
- `message.status` is `{"id","chatId","status","at"}`, sent on the first delivered, read and played of each sent message.
