# @urnetwork/egress

An HTTP proxy and a SOCKS5 proxy on localhost whose connections leave through
URnetwork, signed in with an agent key. Node's standard library only.

```sh
export UR_AGENT_KEY=…            # or --key-file <path>; never on the command line
npx @urnetwork/egress            # HTTP on 127.0.0.1:8080, SOCKS5 on 127.0.0.1:1080
npx @urnetwork/egress --country de
curl -x socks5h://127.0.0.1:1080 https://api.bringyour.com/my-ip-info
```

The listeners stay on localhost unless `--listen-any` is given and a password
is set (`UR_EGRESS_PASSWORD` or `--password-file`). Ctrl-C removes the hosted
proxy the egress created.

The same egress ships as `bringyour/egress` on Docker Hub and in the pip
package `urnetwork` (`urnetwork-egress`). Options, the hosted proxy it
uses and how to verify a release:
[egress/README.md](https://github.com/urnetwork/sdk/tree/main/egress#readme).

For a process supervisor, install `@urnetwork/egress` in the service directory
and launch `./node_modules/.bin/egress` directly. Send SIGTERM to that process
and wait for it to exit. The proxy closes both listeners and removes the hosted
proxy on shutdown. Use `npx` interactively. Signalling only the npm launcher
can leave its child running.
