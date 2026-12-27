package sdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// One exit's address each, inside the synthetic speed range and never the
// probe source.
func TestSpeedDownloadAddress(t *testing.T) {
	cases := []struct {
		index int
		want  string
		ok    bool
	}{
		{index: 0, want: "198.18.1.1", ok: true},
		{index: 253, want: "198.18.1.254", ok: true},
		{index: 254, want: "198.18.2.1", ok: true},
		{index: 254*254 - 1, want: "198.18.254.254", ok: true},
		{index: 254 * 254, ok: false},
		{index: -1, ok: false},
	}
	for _, c := range cases {
		address, ok := speedDownloadAddress(c.index)
		if ok != c.ok || (ok && address.String() != c.want) {
			t.Errorf("%d: %s %t, want %s %t", c.index, address, ok, c.want, c.ok)
		}
	}
}

// A synthetic speed server on the far end of conn: reads the request, then
// answers with status, the headers and the body in chunks.
func testingSpeedServer(t *testing.T, conn net.Conn, status string, contentLength int, chunks []int, requests chan<- string) {
	t.Helper()
	go func() {
		defer conn.Close()
		buffer := make([]byte, 1024)
		n, _ := conn.Read(buffer)
		requests <- string(buffer[:n])
		header := fmt.Sprintf("HTTP/1.1 %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", status, contentLength)
		if _, err := io.WriteString(conn, header); err != nil {
			return
		}
		for _, chunk := range chunks {
			if _, err := conn.Write(make([]byte, chunk)); err != nil {
				return
			}
		}
	}()
}

// A clock that moves a fixed step on every read of it.
func testingStepClock(step time.Duration) func() time.Time {
	now := time.Unix(1_700_000_000, 0)
	return func() time.Time {
		now = now.Add(step)
		return now
	}
}

// The speed is the body after its first read over the time from that read to
// the last, against the size the request asked for.
func TestMeasureSpeedDownload(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	requests := make(chan string, 1)
	// net.Pipe hands each 32 KiB write to one 32 KiB read; the clock steps
	// 100 ms per read, so the three chunks after the first arrive over 300 ms
	chunk := 32 * 1024
	testingSpeedServer(t, server, "200 OK", 4*chunk, []int{chunk, chunk, chunk, chunk}, requests)
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = int64(4 * chunk)
	settings.ReadDuration = 0
	settings.MinByteCount = 1
	reads := []int64{}
	firstReadTimes := map[time.Time]bool{}
	onRead := func(bodyByteCount int64, firstReadTime time.Time) {
		reads = append(reads, bodyByteCount)
		firstReadTimes[firstReadTime] = true
	}
	bytesPerSecond, byteCount, err := measureSpeedDownload(client, settings, testingStepClock(100*time.Millisecond), onRead)
	if err != nil {
		t.Fatal(err)
	}
	// every read is heard with the body so far, the first read's bytes too,
	// and the one time of the first read
	if !slices.Equal(reads, []int64{int64(chunk), int64(2 * chunk), int64(3 * chunk), int64(4 * chunk)}) || len(firstReadTimes) != 1 {
		t.Fatalf("heard reads %v first read times %d", reads, len(firstReadTimes))
	}
	if request := <-requests; !strings.HasPrefix(request, fmt.Sprintf("GET /download/%d HTTP/1.1\r\n", 4*chunk)) {
		t.Fatalf("asked %q", request)
	}
	if byteCount != int64(3*chunk) {
		t.Fatalf("counted %d bytes", byteCount)
	}
	if want := float64(3*chunk) / 0.3; bytesPerSecond < want*0.999 || want*1.001 < bytesPerSecond {
		t.Fatalf("%v bytes per second, want %v", bytesPerSecond, want)
	}
}

