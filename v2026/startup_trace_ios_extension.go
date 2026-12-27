//go:build ios_extension && !android

// The startup trace's host (startup_trace.go), in the reduced ios_extension
// binding only: neither the app's binding, Android's nor the c abi carries it.
package sdk

// What only the extension's host gives the startup trace: its footprint, read
// every sample, and its own log (os_log), which a live capture of the device
// reads and which outlives a process killed before glog writes its files.
type ExtensionStartupTraceHost interface {
	// TASK_VM_INFO phys_footprint now, -1 when unavailable. Called from the
	// trace's goroutine during a trace, every 50 ms and every 20 ms in the 2 s
	// after tunnel-started, and from inside the host's own
	// RecordExtensionMemorySample calls: it must be cheap, take no lock held
	// across one, and not call back into the sdk.
	PhysicalFootprintByteCount() int64
	// One [memory] line of the trace (event=startup-trace, startup-census,
	// startup-census-groups, repeat-start) for the host's own log, at a level
	// a live capture shows without asking for more (os_log's default level,
	// Logger.notice). Called from the trace's goroutine, and from the caller
	// of StartExtensionMemoryReport; it must not call back into the sdk.
	MemoryLogLine(line string)
}

// SetExtensionStartupTraceHost gives the startup trace the host's footprint
// and log. Call once per process, after SetLogDirForProcess and before
// StartExtensionMemoryReport, so the repeat-start line it may write reaches
// the host's log. A nil host stops both.
func SetExtensionStartupTraceHost(host ExtensionStartupTraceHost) {
	tracer := processStartupTracer()
	if host == nil {
		tracer.host.Store(nil)
		return
	}
	tracer.host.Store(&startupTraceHost{
		footprint: host.PhysicalFootprintByteCount,
		log:       host.MemoryLogLine,
	})
}
