//go:build !sidecar_page

package sdk

// The files an upload and an export carry beside the glog files, and how.
//
// Beside a process's glog files sit files the process or its host writes that
// say why it ended or what the host did: the exit diagnostics
// (exit_diagnostics.go), the Go crash file (crash_output.go), the java crash
// file (java_crash.go), the network extension's memory report and its summary
// (memory_report.go), the startup trace's files (startup_trace_file.go), and
// on windows the host's own logs, in the same directories its glog writes
// (windows Common/Log.cpp, Service/main.cpp): urnetworkd.log, the service's;
// urnetwork-app.log, the app's; and go-crash.log, the service's capture of a
// Go fatal from stderr. Until these
// were carried, the app's (the gui's) Go crash file rode in the service's zip
// only under a glog name, so it never did, and the windows hosts' logs never
// left the device at all (support inbox 8308). On windows and linux the hosts
// hand the app's files over under these names as well as under glog names
// (UploadLogsFile).
//
// Every file here but the exit diagnostics and the memory report, which keep
// only what their writers chose to keep, leaves the device masked, in the
// upload and in the export alike, redacted or not: addresses and ids as the redacted export masks them,
// email addresses, domains but URnetwork's own, and the owner's account folder
// and host name (maskLogLine).
// In the upload every file is masked, the glog files and the exit diagnostics
// too (log_upload.go). A file its writer does not bound (the windows hosts'
// logs, which never rotate) is carried as its newest whole lines within its
// MaxByteCount, and an empty one not at all: every process opens its Go crash
// file, and only a crash writes it.

import (
	"archive/zip"
	"bufio"
	"bytes"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// The windows hosts' own logs and crash capture (windows Common/Log.cpp,
// Service/main.cpp), beside their glog files.
const (
	windowsServiceLogFileName     = "urnetworkd.log"
	windowsAppLogFileName         = "urnetwork-app.log"
	windowsServiceGoCrashFileName = "go-crash.log"
)

// How an upload and an export carry one file that is not a glog file.
type logSpecialFile struct {
	// the severity the inventory gives the file
	Severity string
	// planned before the glog files: a small file, rarely written, that says
	// why a process ended
	First bool
	// planned before every other file, the First ones too: the summary a
	// reader opens first
	Lead bool
	// masked whenever it leaves the device (maskLogLine)
	Masked bool
	// the most of the file carried, its newest whole lines. Non-positive
	// carries it whole.
	MaxByteCount int64
}

// The files beside the glog files that an upload and an export carry, by
// name. A new map on every call.
func defaultLogSpecialFiles() map[string]logSpecialFile {
	return map[string]logSpecialFile{
		exitDiagnosticsFileName: {Severity: exitDiagnosticsSeverity, First: true},
		goCrashFileName:         {Severity: goCrashSeverity, First: true, Masked: true},
		javaCrashFileName:       {Severity: javaCrashSeverity, First: true, Masked: true},
		// a host log of a few days is a few MiB (8386: 2 MiB in five days);
		// these are its newest days, a tenth of the upload's cap each
		windowsServiceLogFileName: {Severity: "INFO", Masked: true, MaxByteCount: 8 * 1024 * 1024},
		windowsAppLogFileName:     {Severity: "INFO", Masked: true, MaxByteCount: 8 * 1024 * 1024},
		// as the Go crash file's own bound (goCrashSettings)
		windowsServiceGoCrashFileName: {Severity: "ERROR", First: true, Masked: true, MaxByteCount: 1024 * 1024},

		// the network extension's memory report (memory_report.go): its
		// summary leads the upload, and the reports of this process and the
		// one before it follow
		memoryReportSummaryFileName:  {Severity: "INFO", First: true, Lead: true},
		memoryReportFileName:         {Severity: "INFO", First: true},
		memoryReportPreviousFileName: {Severity: "INFO", First: true},

		// the startup traces of this process, of the newest one killed inside
		// its trace and of the one before (startup_trace_file.go), each
		// bounded by its writer
		startupTraceFileName:         {Severity: "INFO", First: true, Masked: true},
		startupTraceKilledFileName:   {Severity: "INFO", First: true, Masked: true},
		startupTracePreviousFileName: {Severity: "INFO", First: true, Masked: true},
	}
}

// The special file name names, if it names one.
func logSpecialFileOf(name string) (logSpecialFile, bool) {
	specialFile, ok := defaultLogSpecialFiles()[name]
	return specialFile, ok
}

// How much of a file of byteCount bytes is carried.
func (self logSpecialFile) carriedByteCount(byteCount int64) int64 {
	if 0 < self.MaxByteCount && self.MaxByteCount < byteCount {
		return self.MaxByteCount
	}
	return byteCount
}

// An email address, which a log line or an exception message can carry and
// the redacted export does not mask. connect.ScrubLogIdsFunc finds the
// addresses a mail server delivers to; this finds the rest, such as a local
// part that ends with a dot. Compiled on first use, so it is not carried from
// init (the ios network extension's memory budget).
var logEmailPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
})

