// Many files of one store made durable at one sync (QD-1837), as the VPN component's forwarding
// store writes a head's signing keys: each file's data is handed toward the drive as the file is written (Member),
// before its rename, and one Sync of the store's directory then makes every file and rename under it durable, whichever
// process wrote them.
//
//	darwin (iOS, macOS)  Member is fsync(2), which hands the file's data to the drive but leaves it in the drive's
//	                     cache; Sync is fsync(2) on each directory directly under the store's, then one F_FULLFSYNC of
//	                     the store's own, which flushes the drive's cache
//	Linux, Android       Member does nothing; Sync is one syncfs(2) of the store's filesystem, or sync(2) where the
//	                     kernel has no syncfs
//	Windows              Member is FlushFileBuffers; Sync does nothing, Windows directories not being flushed here
//	elsewhere            Member is fsync(2); Sync is fsync(2) on each directory directly under the store's and on its own
//
// A store's names are one segment or two, so the directories directly under its own are all it has. Errors carry the
// paths os gives them; the caller strips them.
package storesync
