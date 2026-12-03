"""Writes the README's animated SVGs (dark and light). Run: python docs/assets/make.py

Motion is CSS keyframes inside each SVG, so it plays on github.com (no JS). The base style of
every element is the final frame, so prefers-reduced-motion (animation: none) shows a still.
All numbers are fake (555 range).
"""

import os

OUT = os.path.dirname(os.path.abspath(__file__))
SANS = "ui-sans-serif,-apple-system,'Segoe UI',Helvetica,Arial,sans-serif"
MONO = "ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace"

THEMES = {
    "dark": dict(bg="#0d1117", panel="#161b22", line="#30363d", text="#e6edf3", muted="#8b949e",
                 green="#25d366", glow="#25d36633", outb="#005c4b", outt="#e9fdf4", inb="#202c33",
                 int="#e9edef", tick="#8696a0", blue="#53bdeb", chip="#21262d", wa="#0b3d2a"),
    "light": dict(bg="#ffffff", panel="#f6f8fa", line="#d0d7de", text="#1f2328", muted="#59636e",
                  green="#1a9e4b", glow="#1a9e4b22", outb="#d9fdd3", outt="#111b21", inb="#ffffff",
                  int="#111b21", tick="#8696a0", blue="#1d9bf0", chip="#eaeef2", wa="#e7f8ee"),
}

REDUCE = "@media (prefers-reduced-motion: reduce){*{animation:none!important}}"


def appear(name, at, cycle_end=94, dy=10):
    """Keyframes: hidden until at%, slides in, stays, fades out at the end of the loop."""
    return (f"@keyframes {name}{{0%,{at}%{{opacity:0;transform:translateY({dy}px)}}"
            f"{at + 3}%,{cycle_end}%{{opacity:1;transform:none}}100%{{opacity:0;transform:none}}}}")


def window(name, a, b):
    """Keyframes: visible only between a% and b%."""
    return (f"@keyframes {name}{{0%,{a - 0.1}%{{opacity:0}}{a}%,{b - 0.1}%{{opacity:1}}"
            f"{b}%,100%{{opacity:0}}}}")


def ticks(x, y, color, cls=""):
    c = f' class="{cls}"' if cls else ""
    return (f'<g{c} fill="none" stroke="{color}" stroke-width="1.6" stroke-linecap="round" '
            f'stroke-linejoin="round"><path d="M{x} {y}l3 3 6-7"/><path d="M{x + 5} {y + 3}l0.5 .5 6-7"/></g>')


def hero(t):
    T = THEMES[t]
    cyc = "10s"
    css = [
        f".a{{animation-duration:{cyc};animation-iteration-count:infinite;animation-timing-function:ease-out;"
        "transform-box:fill-box}",
        appear("m1", 3), appear("c1", 12), window("ty", 20, 34), appear("m2", 34), appear("c2", 54),
        f"@keyframes rd{{0%,46%{{opacity:0}}48%,94%{{opacity:1}}100%{{opacity:0}}}}",
        appear("m3", 58), f"@keyframes bar{{0%,60%{{transform:scaleX(.55)}}66%,100%{{transform:scaleX(1)}}}}",
        "@keyframes dot{0%,60%,100%{transform:translateY(0);opacity:.4}30%{transform:translateY(-4px);opacity:1}}",
        "#m1{animation-name:m1}#c1{animation-name:c1}#ty{animation-name:ty;opacity:0}#m2{animation-name:m2}"
        "#c2{animation-name:c2}#rd{animation-name:rd}#m3{animation-name:m3}"
        "#bar{animation-name:bar;transform-origin:left}",
        ".d{animation:dot 1s infinite;transform-box:fill-box}.d2{animation-delay:.15s}.d3{animation-delay:.3s}",
        "@keyframes pulse{0%,100%{opacity:.35}50%{opacity:1}}#live{animation:pulse 2s infinite}",
        REDUCE,
    ]
    chip = lambda x, w, label: (f'<rect x="{x}" y="318" width="{w}" height="30" rx="15" fill="{T["chip"]}" '
                                f'stroke="{T["line"]}"/><text x="{x + w / 2}" y="338" text-anchor="middle" '
                                f'font-size="14" fill="{T["text"]}">{label}</text>')
    tool = lambda gid, y, label: (f'<g id="{gid}" class="a"><rect x="868" y="{y}" width="200" height="24" rx="12" '
                                  f'fill="{T["chip"]}" stroke="{T["line"]}"/><text x="968" y="{y + 16}" '
                                  f'text-anchor="middle" font-family="{MONO}" font-size="12" fill="{T["muted"]}">'
                                  f'{label}</text></g>')
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 440" width="1280" height="440" font-family="{SANS}" role="img" aria-label="alpha-wa-engine: WhatsApp for AI agents. An agent reads a chat over MCP, replies, and the message is read.">
<style>{"".join(css)}</style>
<rect width="1280" height="440" rx="16" fill="{T["bg"]}"/>
<circle cx="968" cy="220" r="200" fill="{T["glow"]}"/>
<g>
  <rect x="64" y="70" width="190" height="30" rx="15" fill="{T["chip"]}" stroke="{T["line"]}"/>
  <circle id="live" cx="84" cy="85" r="5" fill="{T["green"]}"/>
  <text x="98" y="90" font-size="14" fill="{T["muted"]}">open source · MIT · Go</text>
  <text x="62" y="170" font-size="58" font-weight="700" fill="{T["text"]}" letter-spacing="-1">alpha-wa-engine</text>
  <text x="64" y="222" font-size="32" font-weight="600" fill="{T["text"]}">WhatsApp for <tspan fill="{T["green"]}">AI agents</tspan>.</text>
  <text x="64" y="262" font-size="18" fill="{T["muted"]}">One Go binary. Built-in MCP server and REST API,</text>
  <text x="64" y="288" font-size="18" fill="{T["muted"]}">with a ban guard that keeps your number alive.</text>
  {chip(64, 74, "MCP")}{chip(148, 150, "REST + OpenAPI")}{chip(308, 128, "Multi-number")}{chip(446, 90, "Docker")}