// Literals no masked line may carry: each network space's EnvSecret, which
// rides as a path segment of the space's derived service urls (ServiceUrl),
// and the path segments, query values and user info of its explicit ones
// (NetworkSpaceValues.ApiUrl and PlatformUrl), where their caller put the
// secret. An error that quotes a url carries them. A space registers them
// when it is built (registerLogSecretLiteralsOfUrls), they stay registered
// for the process's life, and maskLogLine writes <env-secret> in their place.
var logSecretLiterals struct {
	stateLock sync.Mutex
	values    []string
}

func registerLogSecretLiteral(secret string) {
	if secret == "" {
		return
	}
	logSecretLiterals.stateLock.Lock()
	defer logSecretLiterals.stateLock.Unlock()
	if !slices.Contains(logSecretLiterals.values, secret) {
		logSecretLiterals.values = append(logSecretLiterals.values, secret)
	}
}

// Registers a space's secrets (logSecretLiterals): its EnvSecret, and in each
// of its service urls, derived or explicit, every path segment, every query
// value (a bare query key too), and the user info, each as written and
// unescaped. A url that does not parse adds nothing, as it reaches no server.
func registerLogSecretLiteralsOfUrls(envSecret string, serviceUrls ...string) {
	registerLogSecretLiteral(envSecret)
	register := func(escaped string, unescape func(string) (string, error)) {
		registerLogSecretLiteral(escaped)
		if unescaped, err := unescape(escaped); err == nil {
			registerLogSecretLiteral(unescaped)
		}
	}
	for _, serviceUrl := range serviceUrls {
		u, err := url.Parse(serviceUrl)
		if err != nil {
			continue
		}
		for _, segment := range strings.Split(u.EscapedPath(), "/") {
			register(segment, url.PathUnescape)
		}
		for _, pair := range strings.Split(u.RawQuery, "&") {
			if _, value, ok := strings.Cut(pair, "="); ok {
				register(value, url.QueryUnescape)
			} else {
				register(pair, url.QueryUnescape)
			}
		}
		if u.User != nil {
			registerLogSecretLiteral(u.User.Username())
			if password, ok := u.User.Password(); ok {
				registerLogSecretLiteral(password)
			}
		}
	}
}

// line with every registered secret literal of at least the settings' length
// as <env-secret>.
func (self *logRedactor) maskSecretLiterals(line string) string {
	logSecretLiterals.stateLock.Lock()
	values := logSecretLiterals.values
	logSecretLiterals.stateLock.Unlock()
	for _, secret := range values {
		if len(secret) < self.settings.SecretLiteralMinLength {
			continue
		}
		line = strings.ReplaceAll(line, secret, "<env-secret>")
	}
	return line
}

