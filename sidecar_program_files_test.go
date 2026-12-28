//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core's reviews of a program's file, over fixed bytes.
type testProgramFileCore struct {
	reviewed []string
}

func (self *testProgramFileCore) args() *sidecar.ProgramPageHostArgs {
	return &sidecar.ProgramPageHostArgs{
		Import: func() (sidecar.ProgramPageImporter, error) { return testProgramFileImport{core: self}, nil },
		Export: func() (sidecar.ProgramPageExporter, error) { return testProgramFileExport{}, nil },
	}
}

type testProgramFileImport struct {
	sidecar.ProgramPageImporter
	core *testProgramFileCore
}

func (self testProgramFileImport) Review(ctx context.Context, input io.Reader, confirmed bool) (*sidecar.ProgramImportReview, error) {
	data, err := io.ReadAll(input)
	if err != nil || !confirmed {
		return nil, sidecar.ErrProgramConfirmationRequired
	}
	self.core.reviewed = append(self.core.reviewed, string(data))
	return &sidecar.ProgramImportReview{ReviewId: "review-1"}, nil
}

type testProgramFileExport struct {
	sidecar.ProgramPageExporter
}

func (self testProgramFileExport) Export(ctx context.Context, reviewId string, output io.Writer, confirmed bool) (*sidecar.ProgramExportResult, error) {
	if reviewId != "review-1" || !confirmed {
		return nil, sidecar.ErrProgramExportReviewExpired
	}
	n, err := io.WriteString(output, "the file")
	return &sidecar.ProgramExportResult{ByteCount: int64(n)}, err
}

// A page's program files are only those its Worker holds, by the names it made.
func TestSidecarProgramFilesOfAPage(t *testing.T) {
	// room for the picked file and for the one that is written beside it
	files := newSidecarPageFiles(&sidecarPageFilesSettings{FileMaxCount: 2, ByteMaxCount: 14})
	core := &testProgramFileCore{}
	page := &sidecarProgramPageFiles{ctx: t.Context(), core: core.args(), files: files.ofView()}
	name := addTestPageFile(t, files, "picked")
	for range 2 {
		if _, err := page.review(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"", "/etc/hosts", "report.agentx"} {
		if _, err := page.review(t.Context(), path); !errors.Is(err, errSidecarPageFile) {
			t.Fatalf("%q was reviewed: %v", path, err)
		}
	}
	connect.AssertEqual(t, []string{"picked", "picked"}, core.reviewed)

	for _, one := range [][]string{{"review-1", "/work/report.agentx"}, {"", ""}, {"review-2", ""}} {
		if _, err := page.export(one[0], one[1]); err == nil {
			t.Fatalf("%q was exported", one)
		}
	}
	encoded, err := page.export("review-1", "")
	written := struct {
		ByteCount   int64  `json:"byte_count"`
		Path        string `json:"path"`
		WrittenFile string `json:"written_file"`
	}{}
	if err != nil || json.Unmarshal(encoded, &written) != nil || written.ByteCount != 8 || written.Path != "" || !sidecarPageFileNameFits(written.WrittenFile) {
		t.Fatalf("exported as %s: %v", encoded, err)
	}
	if data, err := files.take(written.WrittenFile); err != nil || string(data) != "the file" {
		t.Fatalf("took %q: %v", data, err)
	}

	page.close()
	if _, err := page.review(t.Context(), name); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("reviewed after its view closed: %v", err)
	}
	none := &sidecarProgramPageFiles{ctx: t.Context(), files: files.ofView()}
	var unavailable *sidecarReadError
	if _, err := none.review(t.Context(), name); !errors.As(err, &unavailable) || unavailable.state != SidecarReadUnavailable {
		t.Fatalf("without a core: %v", err)
	}
}
