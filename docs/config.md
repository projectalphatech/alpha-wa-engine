# Configuration

In single mode, set these in the environment. In manager mode, put them in a number's `env` (`PUT /sessions/{id}`); a number only sees its own env.

## Flags

`--port` (default 3000, manager 3100), `--session`, `--mode bot|self-chat` (or `WHATSAPP_MODE`), `--pair-only`, `--pairing-phone`, `--manager`, `--data` (manager folder).

`ALPHA_WA_LISTEN` sets the manager's listen address (default `127.0.0.1`; the Docker image uses `0.0.0.0`). Single mode always listens on loopback.

## Who it talks to

| Env | Meaning |
|---|---|
| `WHATSAPP_ALLOWED_USERS` | comma list of numbers allowed to talk to it, or `*`. Unset = nobody |
| `WHATSAPP_DM_POLICY=pairing`, `WHATSAPP_IGNORE_IDS` | DM policy, ids to ignore |
| `WHATSAPP_FORWARD_OWNER_MESSAGES` | also pass on messages you send from the phone |
| `WHATSAPP_SEND_READ_RECEIPTS` | mark inbound messages read |
| `WHATSAPP_MAX_MSG_AGE_SEC` | drop older messages after a reconnect |
| `WHATSAPP_MAX_MESSAGE_LENGTH`, `WHATSAPP_CHUNK_DELAY_MS`, `WHATSAPP_SEND_TIMEOUT_MS` | chunking and timeouts |
| `WHATSAPP_INBOUND_JOURNAL` | JSONL journal of inbound messages; default `<session>/../inbound-journal.jsonl` |
| `WHATSAPP_HISTORY_DAYS` | message history for `/chats`, `/history` and MCP (default 180, `0` = off). Also how many days of old chats the phone is asked for when a number links; they are imported into history only. A number linked before this keeps what it has; link it again to import. |
| `WHATSAPP_MENU=1` | A `/send` whose text holds a 1️⃣ 2️⃣ … list (2–9 lines, in order) goes out as one message with a reply button per option. The HQ chat stays text. If the button send fails, the plain text is sent. |

## Ban-risk guard and warm-up

Off until set. Active limits show in `/health` `rules`.

| Env | Limit |
|---|---|
| `WHATSAPP_NEW_CHATS_PER_DAY` | At most N people who never wrote to this number are messaged per day. Over it: `{"success":false,"error":"rate_limited","retryAfter":<s>}`. |
| `WHATSAPP_WARMUP_START` (`YYYY-MM-DD`) | For 14 days the cap starts at 5 and rises daily up to N. Use for a newly linked number. |
| `WHATSAPP_WARMUP_AUTO=1` | Warm-up autopilot: the same ramp without a date. It counts days from the first connected day and steps once per local day. A day with a ban signal (temporary ban this week, undelivered chats, ban warning) is used up without a step. A number linked before the autopilot counts as warm. `WHATSAPP_WARMUP_START` wins when both are set. |
| `WHATSAPP_MIN_GAP_MS` | Minimum gap between sends to different chats. |
| `WHATSAPP_HUMAN_TYPING=1` | Show typing for 1–5 s (by message length) before each `/send`. |

Never limited: chats that wrote in the last 24 hours, groups, and `WHATSAPP_FOUNDER_IDS`.

## Spam-risk check

`WHATSAPP_RISK=warn|block` checks each `/send` to a chat that never wrote:

- `same_text_many_chats`: the same text (20+ characters) went to `WHATSAPP_RISK_DUP` (default 5) different chats within an hour.
- `link_only_cold`: little more than a link.
- `shouting`: mostly capital letters.

`warn` adds `"risk":[...]` to the response. `block` refuses with `{"success":false,"error":"risk_blocked","risk":[...]}`. Media captions, polls and contacts are not checked.

## Ban warning

Always on. When more than 25% of the last day's sends were undelivered (at least 30 sends, each older than 1 hour), or after a temporary ban, the number sends a `ban.risk` webhook and a `ban_risk` alert, at most once a day. The `alpha_wa_ban_risk` gauge shows it.

## Send rules

Each is off until its key is set. `/health` lists the active ones.

| Env | Rule |
|---|---|
| `WHATSAPP_OPTOUT_FILE` | A contact who says stop is added to this JSON file, and every send to them is refused with `opted_out`. |
| `WHATSAPP_LEAK_BLOCK=1` | Internal or system text (tool names, file paths, stack traces) to a contact is replaced with a safe line. Groups and `WHATSAPP_FOUNDER_IDS` are exempt. |
| `WHATSAPP_LEAK_ALERT_JID` | Where blocked text is reported. Empty: log only. |
| `WHATSAPP_HQ_CHAT` + `WHATSAPP_CRM_BASE` | Messages to the HQ chat that name `lead 0042` get a link `<CRM_BASE>/l/0042`. |
| `WHATSAPP_HQ_QUIET_FILE` + `WHATSAPP_HQ_HELD_FILE` | HQ messages matching a `hold` regex are written to a file instead of sent (`force:true` skips). |
| `WHATSAPP_META_ENV` | `ig:<id>` / `fb:<id>` chats are sent through the Meta Graph API with `META_PAGE_TOKEN` from this file. |