// Masks one line of a file that leaves the device masked: the owner's host
// name in glog's header, the previous and next logs' paths, glog file names
// and the account folder in a path (connect.ScrubDeviceLogLine); every
// identifier the server's logs recognize (connect.ScrubLogIdsFunc): an email
// as <email>, and an id, a wallet, a chain hash, a payment id or a phone
// number as a token of this upload or export, <kind:...>; every address, as a
// token too (redactAddrs); every domain but URnetwork's own, the sites the
// person looked up, as <domain:...> (owner, 2026-12-08: "Mask them
// everywhere"); a network space's secrets as <env-secret>; and every other
// secret, such as a sign-in code, by the name it is written under (maskSecrets).
//
// The line is scanned once for each: one identifier pass, which masks the ids
// the redacted export masks, and a search by pattern only where a line can
// hold what it finds (an email the recognizer leaves, an address).
func (self *logRedactor) maskLogLine(line string) string {
	text := []byte(self.maskSecretLiterals(line))
	if self.settings.MaskSecrets {
		text = self.maskSecrets(text)
	}
	text = connect.ScrubDeviceLogLine(text)
	text = connect.ScrubLogIdsFunc(text, self.maskIdentifier)
	if bytes.IndexByte(text, '@') >= 0 {
		text = logEmailPattern().ReplaceAll(text, []byte("<email>"))
	}
	text = self.redactAddrsThenIds(text, self.maskIdentifier)
	text = connect.ScrubLogDomainsFunc(text, self.settings.LogDomainSettings, self.domainToken)
	return string(text)
}

// What a masked line writes for an identifier connect.ScrubLogIdsFunc found:
// an email as <email>, and any other as its token, <kind:...>.
func (self *logRedactor) maskIdentifier(kind connect.LogIdKind, value []byte) []byte {
	switch kind {
	case connect.LogIdKindEmail:
		return []byte("<email>")
	case connect.LogIdKindId:
		return self.idToken(value)
	}
	return self.tokenBytes("<"+string(kind)+":", value)
}

// The token of a domain name a masked line writes.
func (self *logRedactor) domainToken(domain []byte) []byte {
	return self.tokenBytes("<domain:", domain)
}

// The part of a file of size bytes that is carried, carriedByteCount bytes: the
// whole file, or its last bytes from the first line that starts in them.
// With a redactor, what is left there of a private key that begins before them goes
// masked: the masks of its lines never see its first marker.
func logSpecialFileSection(file io.ReaderAt, size int64, carriedByteCount int64, redactor *logRedactor) (io.Reader, error) {
	if size <= carriedByteCount {
		return io.NewSectionReader(file, 0, size), nil
	}
	offset := size - carriedByteCount
	// the byte before the window says whether the window starts on a line
	previous := make([]byte, 1)
	if _, err := file.ReadAt(previous, offset-1); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(io.NewSectionReader(file, offset, carriedByteCount))
	if previous[0] != '\n' {
		// drop the rest of the line the window starts inside
		if _, err := reader.ReadString('\n'); err != nil && err != io.EOF {
			return nil, err
		}
	}
	if redactor != nil {
		return redactor.withoutCutPrivateKey(reader), nil
	}
	return reader, nil
}

// Writes one masked entry into an open zip: r's lines, each masked, while they
// fit in maxByteCount bytes, so that masking never grows the entries past what
// was planned for them. Returns the bytes written.
//
// A last line without its newline is left out. Every file carried ends its
// lines with one, so such a line was cut off: by the size a growing file was
// planned at, or by a writer that ended inside it. What is left of an id or an
// email in it is no shape a mask recognizes, so it would go out as written.
func zipWriteMaskedEntry(zipWriter *zip.Writer, name string, r io.Reader, fi os.FileInfo, mask func(string) string, maxByteCount int64) (int64, error) {
	header, err := zip.FileInfoHeader(fi)
	if err != nil {
		return 0, err
	}
	header.Name = name
	header.Method = zip.Deflate
	w, err := zipWriter.CreateHeader(header)
	if err != nil {
		return 0, err
	}
	reader := bufio.NewReader(r)
	byteCount := int64(0)
	for {
		line, readErr := reader.ReadString('\n')
		if line != "" && strings.HasSuffix(line, "\n") {
			masked := mask(line)
			if maxByteCount < byteCount+int64(len(masked)) {
				return byteCount, nil
			}
			if _, err := io.WriteString(w, masked); err != nil {
				return byteCount, err
			}
			byteCount += int64(len(masked))
		}
		if readErr == io.EOF {
			return byteCount, nil
		}
		if readErr != nil {
			return byteCount, readErr
		}
	}
}