// A refused or empty download measures nothing.
func TestMeasureSpeedDownloadRefusals(t *testing.T) {
	settings := defaultSpeedDownloadSettings()
	settings.MinByteCount = 64 * 1024

	client, server := net.Pipe()
	// one request from each server
	requests := make(chan string, 2)
	testingSpeedServer(t, server, "403 Forbidden", 0, nil, requests)
	if _, _, err := measureSpeedDownload(client, settings, testingStepClock(time.Millisecond), nil); err == nil {
		t.Fatal("a refused download measured")
	}
	client.Close()

	client, server = net.Pipe()
	testingSpeedServer(t, server, "200 OK", 1024, []int{512, 512}, requests)
	if _, _, err := measureSpeedDownload(client, settings, testingStepClock(time.Millisecond), nil); err == nil {
		t.Fatal("a download under the least that measures measured")
	}
	client.Close()

	if _, _, err := measureSpeedDownload(&net.TCPConn{}, &speedDownloadSettings{}, time.Now, nil); err == nil ||
		errors.Is(err, io.EOF) {
		t.Fatalf("a download of nothing: %v", err)
	}
}

// Each exit with a provider that answered a ping downloads at its own
// address, pinned to its provider for the whole download and unpinned after;
// an exit whose download fails has no speed.
func TestSpeedDownloadExits(t *testing.T) {
	fast, unanswered, refused := connect.NewId(), connect.NewId(), connect.NewId()
	measurements := []*connect.ExitMeasurement{
		{ProviderClientId: fast, SampleCount: 5},
		{ProviderClientId: unanswered, SampleCount: 0, LostCount: 5},
		{ProviderClientId: connect.Id{}, SampleCount: 5},
		{ProviderClientId: refused, SampleCount: 5},
	}
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = 4 * 32 * 1024
	settings.ReadDuration = 0
	settings.MinByteCount = 1

	type pinRecord struct {
		destination      netip.Addr
		providerClientId connect.Id
	}
	pinned := map[netip.Addr]connect.Id{}
	pins := []pinRecord{}
	pin := func(destination netip.Addr, providerClientId connect.Id) func() {
		pinned[destination] = providerClientId
		pins = append(pins, pinRecord{destination, providerClientId})
		return func() {
			delete(pinned, destination)
		}
	}
	dialed := []string{}
	requests := make(chan string, 4)
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		dialed = append(dialed, address)
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if port != "8080" {
			t.Errorf("dialed port %s", port)
		}
		destination := netip.MustParseAddr(host)
		providerClientId, ok := pinned[destination]
		if !ok {
			t.Fatalf("dialed %s unpinned", address)
		}
		client, server := net.Pipe()
		if providerClientId == refused {
			testingSpeedServer(t, server, "403 Forbidden", 0, nil, requests)
		} else {
			chunk := 32 * 1024
			testingSpeedServer(t, server, "200 OK", 4*chunk, []int{chunk, chunk, chunk, chunk}, requests)
		}
		return client, nil
	}

	speeds := speedDownloadExits(context.Background(), measurements, pin, dial, settings, testingStepClock(100*time.Millisecond), nil, nil, nil, nil)
	// three counted chunks over three steps of the clock
	if want := float64(3*32*1024) / 0.3; len(speeds) != 1 || speeds[fast] < want*0.999 || want*1.001 < speeds[fast] {
		t.Fatalf("speeds %v, want %v for the first exit", speeds, want)
	}
	// the exits keep their places: the first exit's address and the fourth's
	want := []pinRecord{
		{netip.MustParseAddr("198.18.1.1"), fast},
		{netip.MustParseAddr("198.18.1.4"), refused},
	}
	if !slices.Equal(pins, want) {
		t.Fatalf("pinned %v, want %v", pins, want)
	}
	if !slices.Equal(dialed, []string{"198.18.1.1:8080", "198.18.1.4:8080"}) {
		t.Fatalf("dialed %v", dialed)
	}
	if len(pinned) != 0 {
		t.Fatalf("pins outlived their downloads: %v", pinned)
	}

	// a pass whose time is up downloads nothing more
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pins = nil
	if speeds := speedDownloadExits(ctx, measurements, pin, dial, settings, time.Now, nil, nil, nil, nil); len(speeds) != 0 || len(pins) != 0 {
		t.Fatalf("a done pass downloaded: %v %v", speeds, pins)
	}
}

