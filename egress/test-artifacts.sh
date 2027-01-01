#!/usr/bin/env zsh
# AGENT-24 steps 1 and 2 for each artifact, built locally: the Go binary, the
# Docker image bringyour/egress:dev, the npm package (packed and installed,
# checked with npx and run directly) and the pip package's egress (from source, or from a wheel with
# WHEEL=<path>). Each runs against conformance/'s fakes. Nothing is pushed or
# published.
#
#   ./test-artifacts.sh            # every artifact
#   ONLY=go,npm ./test-artifacts.sh
set -euo pipefail
here=${0:A:h}
cd "$here"
only=${ONLY:-go,docker,npm,pip}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/conformance" ./conformance
c="$work/conformance"
want() { [[ ",$only," == *",$1,"* ]] }

if want go; then
  go build -o "$work/egress" .
  "$c" --name go -- "$work/egress" --http 127.0.0.1:{http} --socks 127.0.0.1:{socks}
  "$c" --name go --password pw -- "$work/egress" --http 0.0.0.0:{http} --socks 0.0.0.0:{socks} --listen-any
  "$c" --name go --expect-refusal -- "$work/egress" --http 0.0.0.0:{http}
  "$c" --name go --expect-refusal --password pw -- "$work/egress" --socks 0.0.0.0:{socks}
fi

if want docker; then
  docker build -q -t bringyour/egress:dev . > /dev/null
  # Docker Desktop can't reach a container's own localhost, so the container
  # listens on its 0.0.0.0 with a password, published on the host's loopback
  "$c" --name docker --upstream-host host.docker.internal --password pw -- \
    docker run --rm -e UR_AGENT_KEY -e UR_API_URL -e UR_EGRESS_PASSWORD -e UR_EGRESS_CA_FILE=/ca/ca.pem \
    -v {cadir}:/ca:ro -p 127.0.0.1:{http}:8080 -p 127.0.0.1:{socks}:1080 \
    bringyour/egress:dev --http 0.0.0.0:8080 --socks 0.0.0.0:1080 --listen-any
  "$c" --name docker --upstream-host host.docker.internal --expect-refusal -- \
    docker run --rm -e UR_AGENT_KEY -e UR_API_URL bringyour/egress:dev --http 0.0.0.0:8080
  # with no flags it keeps to the container's localhost: a published port reaches nothing
  "$c" --name docker --upstream-host host.docker.internal --expect-unreachable -- \
    docker run --rm -e UR_AGENT_KEY -e UR_API_URL -e UR_EGRESS_CA_FILE=/ca/ca.pem -v {cadir}:/ca:ro \
    -p 127.0.0.1:{http}:8080 -p 127.0.0.1:{socks}:1080 bringyour/egress:dev
fi

if want npm; then
  (cd npm && npm test --silent)
  (cd npm && npm pack --silent --pack-destination "$work" > /dev/null && rm -f LICENSE)
  mkdir "$work/npm-install"
  (cd "$work/npm-install" && npm init -y > /dev/null && npm install --silent --no-audit --no-fund "$work"/urnetwork-egress-*.tgz)
  (
    cd "$work/npm-install"
    # Check interactive resolution separately. A supervisor must send the
    # shutdown signal to the actual proxy, without an npm process in between.
    version=$(node -p "require('./node_modules/@urnetwork/egress/package.json').version")
    npx --no-install egress --version 2>&1 | grep -Fx "urnetwork-egress $version"
    "$c" --name npm -- ./node_modules/.bin/egress --http 127.0.0.1:{http} --socks 127.0.0.1:{socks}
    "$c" --name npm --password pw -- ./node_modules/.bin/egress --http 0.0.0.0:{http} --socks 0.0.0.0:{socks} --listen-any
    "$c" --name npm --expect-refusal -- ./node_modules/.bin/egress --socks 0.0.0.0:{socks}
  )
fi

if want pip; then
  python3 -m unittest discover -s ../python/tests -p 'test_egress.py' -q
  if [[ -n ${WHEEL:-} ]]; then
    python3 -m venv "$work/venv"
    # Match the release coordinate using only the supplied artifact.
    wheel=${WHEEL:A}
    version=${wheel:t}
    version=${version#urnetwork-}
    version=${WHEEL_VERSION:-${version%%-*}}
    mkdir "$work/wheels"
    cp "$wheel" "$work/wheels/"
    "$work/venv/bin/pip" install -q --no-index --no-deps --find-links "$work/wheels" "urnetwork==$version"
    "$work/venv/bin/python" -I - "$version" <<'PYTHON'
from importlib.metadata import distribution
import sys

project = distribution("urnetwork")
if (project.metadata["Name"], project.version) != ("urnetwork", sys.argv[1]):
    sys.exit("the installed wheel does not match the release project and version")
PYTHON
    run=("$work/venv/bin/urnetwork-egress")
  else
    [[ -z ${WHEEL_VERSION:-} ]] || { print -u2 "WHEEL_VERSION requires WHEEL"; exit 1; }
    run=(env PYTHONPATH="$here/../python/src" python3 -m urnetwork_egress)
  fi
  "$c" --name pip -- $run --http 127.0.0.1:{http} --socks 127.0.0.1:{socks}
  "$c" --name pip --password pw -- $run --http 0.0.0.0:{http} --socks 0.0.0.0:{socks} --listen-any
  "$c" --name pip --expect-refusal -- $run --http 0.0.0.0:{http}
fi
