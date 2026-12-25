package sdk

// The memory of a log upload's post (log_upload_memory.go): the post waits for
// its connection's handshake in its upload's ledger once the zip has given its
// memory back, counts its stream beside it, turns the handshake's reservation
// into a count once its connection is up, and gives all of it back when it
// returns, before its callback runs.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A log root holding an app's log file, for an upload to zip.
func testingUploadLogsPostRoot(t *testing.T) {
	t.Helper()
	restoreTestingLogDir(t)
	root := t.TempDir()
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), "urnetwork.host.user.log.INFO.20261221-000000.808",
		strings.Repeat("app line of the upload\n", 256), time.Now().Add(-time.Hour))
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}
}

// The zips an upload left in this process's log directory.
func testingUploadLogsZipsLeft(t *testing.T) []string {
	t.Helper()
	zipPaths, err := filepath.Glob(filepath.Join(GetLogDir(), "logs-*.zip"))
	if err != nil {
		t.Fatal(err)
	}
	return zipPaths
}

// An api whose streamed posts go to post, with no strategy.
func testingUploadLogsPostApi(t *testing.T, post connect.HttpPostStreamRawFunction) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://upload.example")
	api.setHttpPostStreamRaw(post)
	t.Cleanup(api.Close)
	return api
}

// The result an upload's callback got, with the ledger as it was then.
type testingUploadLogsPostResult struct {
	err   error
	stats connect.TransferMemoryBudgetStats
}

// A callback that reports its result and the ledger as it was then.
func testingUploadLogsPostCallback(ledger *connect.TransferMemoryBudget, resultChannel chan testingUploadLogsPostResult) UploadLogsCallback {
	return connect.NewApiCallback[*UploadLogsResult](func(result *UploadLogsResult, err error) {
		resultChannel <- testingUploadLogsPostResult{err: err, stats: ledger.Stats()}
	})
}