</g>
<g>
  <rect x="740" y="40" width="456" height="360" rx="18" fill="{T["panel"]}" stroke="{T["line"]}"/>
  <circle cx="776" cy="78" r="16" fill="{T["green"]}"/>
  <text x="776" y="83" text-anchor="middle" font-size="14" font-weight="700" fill="#fff">A</text>
  <text x="802" y="74" font-size="15" font-weight="600" fill="{T["text"]}">Shop agent</text>
  <text x="802" y="92" font-size="12" fill="{T["muted"]}">+1 555 0100 · via /mcp</text>
  <line x1="740" y1="112" x2="1196" y2="112" stroke="{T["line"]}"/>
  <g id="m1" class="a"><rect x="764" y="128" width="252" height="40" rx="10" fill="{T["inb"]}" stroke="{T["line"]}"/>
    <text x="778" y="153" font-size="15" fill="{T["int"]}">Hi! Is order #1042 on the way?</text></g>
  {tool("c1", 178, "→ read_chat  ✓")}
  <g id="ty"><rect x="1100" y="212" width="72" height="34" rx="10" fill="{T["outb"]}"/>
    <circle class="d" cx="1120" cy="229" r="4" fill="{T["outt"]}"/><circle class="d d2" cx="1136" cy="229" r="4" fill="{T["outt"]}"/><circle class="d d3" cx="1152" cy="229" r="4" fill="{T["outt"]}"/></g>
  <g id="m2" class="a"><rect x="882" y="212" width="290" height="40" rx="10" fill="{T["outb"]}"/>
    <text x="896" y="237" font-size="15" fill="{T["outt"]}">Yes, it ships today. Tracking below.</text>
    {ticks(1150, 236, T["tick"])}<g id="rd">{ticks(1150, 236, T["blue"])}</g></g>
  {tool("c2", 262, "→ send_text  ✓ read")}
  <g id="m3" class="a"><rect x="764" y="296" width="150" height="40" rx="10" fill="{T["inb"]}" stroke="{T["line"]}"/>
    <text x="778" y="321" font-size="15" fill="{T["int"]}">perfect, thanks!</text></g>
  <text x="764" y="374" font-size="12" fill="{T["muted"]}">ban guard</text>
  <rect x="834" y="365" width="240" height="10" rx="5" fill="{T["chip"]}"/>
  <rect id="bar" class="a" x="834" y="365" width="44" height="10" rx="5" fill="{T["green"]}"/>
  <text x="1084" y="374" font-size="12" fill="{T["muted"]}">3 / 40 new chats</text>