// The pass's sockets download through the remote route, and closing them
// closes their TUN and releases them from the device's end.
func TestSpeedDownloadSocketsDownloadThroughTheRemoteRoute(t *testing.T) {
	network := newSocketTestNetwork(t)
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = 256 * 1024
	settings.MinByteCount = 1

	// the synthetic speed server's answer, on the test network's peer
	listener, err := network.peer.ListenTCP(&net.TCPAddr{IP: network.ip(false), Port: settings.Port})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	requests := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buffer := make([]byte, 1024)
		n, _ := conn.Read(buffer)
		requests <- string(buffer[:n])
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", settings.ByteCount)
		_, _ = conn.Write(make([]byte, settings.ByteCount))
	}()

	sockets := network.device.newSpeedDownloadSockets()
	t.Cleanup(sockets.close)
	pinCount := 0
	pin := func(netip.Addr) func() {
		pinCount += 1
		return func() { pinCount -= 1 }
	}
	address, _ := netip.AddrFromSlice(network.ip(false))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sentBefore := network.nat.packets.Load()
	speed, err := speedDownload(ctx, pin, sockets.dial, address, settings, settings.ConnectTimeout, time.Now, nil)
	if err != nil || speed <= 0 {
		t.Fatalf("speed %v: %v", speed, err)
	}
	if request := <-requests; !strings.HasPrefix(request, fmt.Sprintf("GET /download/%d HTTP/1.1\r\n", settings.ByteCount)) {
		t.Fatalf("asked %q", request)
	}
	if pinCount != 0 {
		t.Fatalf("%d pins outlived the download", pinCount)
	}
	if network.nat.packets.Load() == sentBefore {
		t.Fatal("the remote route carried nothing")
	}

	sockets.close()
	sockets.sockets.mu.Lock()
	closed, tun, stop := sockets.sockets.closed, sockets.sockets.tun, sockets.sockets.stopCloseWithDevice
	sockets.sockets.mu.Unlock()
	if !closed || tun == nil || stop != nil {
		t.Fatalf("closed %t tun %v kept for the device's end %t", closed, tun, stop != nil)
	}
	if _, err := sockets.dial(ctx, net.JoinHostPort(address.String(), "8080")); err == nil {
		t.Fatal("dialed after the close")
	}
}

// A provider removed during its download skips the rest of its test: the
// download is canceled, its speed is not kept, and a provider removed before
// its turn never downloads.
func TestSpeedDownloadExitsSkipsARemovedProvider(t *testing.T) {
	first, second := connect.NewId(), connect.NewId()
	measurements := []*connect.ExitMeasurement{
		{ProviderClientId: first, SampleCount: 5},
		{ProviderClientId: second, SampleCount: 5},
	}
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	speedCheck.begin([]connect.Id{first, second}, time.UnixMilli(1_700_000_000_000))
	for _, measurement := range measurements {
		speedCheck.latencyMeasured(measurement)
	}
	dials := []string{}
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		dials = append(dials, address)
		// removed while its download dials: the dial ends with the download
		speedCheck.skip(first)
		speedCheck.skip(second)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	pin := func(netip.Addr, connect.Id) func() { return func() {} }
	speeds := speedDownloadExits(context.Background(), measurements, pin, dial, defaultSpeedDownloadSettings(), time.Now, nil, speedCheck, nil, nil)
	if len(speeds) != 0 {
		t.Fatalf("a skipped download kept %v", speeds)
	}
	if len(dials) != 1 {
		t.Fatalf("dialed %v: the provider removed before its turn downloaded", dials)
	}
	exits := NewExitList()
	exits.Add(&Exit{ProviderClientId: newId(first)})
	exits.Add(&Exit{ProviderClientId: newId(second)})
	speedCheck.annotate(exits)
	for _, exit := range exits.getAll() {
		if exit.TestState != "" || exit.TestStartedMillis != 0 {
			t.Fatalf("a removed provider reported the pass: %+v", exit)
		}
	}
}

// Records the lines logged at the default level, with every verbose level off,
// as a phone's device process logs by default.
type testingSpeedLogLogger struct {
	stateLock sync.Mutex
	lines     []string
}

func (self *testingSpeedLogLogger) record(line string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.lines = append(self.lines, line)
}

func (self *testingSpeedLogLogger) Info(args ...any) { self.record(fmt.Sprint(args...)) }
func (self *testingSpeedLogLogger) Infof(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}
func (self *testingSpeedLogLogger) Warningf(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}
func (self *testingSpeedLogLogger) Errorf(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}
func (self *testingSpeedLogLogger) V(level int32) connect.Verbose {
	return testingSpeedLogVerbose{}
}

