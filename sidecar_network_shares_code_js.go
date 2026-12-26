//go:build !ios_extension && js && sidecar_page

package sdk

// ur.io's page gets no code: its script holds no secret, and the key origin's own frame shows it (InviteCode).
const sidecarNetworkShareCodeInSnapshot = false