// An upload's post waits for its connection's handshake in the upload's
// ledger, at the iOS 32-MiB target's 1 MiB: here the ledger is full once the
// zip has given its memory back (work that waited for it behind the zip holds
// all of it), and the post goes on only once that room is free. While it
// streams the ledger holds the handshake's ApiTlsHandshakeMemoryByteCount
// admitted and the stream's ApiRequestMemoryByteCount counted, and nothing of
// the zip. When it returns it gives back all of it, before its callback runs.
// Before, the post went on at once beside whatever filled the ledger, and the
// ledger held nothing of it.
func TestUploadLogsPostWaitsForRoomAfterTheZipAndHoldsItsMemory(t *testing.T) {
	testingUploadLogsPostRoot(t)
	synctest.Test(t, func(t *testing.T) {
		ledger := connect.NewTransferMemoryBudget(dialLedgerTestMib)
		memory := newUploadLogsMemory(t.Context(), ledger, nil)
		settings := connect.DefaultClientStrategySettings()
		handshakeByteCount := settings.ApiTlsHandshakeMemoryByteCount
		streamByteCount := settings.ApiRequestMemoryByteCount
		if handshakeByteCount <= 0 || streamByteCount <= 0 || dialLedgerTestMib < handshakeByteCount {
			t.Fatalf("the strategy's handshake (%d) and request (%d) measures do not fit a ledger of %d",
				handshakeByteCount, streamByteCount, dialLedgerTestMib)
		}

		type postSample struct {
			body  string
			stats connect.TransferMemoryBudgetStats
		}
		postChannel := make(chan postSample, 1)
		finishPost := make(chan struct{})
		api := testingUploadLogsPostApi(t, func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
			bodyBytes, err := io.ReadAll(body)
			if err != nil {
				return nil, err
			}
			postChannel <- postSample{body: string(bodyBytes), stats: ledger.Stats()}
			// the test's end ends the post too, so a failed test leaves no
			// goroutine behind in the bubble
			select {
			case <-finishPost:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte("{}"), nil
		})

		// once the zip is written, while it still holds the whole ledger,
		// work that wants all of it waits behind it
		type holdResult struct {
			release func()
			err     error
		}
		holdChannel := make(chan holdResult, 1)
		zippedCount := 0
		log := newTestingUploadLogsMemoryLogger("[log]upload zipped", func(string) {
			zippedCount += 1
			if stats := ledger.Stats(); stats.UsedByteCount != stats.TotalByteCount {
				t.Errorf("the zip held %d of the ledger's %d when it was written, want all of it", stats.UsedByteCount, stats.TotalByteCount)
			}
			go func() {
				release, err := connect.ReserveLargeWorkMemory(t.Context(), ledger, nil, ledger.TotalByteCount())
				holdChannel <- holdResult{release: release, err: err}
			}()
			synctest.Wait()
		})
		resultChannel := make(chan testingUploadLogsPostResult, 1)
		if err := uploadLogs(api, log, NewId().String(), nil, memory, testingUploadLogsPostCallback(ledger, resultChannel)); err != nil {
			t.Fatalf("uploadLogs = %v", err)
		}
		if zippedCount != 1 {
			t.Fatalf("the upload zipped %d times, want once", zippedCount)
		}
		synctest.Wait()
		var hold holdResult
		select {
		case hold = <-holdChannel:
		default:
			t.Fatal("the work waiting behind the zip did not get the ledger once the zip gave it back")
		}
		if hold.err != nil {
			t.Fatalf("the work waiting behind the zip failed: %v", hold.err)
		}
		select {
		case sample := <-postChannel:
			t.Fatalf("the upload was posted while the ledger had no room (it held %d admitted and %d counted)",
				sample.stats.UsedByteCount, sample.stats.CountedByteCount)
		case result := <-resultChannel:
			t.Fatalf("the post ended with %v while the ledger had no room", result.err)
		default:
		}
		if stats := ledger.Stats(); stats.UsedByteCount != stats.TotalByteCount || stats.CountedByteCount != 0 {
			t.Fatalf("while the post waited the ledger held %d admitted and %d counted, want the other work's %d alone",
				stats.UsedByteCount, stats.CountedByteCount, stats.TotalByteCount)
		}

		hold.release()
		synctest.Wait()
		var sample postSample
		select {
		case sample = <-postChannel:
		default:
			t.Fatal("the post still waits after the ledger's room was freed")
		}
		if !strings.HasPrefix(sample.body, "PK") {
			t.Errorf("the post streamed %d bytes that are not a zip", len(sample.body))
		}
		if sample.stats.UsedByteCount != handshakeByteCount || sample.stats.CountedByteCount != streamByteCount {
			t.Errorf("while the post streamed the ledger held %d admitted and %d counted, want its handshake's %d admitted and its stream's %d counted",
				sample.stats.UsedByteCount, sample.stats.CountedByteCount, handshakeByteCount, streamByteCount)
		}

		close(finishPost)
		synctest.Wait()
		var result testingUploadLogsPostResult
		select {
		case result = <-resultChannel:
		default:
			t.Fatal("the post did not end")
		}
		if result.err != nil {
			t.Fatalf("the post ended with %v", result.err)
		}
		if result.stats.UsedByteCount != 0 || result.stats.CountedByteCount != 0 {
			t.Errorf("when the post's callback ran the ledger still held %d admitted and %d counted, want nothing",
				result.stats.UsedByteCount, result.stats.CountedByteCount)
		}
		if stats := ledger.Stats(); stats.UsedByteCount != 0 || stats.CountedByteCount != 0 {
			t.Errorf("after the post the ledger held %d admitted and %d counted, want nothing", stats.UsedByteCount, stats.CountedByteCount)
		}
		if zipPaths := testingUploadLogsZipsLeft(t); len(zipPaths) != 0 {
			t.Errorf("the post left its zip: %v", zipPaths)
		}
	})
}