## Agent safety: takeover, approval, auto-reply

All off by default. Founders (`WHATSAPP_FOUNDER_IDS`) and `ALPHA_WA_HOME_CHAT` are never paused or queued.

| Env | What it does |
|---|---|
| `WHATSAPP_TAKEOVER_MIN` | When the owner writes into a chat from the phone, the bot steps back from it for N minutes, counted from that message's time. Every send route, MCP and scheduled sends to that chat return `{"success":false,"error":"human_active","retryAfter":<s>}` (scheduled sends retry). Its inbound messages stay in history and webhooks but are not handed out on `/messages`, `GET /mcp` or auto-reply. A `takeover` webhook fires with `chatId` and `until`. `POST /chat/{id}/resume` ends it early. |
| `WHATSAPP_APPROVAL` (`new_chats` or `all`) | `/send` to a matching chat (`new_chats`: no inbound message in history; with history off, every chat) is stored and answered with `{"success":true,"status":"pending_approval","approvalId"}`. Other send types to it return `approval_required`. `GET /approvals?status&limit` lists them (default `pending`); `POST /approvals/{id}` `{"action":"approve"|"edit"|"reject","message"}` decides. An approved send still goes through opt-out, guard and takeover; if one refuses, it goes back to pending with `lastError`. |
| `WHATSAPP_AUTOREPLY_URL` | Any OpenAI-compatible `/chat/completions`. Each new 1:1 text from a contact (not media or reactions; under 5 minutes old; when several arrive fast, only the newest) is answered from the chat's last 20 history messages, with `WHATSAPP_AUTOREPLY_PROMPT_FILE` as the system prompt. `WHATSAPP_AUTOREPLY_KEY` is the bearer key; `WHATSAPP_AUTOREPLY_MODEL` defaults to `gpt-4o-mini`. The answer goes out through the number's own `POST /send`, so opt-out, guard, takeover and approval apply. No tool calling: agents that need tools use MCP. |

Routes: `GET /approvals`, `POST /approvals/{id}`, `POST /chat/{id}/resume` (per number under `/n/{id}/` on the manager).

## Calls

- `WHATSAPP_REJECT_CALLS=1` (bot mode): 1:1 calls from senders the number would answer (allowlist, ignore list, max age) are declined. Others ring as usual.
- Each declined call puts a `[call]` event (`nativeType: "call"`) in `/messages` and sends a `call` webhook.
- `WHATSAPP_CALL_REPLY` is texted to the caller through `/send`.

## Voice notes as text

- `WHATSAPP_TRANSCRIBE_URL`: any OpenAI-compatible `/audio/transcriptions` endpoint (OpenAI, Groq, a local whisper server). `WHATSAPP_TRANSCRIBE_KEY` if it needs one. `WHATSAPP_TRANSCRIBE_MODEL` defaults to `whisper-1`.
- An inbound voice note is sent there after it is saved. Its text becomes the event body as `[voice] ...` and `nativeMetadata.transcript`. If the call fails, the event goes on unchanged.
- Off by default. The call runs in the message handler, so a slow endpoint (20 s timeout) delays the next message.

## Link cards

`WHATSAPP_LINK_PREVIEW=1`: a `/send` with a link goes out with a preview card from the page's `og:` tags and a 192 px JPEG thumbnail. Page and image together get 3 s; on any failure the text goes plain. The fetch never connects to loopback, private, link-local or CGNAT addresses, including after redirects.

## Self-healing

`WHATSAPP_DEAF_HOURS=N`: if the number sent something but received nothing for N hours, reconnect once. Still deaf N hours later: alert `deaf`. Don't set it on a number that is often silent.

## Alerts and webhooks (manager)

| Env | Meaning |
|---|---|
| `ALPHA_WA_ADMIN_TOKEN` | admin token, at least 24 characters (required in manager mode) |
| `ALPHA_WA_WEBHOOK_SECRET` | HMAC-SHA256 key for `X-Alpha-Signature` |
| `ALPHA_WA_HOME_URL` + `ALPHA_WA_HOME_CHAT` | a `/send` endpoint and chat for alerts: logout, temporary ban, stream replaced, disconnected over 5 minutes, more than 20 reconnects an hour, `undelivered`, `deaf`, `ban_risk`, `failover`. One per number per type per 30 minutes |
