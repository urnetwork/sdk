package sdk

// The classifier replays js/test/api_error_kind_vectors.json, the vectors its
// TypeScript twin (js/src/api_error_kind.ts) replays too (SDK-W1), so the two
// answer every failure alike.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// One failure of the vectors (see the file's comment).
type apiErrorKindTestFailure struct {
	Keyed             bool   `json:"keyed"`
	Status            int    `json:"status"`
	Code              string `json:"code"`
	RetryAfterSeconds int    `json:"retry_after_seconds"`
	Timeout           bool   `json:"timeout"`
	Network           bool   `json:"network"`
	NotSent           bool   `json:"not_sent"`
	NotJson           bool   `json:"not_json"`
}

// The Go error of the failure, as connect and the api make it.
func (self *apiErrorKindTestFailure) err() error {
	if self == nil {
		return nil
	}
	var cause error
	switch {
	case self.Status != 0:
		body := `{"error":"synthetic"}`
		if self.Code != "" {
			body = fmt.Sprintf(`{"error":"synthetic","code":%q}`, self.Code)
		}
		cause = &connect.HttpStatusError{
			StatusCode: self.Status,
			Status:     fmt.Sprintf("%d %s", self.Status, http.StatusText(self.Status)),
			Body:       []byte(body),
			RetryAfter: time.Duration(self.RetryAfterSeconds) * time.Second,
		}
	case self.Timeout:
		cause = &url.Error{Op: "Post", URL: "https://api.example/synthetic", Err: context.DeadlineExceeded}
	case self.Network:
		cause = errors.New("synthetic connection reset")
	case self.NotJson:
		cause = testingApiAnswerError(`<html>synthetic</html>`)
	case self.NotSent:
		cause = &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /synthetic", ErrNetworkCredentialRequired)}
	}
	if !self.Keyed {
		return cause
	}
	if cause == nil {
		return connect.ErrIdempotentOperationFailed
	}
	return fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, cause)
}

func TestApiErrorKindForReplaysTheSharedVectors(t *testing.T) {
	data, err := os.ReadFile("js/test/api_error_kind_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Vectors []struct {
			Name             string                   `json:"name"`
			Failure          *apiErrorKindTestFailure `json:"failure"`
			Kind             string                   `json:"kind"`
			RetryAfterMillis int64                    `json:"retry_after_millis"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Vectors) < 21 {
		t.Fatalf("read %d vectors", len(vectors.Vectors))
	}
	for _, v := range vectors.Vectors {
		err := v.Failure.err()
		if kind := ApiErrorKindFor(err); kind != v.Kind {
			t.Errorf("%s: kind %q, want %q", v.Name, kind, v.Kind)
		}
		if millis := ApiErrorRetryAfterMillisFor(err); millis != v.RetryAfterMillis {
			t.Errorf("%s: wait %d ms, want %d", v.Name, millis, v.RetryAfterMillis)
		}
	}
}