</g>
</svg>
'''


def arch(t):
    T = THEMES[t]
    css = [
        "@keyframes flow{to{stroke-dashoffset:-32}}",
        ".f{stroke-dasharray:6 10;animation:flow 1.2s linear infinite}",
        ".r{animation-direction:reverse}",
        "@keyframes glow{0%,100%{opacity:.25}50%{opacity:.7}}#halo{animation:glow 3s ease-in-out infinite}",
        REDUCE,
    ]
    box = lambda x, y, w, h, title, sub, fill=T["panel"], stroke=T["line"]: (
        f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="12" fill="{fill}" stroke="{stroke}"/>'
        f'<text x="{x + w / 2}" y="{y + h / 2 - 4}" text-anchor="middle" font-size="16" font-weight="600" '
        f'fill="{T["text"]}">{title}</text><text x="{x + w / 2}" y="{y + h / 2 + 16}" text-anchor="middle" '
        f'font-size="12" fill="{T["muted"]}">{sub}</text>')
    pill = lambda x, y, w, label, accent=False: (
        f'<rect x="{x}" y="{y}" width="{w}" height="30" rx="8" fill="{T["wa"] if accent else T["chip"]}" '
        f'stroke="{T["green"] if accent else T["line"]}"/><text x="{x + w / 2}" y="{y + 20}" text-anchor="middle" '
        f'font-size="13" fill="{T["text"]}">{label}</text>')
    path = lambda d, cls="f": (f'<path d="{d}" fill="none" stroke="{T["line"]}" stroke-width="2"/>'
                               f'<path class="{cls}" d="{d}" fill="none" stroke="{T["green"]}" stroke-width="2"/>')
    label = lambda x, y, s: f'<text x="{x}" y="{y}" text-anchor="middle" font-family="{MONO}" font-size="12" fill="{T["muted"]}">{s}</text>'
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 380" width="1280" height="380" font-family="{SANS}" role="img" aria-label="Architecture: AI agents call /mcp and apps call REST; the engine applies opt-out, ban guard and send rules, keeps SQLite state, talks to WhatsApp as a linked device and posts signed webhooks.">
<style>{"".join(css)}</style>
<rect width="1280" height="380" rx="16" fill="{T["bg"]}"/>
{box(40, 70, 250, 90, "Claude · any MCP client", "Streamable HTTP")}
{box(40, 220, 250, 90, "Your app · n8n · curl", "REST + OpenAPI")}
{path("M290 115 C 380 115, 380 150, 460 150")}{label(375, 105, "POST /mcp")}
{path("M290 265 C 380 265, 380 230, 460 230")}{label(375, 292, "/n/{id}/send …")}
<rect id="halo" x="452" y="22" width="396" height="336" rx="20" fill="none" stroke="{T["green"]}" stroke-width="2"/>
<rect x="460" y="30" width="380" height="320" rx="16" fill="{T["panel"]}" stroke="{T["line"]}"/>
<text x="650" y="64" text-anchor="middle" font-size="18" font-weight="700" fill="{T["text"]}">alpha-wa-engine</text>
<text x="650" y="84" text-anchor="middle" font-size="12" fill="{T["muted"]}">one Go binary · many numbers</text>
{pill(484, 104, 160, "MCP · 13 tools", True)}{pill(656, 104, 160, "REST · keys", True)}
{pill(484, 148, 104, "opt-out")}{pill(598, 148, 104, "ban guard")}{pill(712, 148, 104, "send rules")}
{pill(484, 192, 104, "scheduler")}{pill(598, 192, 104, "receipts")}{pill(712, 192, 104, "self-heal")}
{pill(484, 236, 332, "SQLite · inbox · history · keys · snapshots")}
{pill(484, 280, 332, "dashboard · QR linking · /metrics")}
{path("M840 150 L 980 150")}{path("M980 170 L 840 170", "f")}{label(910, 140, "linked device")}
{box(980, 100, 260, 110, "WhatsApp", "your number(s)", T["wa"], T["green"])}
{path("M840 260 C 900 260, 920 290, 980 290")}{label(910, 250, "HMAC webhooks")}
{box(980, 250, 260, 80, "Your webhook URL", "messages · receipts · calls")}
</svg>
'''


