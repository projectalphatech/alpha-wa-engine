# Running it

## Docker

```sh
echo "ALPHA_WA_ADMIN_TOKEN=$(openssl rand -hex 24)" > .env
docker compose up -d        # uses docker-compose.yml from this repo
```

- Images: `ghcr.io/projectalphatech/alpha-wa-engine:<version>` (distroless, version without the `v`, like `:0.5.0-rc.1`) and `:<version>-ffmpeg` (adds ffmpeg for stickers, GIFs and voice-note waveforms). linux/amd64 and linux/arm64.
- Data lives in the `/data` volume: `sessions.json` and one folder per number with its `engine.db`.
- The port is published on `127.0.0.1` only. Put a reverse proxy with TLS in front if other machines need it.

## Binary

Release binaries for linux, macOS and Windows are on the [releases page](https://github.com/projectalphatech/alpha-wa-engine/releases), with `SHA256SUMS`. Or build:

```sh
go build -o alpha-wa-engine .
```

`alpha-wa-engine.service` is an example systemd unit for manager mode.

## Verifying a release

From the first release after v0.5.0, releases are signed keyless with [cosign](https://docs.sigstore.dev/) by the release workflow, and each one ships an SPDX SBOM (`alpha-wa-engine.spdx.json`). Images also carry a BuildKit SBOM and provenance.

```sh
ID='^https://github.com/projectalphatech/alpha-wa-engine/\.github/workflows/release\.yml@refs/tags/v'
ISSUER=https://token.actions.githubusercontent.com

# Binaries: check the signature on SHA256SUMS, then the files against it.
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp "$ID" --certificate-oidc-issuer "$ISSUER"
sha256sum -c SHA256SUMS --ignore-missing

# Images.
cosign verify ghcr.io/projectalphatech/alpha-wa-engine:<version> \
  --certificate-identity-regexp "$ID" --certificate-oidc-issuer "$ISSUER"
```

## Linking a number

- Manager: open `http://127.0.0.1:3100/dashboard`, paste the admin token and scan the QR (WhatsApp > Linked devices > Link a device). Over SSH: `ssh -L 3100:127.0.0.1:3100 your-server` first.
- Or ask for an 8-digit code: `POST /sessions/{id}/pair {"phone":"15551234567"}`.
- Single mode: `./alpha-wa-engine --pair-only --session ./session` prints the QR in the terminal.

The login lives in `<session>/engine.db`. Anyone with that file can use the number: keep it private.

## Health score and snapshots

- `health` 0–100 in `/sessions` and the dashboard: minus 4 per disconnect in 24 h (max 40), minus 10 per undelivered chat (max 30), minus 20 after a self-heal in 24 h, minus 50 after a temporary ban in 7 days, minus 20 when not connected. Logged out is 0.
- Daily snapshot `<session>/snapshots/engine-YYYY-MM-DD.db`, last 7 kept. A snapshot holds the login.
- To restore: stop the engine, copy the snapshot over `engine.db`, delete `engine.db-wal` and `engine.db-shm`.
- Delivery tracking: every sent message is kept 30 days with delivered, read and played times. Alert `undelivered`: 3 or more chats still not delivered 10 minutes after sending while connected.

## Under Hermes

The engine started as a drop-in for the Node/Baileys bridge of [Hermes](https://github.com/NousResearch/hermes-agent). Point Hermes' WhatsApp bridge script at `shim.js`:

- `shim.js` starts `alpha-wa-engine` from the same folder (or `$ALPHA_WA_ENGINE`) with Hermes' arguments. Hermes' stale-bridge check passes, and stopping the gateway stops the engine.
- With `ALPHA_WA_MANAGER=http://127.0.0.1:3100` (and the admin token) in the gateway's env, the shim registers the profile with the manager instead. Restarting Hermes then leaves WhatsApp connected.
- The shim forwards the `WHATSAPP_*` keys.
- The engine never reads or changes Baileys files in the session folder, so going back is just switching the bridge script back.

## Build, test, release

```sh
go vet ./ && go test ./ -count=1
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o alpha-wa-engine-linux-arm64 .
```

- CI runs vet and tests on every push and PR, builds the Docker image and checks that it starts.
- A `v*` tag builds release binaries and pushes the images, signs both with cosign and attaches an SBOM. A tag with `-` (like `v0.5.0-rc.1`) is a pre-release and does not move `latest`.
- README animations: edit and run `python docs/assets/make.py`.
