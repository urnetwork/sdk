#!/usr/bin/env node
// npx @urnetwork/egress: an HTTP and a SOCKS5 proxy on localhost, leaving
// through URnetwork, signed in with an agent key from UR_AGENT_KEY, a file or
// the terminal.
import { main } from "./egress.js";

main(process.argv.slice(2)).then((code) => process.exit(code));
