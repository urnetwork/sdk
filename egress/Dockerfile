# bringyour/egress: the one-line local egress for agents (DESIGN-COMPUTE §51.13).
#
#   docker build -t bringyour/egress:dev .
#
# Releases are built, signed and pushed by factury (release/EGRESS.md); never
# push from a workstation.

# golang:1.27.5-bookworm, pinned by digest
FROM golang@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
ARG VERSION=0.0.0-dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o /egress .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /egress /egress
USER 65532:65532
EXPOSE 8080 1080
ENTRYPOINT ["/egress"]