def menu(t):
    T = THEMES[t]
    css = [
        ".a{animation-duration:10s;animation-iteration-count:infinite;animation-timing-function:ease-out;"
        "transform-box:fill-box}",
        appear("bub", 18), appear("b1", 22), appear("b2", 25), appear("b3", 28),
        "@keyframes hit{0%,46%{opacity:0}48%{opacity:1}58%,100%{opacity:0}}",
        "@keyframes rip{0%,46%{r:4;opacity:0}47%{r:4;opacity:.9}58%,100%{r:34;opacity:0}}",
        appear("rep", 58), appear("hook", 66),
        "#bub{animation-name:bub}#b1{animation-name:b1}#b2{animation-name:b2}#b3{animation-name:b3}"
        "#hit{animation-name:hit;opacity:0}#rip{animation-name:rip;opacity:0}#rep{animation-name:rep}"
        "#hook{animation-name:hook}",
        "@keyframes flow{to{stroke-dashoffset:-32}}.f{stroke-dasharray:6 10;animation:flow 1.2s linear infinite}",
        REDUCE,
    ]
    key = lambda y, n, label: (f'<rect x="72" y="{y}" width="24" height="24" rx="6" fill="{T["chip"]}" stroke="{T["line"]}"/>'
                               f'<text x="84" y="{y + 17}" text-anchor="middle" font-size="13" font-weight="700" '
                               f'fill="{T["text"]}">{n}</text><text x="108" y="{y + 18}" font-size="17" fill="{T["text"]}">{label}</text>')
    btn = lambda gid, y, label: (f'<g id="{gid}" class="a"><rect x="930" y="{y}" width="286" height="34" rx="9" '
                                 f'fill="{T["inb"]}" stroke="{T["line"]}"/><text x="1073" y="{y + 22}" text-anchor="middle" '
                                 f'font-size="15" font-weight="600" fill="{T["green"]}">↩ {label}</text></g>')
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1280 420" width="1280" height="420" font-family="{SANS}" role="img" aria-label="Tappable menus: the agent sends a plain numbered menu, the customer sees reply buttons, taps one, and the tap comes back as a normal text message.">
<style>{"".join(css)}</style>
<rect width="1280" height="420" rx="16" fill="{T["bg"]}"/>
<rect x="40" y="60" width="560" height="300" rx="16" fill="{T["panel"]}" stroke="{T["line"]}"/>
<text x="72" y="100" font-family="{MONO}" font-size="14" fill="{T["muted"]}">POST /n/shop/send  ·  message:</text>
<text x="72" y="146" font-size="19" font-weight="600" fill="{T["text"]}">Hi! What can we help with?</text>
{key(170, 1, "Website")}{key(206, 2, "WhatsApp agent")}{key(242, 3, "CRM")}
<text x="72" y="320" font-size="14" fill="{T["muted"]}">Plain numbered text in. Reply buttons out.</text>
<text x="72" y="340" font-size="14" fill="{T["muted"]}">If buttons fail, it goes out as the same text.</text>
<path d="M600 210 L 740 210" fill="none" stroke="{T["line"]}" stroke-width="2"/>
<path class="f" d="M600 210 L 740 210" fill="none" stroke="{T["green"]}" stroke-width="2"/>
<text x="670" y="196" text-anchor="middle" font-family="{MONO}" font-size="12" fill="{T["muted"]}">WHATSAPP_MENU=1</text>
<rect x="740" y="30" width="500" height="360" rx="18" fill="{T["panel"]}" stroke="{T["line"]}"/>
<circle cx="776" cy="68" r="16" fill="{T["green"]}"/>
<text x="776" y="73" text-anchor="middle" font-size="14" font-weight="700" fill="#fff">S</text>
<text x="802" y="64" font-size="15" font-weight="600" fill="{T["text"]}">Shop</text>
<text x="802" y="82" font-size="12" fill="{T["muted"]}">+1 555 0100 · customer's phone</text>
<line x1="740" y1="102" x2="1240" y2="102" stroke="{T["line"]}"/>
<g id="bub" class="a"><rect x="930" y="118" width="286" height="44" rx="10" fill="{T["outb"]}"/>
  <text x="946" y="146" font-size="15" fill="{T["outt"]}">Hi! What can we help with?</text></g>
{btn("b1", 168, "Website")}{btn("b2", 206, "WhatsApp agent")}{btn("b3", 244, "CRM")}
<rect id="hit" x="930" y="206" width="286" height="34" rx="9" fill="{T["glow"]}" stroke="{T["green"]}"/>
<circle id="rip" cx="1073" cy="223" r="4" fill="none" stroke="{T["green"]}" stroke-width="3"/>
<g id="rep" class="a"><rect x="764" y="292" width="162" height="40" rx="10" fill="{T["inb"]}" stroke="{T["line"]}"/>
  <text x="778" y="317" font-size="15" fill="{T["int"]}">WhatsApp agent</text></g>
