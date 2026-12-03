#!/usr/bin/env node
// Hermes starts `node <bridge_script> --port N --session DIR --mode M` and checks /health scriptHash
// against the first 16 hex of this file's SHA-256. Point bridge_script here to run a profile on the
// Go engine. Two modes:
//  - default: start the engine as a child with the same arguments and that hash, and die with it.
//  - ALPHA_WA_MANAGER=http://127.0.0.1:3100: the engine runs as its own service. This process only
//    registers the number and forwards requests, so a Hermes restart keeps WhatsApp connected.
//    Needs ALPHA_WA_ADMIN_TOKEN. Unset ALPHA_WA_MANAGER to roll back.
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const self = fileURLToPath(import.meta.url);
const hash = createHash('sha256').update(readFileSync(self)).digest('hex').slice(0, 16);

function fatal(message) {
  console.error(`FATAL: ${message}`);
  process.exit(1);
}

function supervise() {
  const bin = process.env.ALPHA_WA_ENGINE || path.join(path.dirname(self), 'alpha-wa-engine');
  const child = spawn(bin, [...process.argv.slice(2), '--script-hash', hash, '--exit-with-parent'], { stdio: 'inherit' });
  child.on('error', (err) => fatal(`cannot start ${bin}: ${err.message}`));
  child.on('exit', (code, signal) => process.exit(code ?? (signal ? 1 : 0)));
  for (const s of ['SIGTERM', 'SIGINT', 'SIGHUP']) process.on(s, () => child.kill(s));
}

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i > 0 ? process.argv[i + 1] : fallback;
}

function proxy(manager) {
  if (process.argv.includes('--pair-only')) fatal('manager mode: pair with POST /sessions/{id}/pair on the engine, not --pair-only');
  const token = process.env.ALPHA_WA_ADMIN_TOKEN;
  if (!token) fatal('ALPHA_WA_MANAGER is set but ALPHA_WA_ADMIN_TOKEN is empty');
  if (!arg('session')) fatal('--session is required');
  const port = Number(arg('port', 3000));
  // ALPHA_WA_SESSION / ALPHA_WA_ID point a profile at a number linked with `alphawa` (its login is not in session_path).
  const session = path.resolve(process.env.ALPHA_WA_SESSION || arg('session'));
  const mode = arg('mode', process.env.WHATSAPP_MODE || 'self-chat');

  // The profile folder names the number: ~/.hermes/profiles/<id>.
  let id = (process.env.ALPHA_WA_ID || path.basename(process.env.HERMES_HOME || '')).toLowerCase();
  if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(id)) id = 's-' + createHash('sha256').update(session).digest('hex').slice(0, 12);

  const keys = ['ALLOWED_USERS', 'DM_POLICY', 'IGNORE_IDS', 'FORWARD_OWNER_MESSAGES', 'SEND_READ_RECEIPTS', 'MAX_MSG_AGE_SEC',
    'MAX_MESSAGE_LENGTH', 'CHUNK_DELAY_MS', 'SEND_TIMEOUT_MS', 'LABELS', 'INBOUND_JOURNAL',
    'LEAK_BLOCK', 'FOUNDER_IDS', 'LEAK_ALERT_JID', 'OPTOUT_FILE', 'HQ_CHAT', 'CRM_BASE', 'HQ_QUIET_FILE', 'HQ_HELD_FILE', 'META_ENV',
    'NEW_CHATS_PER_DAY', 'MIN_GAP_MS', 'HUMAN_TYPING', 'WARMUP_START', 'DEAF_HOURS', 'LINK_PREVIEW', 'REJECT_CALLS', 'CALL_REPLY',
    'WARMUP_AUTO', 'RISK', 'TAKEOVER_MIN', 'APPROVAL', 'AUTOREPLY_URL', 'AUTOREPLY_KEY', 'AUTOREPLY_MODEL', 'AUTOREPLY_PROMPT_FILE',
    'RISK_DUP', 'HISTORY_DAYS', 'TRANSCRIBE_URL', 'TRANSCRIBE_KEY', 'TRANSCRIBE_MODEL', 'MENU'].map((k) => `WHATSAPP_${k}`)
    .concat(['IMAGE', 'DOCUMENT', 'AUDIO'].map((k) => `HERMES_${k}_CACHE_DIR`));
  const env = Object.fromEntries(keys.filter((k) => process.env[k]).map((k) => [k, process.env[k]]));
  const readReceipts = ['1', 'true', 'yes', 'on'].includes((env.WHATSAPP_SEND_READ_RECEIPTS || '').toLowerCase());
  const started = Date.now();

  const upstream = (method, url, headers, onResponse) =>
    http.request(new URL(url, manager), { method, headers: { ...headers, authorization: `Bearer ${token}` } }, onResponse);

  let registering = false;
  function register() {
    if (registering) return;
    registering = true;
    const body = JSON.stringify({ session, mode, env });
    let failed = false;
    const retry = (why) => {
      if (failed) return;
      failed = true;
      console.error(`register ${id}: ${why}; retry in 2s`);
      setTimeout(() => { registering = false; register(); }, 2000);
    };
    const req = upstream('PUT', `/sessions/${id}`, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(body) }, (res) => {
      let text = '';
      res.on('data', (d) => { text += d; });
      res.on('end', () => {
        if (res.statusCode !== 200) return retry(`${res.statusCode} ${text.trim()}`);
        registering = false;
        console.log(`registered ${id} with the engine at ${manager}`);
      });
    });
    req.setTimeout(15000, () => req.destroy(new Error('timeout')));
    req.on('error', (err) => retry(err.message));
    req.end(body);
  }

  // Hermes needs an answer even while the engine is down, with the values it compares.
  function health(res) {
    let sent = false;
    const send = (data) => {
      if (sent) return;
      sent = true;
      res.writeHead(200, { 'content-type': 'application/json' });
      // Hermes treats a /health session other than its own --session as another profile's bridge.
      res.end(JSON.stringify({ queueLength: 0, ...data, session: arg('session'), engineSession: session, sendReadReceipts: data.sendReadReceipts ?? readReceipts, scriptHash: hash }));
    };
    const down = () => send({ status: 'disconnected', uptime: (Date.now() - started) / 1000 });
    const req = upstream('GET', `/n/${id}/health`, {}, (up) => {
      let text = '';
      up.on('data', (d) => { text += d; });
      up.on('end', () => {
        if (up.statusCode === 404) register(); // the engine lost its registry
        if (up.statusCode !== 200) return down();
        try { send(JSON.parse(text)); } catch { down(); }
      });
    });
    req.setTimeout(5000, () => req.destroy(new Error('timeout')));
    req.on('error', down);
    req.end();
  }

  const server = http.createServer((req, res) => {
    if (req.method === 'GET' && req.url === '/health') return health(res);
    // Never retried: a repeated /send is a double message, a repeated /messages loses the batch.
    const headers = { ...req.headers };
    delete headers.host;
    const up = upstream(req.method, `/n/${id}${req.url}`, headers, (from) => {
      res.writeHead(from.statusCode, from.headers);
      from.pipe(res);
    });
    up.on('error', (err) => {
      if (res.headersSent) return res.destroy();
      res.writeHead(503, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: `engine unavailable: ${err.message}` }));
    });
    req.pipe(up);
  });
  server.on('error', (err) => fatal(`port ${port}: ${err.message}`));
  server.listen(port, '127.0.0.1', () => {
    console.log(`alpha-wa shim on port ${port} forwarding to ${manager} as ${id}`);
    register();
  });
}

if (process.env.ALPHA_WA_MANAGER) proxy(process.env.ALPHA_WA_MANAGER);
else supervise();