func (self *testingSpeedLogLogger) all() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string(nil), self.lines...)
}

type testingSpeedLogVerbose struct{}

func (self testingSpeedLogVerbose) Enabled() bool                    { return false }
func (self testingSpeedLogVerbose) Info(args ...any)                 {}
func (self testingSpeedLogVerbose) Infof(format string, args ...any) {}

// A dial error the network reports as a timeout.
type testingSpeedDialTimeout struct{}

func (testingSpeedDialTimeout) Error() string   { return "i/o timeout" }
func (testingSpeedDialTimeout) Timeout() bool   { return true }
func (testingSpeedDialTimeout) Temporary() bool { return true }

// A pass's downloads that end with no speed say how at the default level, by
// count: a provider that answered no connection before the download's timeout,
// one that refused it, one that answered with no measurable body, one whose
// body was too little, and one the pass skipped, beside the one measured. On a
// phone's default log level each of those ended silently: the row showed no
// speed after a ring that filled on the timeout, and nothing in an uploaded
// log told a provider that never answered the synthetic speed range from a
// slow or a refused one.
func TestSpeedDownloadExitsLogHowTheirDownloadsEnded(t *testing.T) {
	measured, unanswered, deadlined, refused, cutOff, tooLittle, skipped :=
		connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId()
	providerIds := []connect.Id{measured, unanswered, deadlined, refused, cutOff, tooLittle, skipped}
	measurements := []*connect.ExitMeasurement{}
	for _, providerId := range providerIds {
		measurements = append(measurements, &connect.ExitMeasurement{ProviderClientId: providerId, SampleCount: 5})
	}
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = 4 * 32 * 1024
	settings.ReadDuration = 0
	settings.MinByteCount = 2 * 32 * 1024

	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	speedCheck.begin(providerIds, time.UnixMilli(1_700_000_000_000))
	for _, measurement := range measurements {
		speedCheck.latencyMeasured(measurement)
	}

	pinned := map[netip.Addr]connect.Id{}
	pin := func(destination netip.Addr, providerClientId connect.Id) func() {
		pinned[destination] = providerClientId
		return func() {
			delete(pinned, destination)
		}
	}
	requests := make(chan string, len(providerIds))
	chunk := 32 * 1024
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		switch pinned[netip.MustParseAddr(host)] {
		case unanswered:
			// the connection's timeout, as a tun dial reports it
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: testingSpeedDialTimeout{}}
		case deadlined:
			// the download's own deadline, as a dial that waited on it reports it
			return nil, fmt.Errorf("connect: %w", context.DeadlineExceeded)
		case refused:
			return nil, errors.New("connection was refused")
		case skipped:
			// removed while its download dials: the dial ends with the download
			speedCheck.skip(skipped)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		client, server := net.Pipe()
		switch pinned[netip.MustParseAddr(host)] {
		case cutOff:
			testingSpeedServer(t, server, "403 Forbidden", 0, nil, requests)
		case tooLittle:
			testingSpeedServer(t, server, "200 OK", 2*chunk, []int{chunk, chunk}, requests)
		default:
			testingSpeedServer(t, server, "200 OK", 4*chunk, []int{chunk, chunk, chunk, chunk}, requests)
		}
		return client, nil
	}

	logger := &testingSpeedLogLogger{}
	speeds := speedDownloadExits(context.Background(), measurements, pin, dial, settings, testingStepClock(100*time.Millisecond), logger, speedCheck, nil, nil)
	if len(speeds) != 1 || speeds[measured] <= 0 {
		t.Fatalf("speeds %v: only the first exit measures", speeds)
	}
	want := "[speed]downloads=7 measured=1 no_answer=2 refused=1 cut_off=1 too_little=1 unrouted=0 ended=1\n"
	if lines := logger.all(); !slices.Equal(lines, []string{want}) {
		t.Fatalf("logged %q, want the one line %q", lines, want)
	}

	// a pass that downloads nothing logs nothing
	logger = &testingSpeedLogLogger{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	speedDownloadExits(ctx, measurements, pin, dial, settings, time.Now, logger, nil, nil, nil)
	if lines := logger.all(); len(lines) != 0 {
		t.Fatalf("a pass with no download logged %q", lines)
	}
}