<g id="hook" class="a"><rect x="944" y="300" width="272" height="24" rx="12" fill="{T["chip"]}" stroke="{T["line"]}"/>
  <text x="1080" y="316" text-anchor="middle" font-family="{MONO}" font-size="12" fill="{T["muted"]}">→ text · menuReply · buttons</text></g>
<text x="764" y="368" font-size="12" fill="{T["muted"]}">The tap reaches your app or agent as a normal text message.</text>
</svg>
'''


CARDS = [
    ("guard", "Ban guard", "Warm-up autopilot, spam check,", "ban warning, standby failover"),
    ("receipts", "Delivery + read receipts", "Per message, with webhooks.", "Seen-no-reply vs never arrived"),
    ("schedule", "Scheduled sends", "One-shot, daily or weekly.", "Survives restarts, obeys the guard"),
    ("mcp", "Built-in MCP server", "13 tools for Claude and other", "agents. No extra process"),
    ("heal", "Self-healing", "Finds a deaf socket and reconnects.", "0-100 health score per number"),
    ("multi", "Many numbers, one process", "Live dashboard with QR linking,", "per-number API keys"),
    ("menu", "Tappable menus", "Polls or reply buttons. Taps", "come back as plain text"),
    ("human", "Human in charge", "Owner takeover, approval queue,", "no-code auto-reply"),
    ("history", "Old chats come with it", "Linking imports the last 6 months", "into history, /chats and MCP"),
    ("voice", "Voice notes to text", "Any Whisper-style endpoint.", "Your agent reads what was said"),
]


def card(t, key, title, l1, l2):
    T = THEMES[t]
    g, m, ln = T["green"], T["muted"], T["line"]
    icon = {
        "guard": f'''<path d="M30 92 A40 40 0 0 1 110 92" fill="none" stroke="{T["chip"]}" stroke-width="12" stroke-linecap="round"/>
<path d="M30 92 A40 40 0 0 1 70 52" fill="none" stroke="{g}" stroke-width="12" stroke-linecap="round"/>
<g id="needle"><line x1="70" y1="92" x2="70" y2="58" stroke="{T["text"]}" stroke-width="3" stroke-linecap="round"/></g>
<circle cx="70" cy="92" r="6" fill="{T["text"]}"/>''',
        "receipts": f'''<rect x="22" y="48" width="96" height="44" rx="10" fill="{T["outb"]}"/>
<rect x="34" y="62" width="50" height="6" rx="3" fill="{T["outt"]}" opacity=".6"/><rect x="34" y="74" width="34" height="6" rx="3" fill="{T["outt"]}" opacity=".6"/>
{ticks(92, 76, T["tick"])}<g id="blue">{ticks(92, 76, T["blue"])}</g>''',
        "schedule": f'''<circle cx="70" cy="72" r="38" fill="none" stroke="{ln}" stroke-width="4"/>
<circle cx="70" cy="72" r="38" fill="none" stroke="{g}" stroke-width="4" stroke-dasharray="60 300" stroke-linecap="round" transform="rotate(-90 70 72)"/>
<line x1="70" y1="72" x2="70" y2="50" stroke="{T["text"]}" stroke-width="3" stroke-linecap="round"/>
<g id="hand"><line x1="70" y1="72" x2="90" y2="72" stroke="{g}" stroke-width="3" stroke-linecap="round"/></g>
<circle cx="70" cy="72" r="4" fill="{T["text"]}"/>''',
        "mcp": f'''<text x="70" y="86" text-anchor="middle" font-family="{MONO}" font-size="44" font-weight="700" fill="{T["text"]}">{{ }}</text>
<circle id="ping" cx="70" cy="72" r="8" fill="none" stroke="{g}" stroke-width="2"/>
<circle cx="70" cy="72" r="4" fill="{g}"/>''',
        "heal": f'''<polyline points="18,74 44,74 54,52 66,98 78,44 88,74 122,74" fill="none" stroke="{ln}" stroke-width="3" stroke-linejoin="round"/>