// Over the api's own stream transport (connect HttpPostStreamWithStrategyRaw),
// which dials a connection for each post, the post's connection is up by the
// time the server reads it: the handshake's reservation has become a count of
// the same size, so the ledger holds the post's handshake and stream counted
// and none of its room admitted, and nothing once the post has returned.
// Before, the ledger held nothing of the post.
func TestUploadLogsPostCountsItsConnectionOnceItIsUp(t *testing.T) {
	settings := connect.DefaultClientStrategySettings()
	handshakeByteCount := settings.ApiTlsHandshakeMemoryByteCount
	streamByteCount := settings.ApiRequestMemoryByteCount
	ledger := connect.NewTransferMemoryBudget(dialLedgerTestMib)
	sampleChannel := make(chan connect.TransferMemoryBudgetStats, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sampleChannel <- ledger.Stats()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	api := newApi(t.Context(), nil, server.URL)
	t.Cleanup(api.Close)
	memory := newUploadLogsMemory(t.Context(), ledger, nil)

	resultChannel := make(chan testingUploadLogsPostResult, 1)
	api.postLogsZip(NewId().String(), strings.NewReader("synthetic log zip"), memory, testingUploadLogsPostCallback(ledger, resultChannel))
	var result testingUploadLogsPostResult
	select {
	case result = <-resultChannel:
	case <-time.After(30 * time.Second):
		t.Fatal("the post did not end")
	}
	if result.err != nil {
		t.Fatalf("the post ended with %v", result.err)
	}
	var sample connect.TransferMemoryBudgetStats
	select {
	case sample = <-sampleChannel:
	default:
		t.Fatal("the post did not reach the server")
	}
	if sample.UsedByteCount != 0 || sample.CountedByteCount != handshakeByteCount+streamByteCount {
		t.Errorf("while the server read the post the ledger held %d admitted and %d counted, want nothing admitted and its handshake's %d and stream's %d counted",
			sample.UsedByteCount, sample.CountedByteCount, handshakeByteCount, streamByteCount)
	}
	if result.stats.UsedByteCount != 0 || result.stats.CountedByteCount != 0 {
		t.Errorf("when the post's callback ran the ledger still held %d admitted and %d counted, want nothing",
			result.stats.UsedByteCount, result.stats.CountedByteCount)
	}
}

// A post whose upload's context ends while it waits for room holds nothing,
// never posts, and gives its callback the error; the work that holds the
// ledger keeps all of it.
func TestUploadLogsPostThatEndsWhileItWaitsHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ledger := connect.NewTransferMemoryBudget(dialLedgerTestMib)
		ctx, cancel := context.WithCancel(t.Context())
		memory := newUploadLogsMemory(ctx, ledger, nil)
		postedChannel := make(chan struct{}, 1)
		api := testingUploadLogsPostApi(t, func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
			postedChannel <- struct{}{}
			return []byte("{}"), nil
		})
		if !ledger.TryReserve(ledger.TotalByteCount()) {
			t.Fatal("the ledger refused the test's work")
		}

		resultChannel := make(chan testingUploadLogsPostResult, 1)
		api.postLogsZip(NewId().String(), strings.NewReader("synthetic log zip"), memory, testingUploadLogsPostCallback(ledger, resultChannel))
		synctest.Wait()
		select {
		case <-postedChannel:
			t.Fatal("the upload was posted while the ledger had no room")
		case result := <-resultChannel:
			t.Fatalf("the post ended with %v while it waited", result.err)
		default:
		}

		cancel()
		synctest.Wait()
		var result testingUploadLogsPostResult
		select {
		case result = <-resultChannel:
		default:
			t.Fatal("the post still waits after its upload's context ended")
		}
		if !errors.Is(result.err, context.Canceled) {
			t.Errorf("the post ended with %v, want its context's end", result.err)
		}
		select {
		case <-postedChannel:
			t.Error("the post was sent after its context ended")
		default:
		}
		if stats := ledger.Stats(); stats.UsedByteCount != stats.TotalByteCount || stats.CountedByteCount != 0 {
			t.Errorf("after the post ended the ledger held %d admitted and %d counted, want the test's %d alone",
				stats.UsedByteCount, stats.CountedByteCount, stats.TotalByteCount)
		}
		ledger.Release(ledger.TotalByteCount())
	})
}

// A post that fails gives back all it held before its callback runs.
func TestUploadLogsPostThatFailsGivesItsMemoryBackBeforeItsCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ledger := connect.NewTransferMemoryBudget(dialLedgerTestMib)
		memory := newUploadLogsMemory(t.Context(), ledger, nil)
		settings := connect.DefaultClientStrategySettings()
		postErr := errors.New("synthetic post failure")
		heldChannel := make(chan connect.TransferMemoryBudgetStats, 1)
		api := testingUploadLogsPostApi(t, func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
			heldChannel <- ledger.Stats()
			return nil, postErr
		})

		resultChannel := make(chan testingUploadLogsPostResult, 1)
		api.postLogsZip(NewId().String(), strings.NewReader("synthetic log zip"), memory, testingUploadLogsPostCallback(ledger, resultChannel))
		synctest.Wait()
		select {
		case held := <-heldChannel:
			if held.UsedByteCount != settings.ApiTlsHandshakeMemoryByteCount || held.CountedByteCount != settings.ApiRequestMemoryByteCount {
				t.Errorf("while the post ran the ledger held %d admitted and %d counted, want its handshake's %d and its stream's %d",
					held.UsedByteCount, held.CountedByteCount, settings.ApiTlsHandshakeMemoryByteCount, settings.ApiRequestMemoryByteCount)
			}
		default:
			t.Fatal("the post was not sent")
		}
		var result testingUploadLogsPostResult
		select {
		case result = <-resultChannel:
		default:
			t.Fatal("the post did not end")
		}
		if !errors.Is(result.err, postErr) {
			t.Errorf("the post ended with %v, want its failure", result.err)
		}
		if result.stats.UsedByteCount != 0 || result.stats.CountedByteCount != 0 {
			t.Errorf("when the failed post's callback ran the ledger still held %d admitted and %d counted, want nothing",
				result.stats.UsedByteCount, result.stats.CountedByteCount)
		}
	})
}
