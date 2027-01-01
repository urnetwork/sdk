# egress

A one-line local egress for agents with no `ur` (DESIGN-COMPUTE §51.13,
D-AG-20). Signed in with an agent key, it starts an HTTP proxy and a SOCKS5
proxy on localhost whose connections leave through URnetwork.

Three artifacts, one behaviour:

| Artifact | Run it |
| --- | --- |
| `bringyour/egress` on Docker Hub | Not published yet |
| `@urnetwork/egress` on npm | Not published yet |
| `urnetwork` on PyPI | `pip install urnetwork`, then `urnetwork-egress` or `python -m urnetwork_egress` |

They are built from this directory (the Go egress and the Dockerfile here,
the npm package in `npm/`) and from `../python/src/urnetwork_egress/`, a
package of its own beside `urnetwork` that never loads the native SDK.
`conformance/` runs each one against the same fakes, so they can't drift
apart. Each is signed and released through factury (`release/EGRESS.md` in
factury); nothing here publishes.

## The agent key

Make a key in ur.io/app (Account › API keys today; Account › Agent keys once
agent keys ship), or have an agent mint its own. The egress reads it from:

1. `--key-file <path>` or `UR_AGENT_KEY_FILE`;
2. `UR_AGENT_KEY`;
3. the terminal, which asks for it without echoing.

Never from the command line, where process lists and shell history keep it.
The egress refuses a key given as an argument. With Docker, pass
`-e UR_AGENT_KEY` with no value, so `docker` copies it from your environment
rather than from its own command line.

URnetwork's servers hold the key to the locations its proxies may use, its
expiry and its revoke, not the egress: a revoked agent key's proxies end shortly
after. The egress doesn't know those locations, so with a key limited to some of
them, name one with `--location-id`.

## What runs

- HTTP proxy on `127.0.0.1:8080` (`--http`, `UR_EGRESS_HTTP`; empty turns it
  off): web traffic, HTTP and HTTPS through CONNECT.
- SOCKS5 proxy on `127.0.0.1:1080` (`--socks`, `UR_EGRESS_SOCKS`; empty turns
  it off): TCP connections, by address or by host name, the name looked up
  where the connection leaves, as with `socks5h`. No BIND, no UDP.
- `--country <code>` or `--location-id <id>` picks where connections leave;
  without either, any location the network has.

```sh
export UR_AGENT_KEY=…   # or: egress --key-file ~/.config/ur/agent-key
urnetwork-egress --country de
curl -x http://127.0.0.1:8080 https://api.bringyour.com/my-ip-info
curl -x socks5h://127.0.0.1:1080 https://api.bringyour.com/my-ip-info
```

At start the egress creates one hosted HTTPS proxy for the key's network
(`POST /network/auth-client`, as ur.io's Proxies page does) and carries both
local proxies through it; Ctrl-C or SIGTERM removes it. A hosted proxy has no
sealed session to the provider: see
[Hosted proxies](https://ur.io/docs/hosted-proxies). Where an agent can run
URnetwork itself, `ur` and the SDK are the more private path.

For a process supervisor, install `@urnetwork/egress` in the service directory
and launch `./node_modules/.bin/egress` directly. Send SIGTERM to that process
and wait for it to exit. The proxy closes both listeners and removes the hosted
proxy on shutdown. Use `npx` interactively. Signalling only the npm launcher
can leave its child running.

## Beyond localhost

The listeners stay on localhost. Another address needs both `--listen-any`
and a password (`UR_EGRESS_PASSWORD` or `--password-file`); either alone is
refused before anything is created. With a password, the HTTP proxy asks for
it as `Proxy-Authorization: Basic` (any user name) and the SOCKS5 proxy as a
username and password (any user name). The password never leaves the egress.

Docker Desktop on macOS and Windows can't reach a container's own localhost,
so publish the ports to the host's loopback and give the container a
password:

```sh
UR_EGRESS_PASSWORD=$(openssl rand -hex 16) docker run \
  -e UR_AGENT_KEY -e UR_EGRESS_PASSWORD \
  -p 127.0.0.1:8080:8080 -p 127.0.0.1:1080:1080 \
  bringyour/egress --http 0.0.0.0:8080 --socks 0.0.0.0:1080 --listen-any
```

## Verify a release

Each release carries `SHA256SUMS`, `SHA256SUMS.sig` and `SHA256SUMS.sigs`,
made by factury with URnetwork's update keys, as the apps' releases are. With
OpenSSL 3, and the update key's base64 Ed25519 public key in `$UPDATE_KEY`:

```sh
# the update key as PEM
printf '302a300506032b6570032100%s' "$(printf %s "$UPDATE_KEY" | openssl base64 -d -A | xxd -p -c 64)" |
  xxd -r -p | openssl pkey -pubin -inform DER -out urnetwork-update-ed25519.pem

# the release's sums, signed
openssl base64 -d -A -in SHA256SUMS.sig -out SHA256SUMS.sig.bin
openssl pkeyutl -verify -pubin -inkey urnetwork-update-ed25519.pem -rawin \
  -in SHA256SUMS -sigfile SHA256SUMS.sig.bin

# the npm package and the wheel: their hashes are in the sums
npm pack @urnetwork/egress@<version> && shasum -a 256 -c --ignore-missing SHA256SUMS
pip download --no-deps urnetwork==<version> && shasum -a 256 -c --ignore-missing SHA256SUMS

# the image: pull it by the digest the sums list, never by tag alone
docker pull bringyour/egress@sha256:$(awk '$2 == "bringyour-egress-<version>.index.json" {print $1}' SHA256SUMS)
```

A file whose hash differs, or sums whose signature doesn't verify, is refused.
`verify-test.sh` runs these steps with a throwaway key and a registry on
127.0.0.1, tampered artifacts included.

## Tests

```sh
go test ./...                                  # the Go egress, on fakes
(cd npm && npm test)                           # the npm package's own checks
./test-artifacts.sh                            # each artifact against conformance/
NPM_TGZ=… WHEEL=… ./verify-test.sh             # the release verify steps, throwaway key
```