<polyline id="beat" points="18,74 44,74 54,52 66,98 78,44 88,74 122,74" fill="none" stroke="{g}" stroke-width="3" stroke-linejoin="round" stroke-linecap="round" pathLength="100"/>''',
        "multi": "".join(
            f'<g class="ph p{i}"><rect x="{28 + i * 30}" y="{40 + i * 6}" width="40" height="66" rx="8" fill="{T["panel"]}" stroke="{g if i == 2 else ln}" stroke-width="2"/>'
            f'<circle cx="{48 + i * 30}" cy="{96 + i * 6}" r="3" fill="{g}"/></g>' for i in range(3)),
        "menu": "".join(
            f'<rect x="26" y="{38 + i * 24}" width="88" height="18" rx="6" fill="{T["chip"]}" stroke="{ln}"/>'
            f'<rect x="38" y="{45 + i * 24}" width="{44 - i * 8}" height="4" rx="2" fill="{g}"/>' for i in range(3))
            + f'<rect id="pick" x="26" y="62" width="88" height="18" rx="6" fill="{T["glow"]}" stroke="{g}" stroke-width="2"/>'
              f'<circle id="tap" cx="96" cy="71" r="5" fill="{g}"/>',
        "human": f'''<rect x="26" y="56" width="88" height="36" rx="18" fill="{T["chip"]}" stroke="{ln}"/>
<g id="knob"><circle cx="96" cy="74" r="15" fill="{g}"/></g>
<text x="44" y="79" text-anchor="middle" font-size="12" font-weight="700" fill="{T["text"]}">AI</text>
<text x="96" y="79" text-anchor="middle" font-size="12" font-weight="700" fill="{T["text"]}">you</text>''',
        "history": f'<rect x="20" y="52" width="40" height="40" rx="6" fill="{T["chip"]}" stroke="{ln}"/>'
            + "".join(f'<rect x="{26 + (i % 3) * 10}" y="{58 + (i // 3) * 10}" width="8" height="8" rx="1" fill="{T["text"]}"/>'
                      for i in (0, 2, 4, 6, 7, 8))
            + "".join(f'<g class="hb h{i}"><rect x="70" y="{40 + i * 22}" width="{50 - i * 10}" height="16" rx="6" fill="{T["inb"] if i != 1 else T["outb"]}" stroke="{ln}"/></g>'
                      for i in range(3)),
        "voice": "".join(f'<rect class="vb v{i}" x="{24 + i * 14}" y="54" width="8" height="40" rx="4" fill="{g}"/>' for i in range(4))
            + f'<rect x="84" y="62" width="34" height="5" rx="2.5" fill="{T["text"]}" opacity=".7"/>'
              f'<rect id="vt" x="84" y="76" width="26" height="5" rx="2.5" fill="{T["text"]}" opacity=".7"/>',
    }[key]
    css = {
        "guard": "@keyframes sw{0%,100%{transform:rotate(-38deg)}50%{transform:rotate(-12deg)}}"
                 "#needle{transform-origin:70px 92px;transform:rotate(-20deg);animation:sw 3s ease-in-out infinite}",
        "receipts": "@keyframes bl{0%,45%{opacity:0}55%,90%{opacity:1}100%{opacity:0}}#blue{animation:bl 3s infinite}",
        "schedule": "@keyframes spin{to{transform:rotate(360deg)}}#hand{transform-origin:70px 72px;animation:spin 4s linear infinite}",
        "mcp": "@keyframes pg{0%{r:6;opacity:1}100%{r:40;opacity:0}}#ping{animation:pg 2s ease-out infinite;opacity:0}",
        "heal": "@keyframes bt{0%{stroke-dashoffset:100}60%,100%{stroke-dashoffset:0}}#beat{stroke-dasharray:100;animation:bt 2.4s ease-in-out infinite}",
        "multi": "@keyframes up{0%,100%{transform:translateY(0)}50%{transform:translateY(-6px)}}"
                 ".ph{animation:up 2.4s ease-in-out infinite}.p1{animation-delay:.3s}.p2{animation-delay:.6s}",
        "menu": "@keyframes pk{0%,40%{opacity:0}50%,85%{opacity:1}100%{opacity:0}}#pick{animation:pk 3s infinite}"
                "@keyframes tp{0%,35%{r:5;opacity:0}45%{r:5;opacity:1}60%,100%{r:14;opacity:0}}#tap{animation:tp 3s infinite;opacity:0}",
        "human": "@keyframes kn{0%,40%{transform:translateX(-52px)}50%,90%{transform:none}100%{transform:translateX(-52px)}}"
                 "#knob{animation:kn 4s ease-in-out infinite}",
        "history": "@keyframes dr{0%,8%{opacity:0;transform:translateY(-14px)}22%,88%{opacity:1;transform:none}100%{opacity:0}}"
                   ".hb{animation:dr 4s ease-out infinite both}.h1{animation-delay:.4s}.h2{animation-delay:.8s}",
        "voice": "@keyframes vb{0%,100%{transform:scaleY(.35)}50%{transform:scaleY(1)}}"
                 ".vb{transform-box:fill-box;transform-origin:center;animation:vb 1.2s ease-in-out infinite}"
                 ".v1{animation-delay:.2s}.v2{animation-delay:.4s}.v3{animation-delay:.6s}"
                 "@keyframes vt{0%,40%{opacity:0}55%,90%{opacity:.7}100%{opacity:0}}#vt{animation:vt 2.4s infinite}",
    }[key]
    return f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 440 150" width="440" height="150" font-family="{SANS}" role="img" aria-label="{title}: {l1} {l2}">
<style>{css}{REDUCE}</style>
<rect x="1" y="1" width="438" height="148" rx="14" fill="{T["panel"]}" stroke="{ln}"/>
<g transform="translate(0 3)">{icon}</g>
<text x="146" y="62" font-size="19" font-weight="700" fill="{T["text"]}">{title}</text>
<text x="146" y="90" font-size="14" fill="{m}">{l1}</text>
<text x="146" y="110" font-size="14" fill="{m}">{l2}</text>
</svg>
'''


