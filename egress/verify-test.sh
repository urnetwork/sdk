#!/usr/bin/env zsh
# AGENT-24 step 3, with a throwaway key: README's "Verify a release" steps
# accept a release signed as factury signs one (SHA256SUMS, and SHA256SUMS.sig,
# the base64 Ed25519 signature of its exact bytes) and refuse a tampered one.
#
#   NPM_TGZ=<urnetwork-egress-*.tgz> WHEEL=<urnetwork_sdk-*.whl> ./verify-test.sh
#
# The image goes only to a registry this script runs on 127.0.0.1 (registry:2),
# never to Docker Hub. No production key is used or read.
set -euo pipefail
here=${0:A:h}
: ${NPM_TGZ:?the packed npm package} ${WHEEL:?the built wheel}
image=${IMAGE:-bringyour/egress:dev}
port=${REGISTRY_PORT:-5055}
reg=127.0.0.1:$port
work=$(mktemp -d)
cleanup() {
  docker rm -f egress-verify-registry > /dev/null 2>&1 || true
  docker image ls --digests --format '{{.Repository}} {{.ID}}' | awk -v r="$reg/" 'index($1, r) == 1 {print $2}' |
    sort -u | xargs docker rmi -f > /dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
pass() { print "PASS verify: $*" }
fail() { print -u2 "FAIL verify: $*"; exit 1 }

# the throwaway release key, published the way factury pins its update key:
# base64 of the raw 32-byte Ed25519 public key
openssl genpkey -algorithm ed25519 -out "$work/release.key"
pub_b64=$(openssl pkey -in "$work/release.key" -pubout -outform DER | tail -c 32 | openssl base64 -A)

# README: the PEM a user derives from the published base64 key
printf '302a300506032b6570032100%s' "$(print -n "$pub_b64" | openssl base64 -d -A | xxd -p -c 64)" |
  xxd -r -p | openssl pkey -pubin -inform DER -out "$work/urnetwork-update-ed25519.pem"

# a release: the npm package, the wheel and the image's index, by digest
mkdir "$work/rel"
cp "$NPM_TGZ" "$WHEEL" "$work/rel/"
docker run -d --rm --name egress-verify-registry -p "$reg:5000" registry:2 > /dev/null
for i in {1..50}; do curl -fsS "http://$reg/v2/" > /dev/null 2>&1 && break; sleep 0.2; done
docker tag "$image" "$reg/bringyour/egress:test"
docker push -q "$reg/bringyour/egress:test" > /dev/null
digest=$(docker buildx imagetools inspect "$reg/bringyour/egress:test" --format '{{json .Manifest}}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"].split(":")[1])')
accept='application/vnd.oci.image.index.v1+json,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.list.v2+json,application/vnd.docker.distribution.manifest.v2+json'
curl -fsS -H "Accept: $accept" "http://$reg/v2/bringyour/egress/manifests/sha256:$digest" -o "$work/rel/bringyour-egress-test.index.json"
[[ $(shasum -a 256 "$work/rel/bringyour-egress-test.index.json" | cut -d' ' -f1) == "$digest" ]] ||
  fail "the index file's hash is not the image's digest"
(cd "$work/rel" && shasum -a 256 -- *(on) > ../SHA256SUMS && mv ../SHA256SUMS .)
# factury's SHA256SUMS.sig: base64 of the Ed25519 signature of the exact bytes, and a newline
openssl pkeyutl -sign -inkey "$work/release.key" -rawin -in "$work/rel/SHA256SUMS" -out "$work/sig.bin"
{ openssl base64 -A -in "$work/sig.bin"; print } > "$work/rel/SHA256SUMS.sig"

# README's steps, run in the release's directory
verify_sums() {
  openssl base64 -d -A -in SHA256SUMS.sig -out SHA256SUMS.sig.bin &&
    openssl pkeyutl -verify -pubin -inkey "$work/urnetwork-update-ed25519.pem" -rawin \
      -in SHA256SUMS -sigfile SHA256SUMS.sig.bin > /dev/null 2>&1
}
image_digest() { awk '$2 == "bringyour-egress-test.index.json" {print $1}' SHA256SUMS }
cd "$work/rel"

verify_sums || fail "a signed release did not verify"
shasum -a 256 -c --quiet SHA256SUMS || fail "the artifacts' hashes did not match"
docker pull -q "$reg/bringyour/egress@sha256:$(image_digest)" > /dev/null || fail "the signed image did not pull by digest"
pass "a signed release verifies: the sums' signature, the npm package, the wheel, and the image pulled by its signed digest"

# a tampered artifact
cp "$(basename "$NPM_TGZ")" "$work/npm.orig"
print -n x >> "$(basename "$NPM_TGZ")"
if shasum -a 256 -c --quiet SHA256SUMS > /dev/null 2>&1; then fail "a tampered npm package passed"; fi
cp "$work/npm.orig" "$(basename "$NPM_TGZ")"
pass "a tampered npm package is refused"

# tampered sums: the signature no longer verifies
cp SHA256SUMS "$work/sums.orig"
sed -i '' '1s/^./0/;1s/^0\(.\)/f\1/' SHA256SUMS
if verify_sums; then fail "tampered sums verified"; fi
cp "$work/sums.orig" SHA256SUMS
# a signature by another key
openssl genpkey -algorithm ed25519 -out "$work/other.key"
openssl pkeyutl -sign -inkey "$work/other.key" -rawin -in SHA256SUMS -out "$work/other.bin"
cp SHA256SUMS.sig "$work/sig.orig"
{ openssl base64 -A -in "$work/other.bin"; print } > SHA256SUMS.sig
if verify_sums; then fail "a signature by another key verified"; fi
cp "$work/sig.orig" SHA256SUMS.sig
verify_sums || fail "the restored release did not verify"
pass "tampered sums, and sums signed by another key, are refused"

# a tampered image under the same tag: the tag moves, the signed digest doesn't
signed_id=$(docker image inspect --format '{{.Id}}' "$reg/bringyour/egress@sha256:$(image_digest)")
print "FROM $image\nLABEL tampered=1" | docker build -q -t "$reg/bringyour/egress:test" - > /dev/null
docker push -q "$reg/bringyour/egress:test" > /dev/null
tag_digest=$(docker buildx imagetools inspect "$reg/bringyour/egress:test" --format '{{json .Manifest}}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"].split(":")[1])')
[[ $tag_digest != "$(image_digest)" ]] || fail "the tampered image has the signed digest"
docker rmi -f "$reg/bringyour/egress@sha256:$(image_digest)" > /dev/null 2>&1 || true
docker pull -q "$reg/bringyour/egress@sha256:$(image_digest)" > /dev/null
pulled_id=$(docker image inspect --format '{{.Id}}' "$reg/bringyour/egress@sha256:$(image_digest)")
[[ $pulled_id == "$signed_id" ]] || fail "pulling the signed digest gave another image"
pass "a tampered image under the tag has another digest; pulling the signed digest gets the signed image"
