//go:build !ios_extension && !js && (!ios || macos) && !android

package sdk

// Opening a file link on a computer: a socket session of the daemon's, which holds the listener to the link's device
// before anything is sent, as `ur share get` has it. The file is written here, as the person's own.

import (
	"context"
	"io"
	"os"

	"github.com/urnetwork/sidecar"
)

func sidecarDaemonGetFileLink(ctx context.Context, settings *SidecarSettings, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) error {
	socketPath, err := sidecarDaemonSocketPath(settings)
	if err != nil {
		return err
	}
	chunkByteCount := sidecar.DefaultSidecarSettings().Sockets.Share.ChunkByteCount
	return sidecar.GetShare(ctx, link, path, chunkByteCount, progress, func(ctx context.Context) (io.ReadWriter, func(), error) {
		client, err := sidecar.DialDaemon(ctx, socketPath, &sidecar.DaemonHello{
			Mode: sidecar.DaemonModeSocket, Version: sidecar.Version, Pid: int64(os.Getpid()), Socket: link.Address(), SocketSidecarId: &link.SidecarId,
		})
		if err != nil {
			return nil, nil, errSidecarRemoteOffline
		}
		// the daemon answers once its dial has ended, which a person may not wait for
		stop := context.AfterFunc(ctx, func() { client.Close() })
		defer stop()
		stream := client.Stream()
		if err := sidecar.ReadDaemonSocketSessionAnswer(stream, int(sidecar.DefaultDaemonClientSettings().HelloByteCount)); err != nil {
			client.Close()
			return nil, nil, err
		}
		return stream, func() { client.Close() }, nil
	})
}