def esc(s):
    return s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def terminal(name, title, lines, aria, width=1000, cycle=16):
    """lines: (kind, text) with kind 'cmd' (typed), 'out' (appears) or 'note' (comment). Always dark."""
    lh, top, cw = 22, 64, 7.8
    h = top + lh * len(lines) + 28
    css = [f".a{{animation-duration:{cycle}s;animation-iteration-count:infinite;animation-fill-mode:both}}"]
    body, t = [], 4.0
    for i, (kind, text) in enumerate(lines):
        y = top + i * lh
        color = {"cmd": "#e6edf3", "out": "#7ee787", "note": "#8b949e"}[kind]
        prefix = '<tspan fill="#25d366">$ </tspan>' if kind == "cmd" else ""
        body.append(f'<text x="24" y="{y}" fill="{color}">{prefix}{esc(text)}</text>')
        if kind == "cmd":
            n = len(text) + 2
            dur = min(n * 0.25, 9.0)
            w = n * cw + 12
            a, b = t, t + dur
            css.append(f"@keyframes k{i}{{0%,{a:.1f}%{{transform:translateX(0)}}{b:.1f}%,100%{{transform:translateX({w:.0f}px)}}}}"
                       f"#k{i}{{animation-name:k{i};animation-timing-function:steps({n},end);transform:translateX({w:.0f}px)}}")
            body.append(f'<rect id="k{i}" class="a" x="20" y="{y - 16}" width="{w:.0f}" height="{lh}" fill="#0d1117"/>')
            t = b + 1.5
        else:
            css.append(f"@keyframes k{i}{{0%,{t:.1f}%{{opacity:0}}{t + 0.6:.1f}%,100%{{opacity:1}}}}"
                       f"#k{i}{{animation-name:k{i}}}")
            body[-1] = body[-1].replace("<text ", f'<text id="k{i}" class="a" ', 1)
            t += 1.0
    assert t < 92, f"{name}: script too long for the loop ({t:.0f}%)"
    css.append("@keyframes cur{50%{opacity:0}}#cur{animation:cur 1s steps(1) infinite}")
    css.append(REDUCE)
    return name, f'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {h}" width="{width}" height="{h}" font-family="{MONO}" font-size="13" role="img" aria-label="{esc(aria)}">
