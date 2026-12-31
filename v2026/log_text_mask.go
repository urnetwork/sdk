//go:build !ios_extension && !sidecar_page

package sdk

// The mask of a log that an app writes itself and a person saves to a file: Export
// logs on Windows and Save logs on Linux, where the app copies one text file. On
// android and apple the export is the upload's own zip (ExportUploadLogs).

import (
	"strings"
)

// text, one whole log, with every line masked as in ExportUploadLogs' files
// (logRedactor.maskLogLine). The ends of its lines stay as they are. The same value
// is the same token throughout text, and another one in the next call. It fails when
// the system gives no randomness for the tokens, and then there is nothing to save.
//
// It reads the whole text, so call it off the ui thread for a long one. A C string
// ends at its first NUL: a C++ caller gives the parts between them one by one.
func MaskLogText(text string) (string, error) {
	redactor, err := newLogRedactor()
	if err != nil {
		return "", err
	}
	mask := redactor.linesOf(redactor.maskLogLine)
	masked := &strings.Builder{}
	masked.Grow(len(text))
	for line := range strings.SplitAfterSeq(text, "\n") {
		content := strings.TrimRight(line, "\r\n")
		masked.WriteString(mask(content))
		masked.WriteString(line[len(content):])
	}
	return masked.String(), nil
}