<style>{"".join(css)}</style>
<rect width="{width}" height="{h}" rx="12" fill="#0d1117" stroke="#30363d"/>
<circle cx="22" cy="22" r="6" fill="#ff5f57"/><circle cx="42" cy="22" r="6" fill="#febc2e"/><circle cx="62" cy="22" r="6" fill="#28c840"/>
<text x="{width / 2}" y="27" text-anchor="middle" fill="#8b949e" font-family="{SANS}" font-size="13">{esc(title)}</text>
{"".join(body)}
<rect id="cur" x="24" y="{top + lh * len(lines) - 14}" width="8" height="16" fill="#25d366"/>
</svg>
'''


QUICKSTART = [
    ("cmd", "export TOKEN=$(openssl rand -hex 24) AUTH=\"Authorization: Bearer $TOKEN\""),
    ("cmd", "docker run -d -p 127.0.0.1:3100:3100 -v wa:/data -e ALPHA_WA_ADMIN_TOKEN=$TOKEN ghcr.io/projectalphatech/alpha-wa-engine"),
    ("out", "3f9c1e0b7a2d"),
    ("cmd", "curl -sX PUT localhost:3100/sessions/shop -H \"$AUTH\" -d '{\"session\":\"/data/shop\",\"mode\":\"bot\"}'"),
    ("out", "{\"changed\":true,\"success\":true}"),
    ("note", "# open http://127.0.0.1:3100/dashboard, paste the token, scan the QR once"),
    ("cmd", "curl -s localhost:3100/n/shop/send -H \"$AUTH\" -d '{\"chatId\":\"15557654321@s.whatsapp.net\",\"message\":\"Your order ships today\"}'"),
    ("out", "{\"chatId\":\"15557654321@s.whatsapp.net\",\"messageId\":\"3EB0C4A1F2D9\",\"messageIds\":[\"3EB0C4A1F2D9\"],\"success\":true}"),
    ("cmd", "curl -s 'localhost:3100/n/shop/receipts?limit=1' -H \"$AUTH\""),
    ("out", "[{\"id\":\"3EB0C4A1F2D9\",\"chatId\":\"15557654321@s.whatsapp.net\",\"sentAt\":1764676800,\"deliveredAt\":1764676801,\"readAt\":1764676830,\"playedAt\":null}]"),
]

MCP = [
    ("cmd", "claude mcp add --transport http whatsapp http://127.0.0.1:3100/mcp --header \"$AUTH\""),
    ("out", "Added HTTP MCP server whatsapp"),
    ("cmd", "claude \"Who asked about order 1042 on WhatsApp? Answer them, then remind me tomorrow at 9.\""),
    ("note", "  whatsapp - search_messages (q: \"1042\")"),
    ("out", "  1 match in 15557654321@s.whatsapp.net: \"Hi! Is order #1042 on the way?\""),
    ("note", "  whatsapp - read_chat (chatId: 15557654321@s.whatsapp.net, limit: 10)"),
    ("note", "  whatsapp - send_text (chatId: 15557654321@s.whatsapp.net, message: \"Yes, it ships today...\")"),
    ("out", "  {\"success\":true,\"messageId\":\"3EB0D71C55A0\"}"),
    ("note", "  whatsapp - schedule_send (at: 2026-12-03T09:00:00+02:00, chatId: <your chat>)"),
    ("out", "  Replied to +1 555 765 4321 and scheduled your reminder for 09:00 tomorrow."),
]


def main():
    files = {}
    for t in THEMES:
        files[f"hero-{t}.svg"] = hero(t)
        files[f"arch-{t}.svg"] = arch(t)
        files[f"menu-{t}.svg"] = menu(t)
        for c in CARDS:
            files[f"card-{c[0]}-{t}.svg"] = card(t, *c)
    for name, svg in [terminal("demo-quickstart.svg", "quick start", QUICKSTART,
                               "Terminal: start the Docker image, register a number, scan the QR, send a message and read its receipt.",
                               width=1200),
                      terminal("demo-mcp.svg", "claude + /mcp", MCP,
                               "Terminal: add the engine to Claude Code as an MCP server; Claude searches WhatsApp, reads the chat, replies and schedules a reminder.",
                               width=1000)]:
        files[name] = svg
    for name, svg in files.items():
        with open(os.path.join(OUT, name), "w", encoding="utf-8", newline="\n") as f:
            f.write(svg)
    print(len(files), "files,", sum(len(s) for s in files.values()) // 1024, "KB")


if __name__ == "__main__":
    main()
