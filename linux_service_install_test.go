//go:build !ios_extension && !js && !sidecar_http && !ios && !android && !windows

package sdk

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A computer in a folder of the test's, and the releases on a server of its own.
func testLinuxServiceComputer(t *testing.T, files map[string][]byte) *linuxServiceComputer {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, ok := files[strings.TrimPrefix(r.URL.Path, "/v"+testLinuxServiceVersion+"/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.Write(content)
	}))
	t.Cleanup(server.Close)
	return &linuxServiceComputer{
		root: t.TempDir(), releases: server.URL, folder: filepath.Join(t.TempDir(), "service"), client: server.Client(),
		check:  CheckReleaseSignatures,
		prompt: func(ctx context.Context) (bool, error) { return false, nil },
		// never the root step, which would ask on the computer that runs the test
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "/bin/sh" {
				return nil, errors.New("a test's computer has no root step")
			}
			return linuxServiceRun(ctx, name, args...)
		},
	}
}

func TestLinuxServiceDownloadIsChecked(t *testing.T) {
	look := testLinuxServiceUbuntu()
	plan := linuxServicePlanOf(&look, testLinuxServiceVersion)
	content := []byte(strings.Repeat("a package ", 50000))
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	sums := []byte(hash + "  " + plan.file + "\n")
	signed := func(string, string, []byte, []byte, []byte) (*ReleaseSignatureCheck, error) {
		return &ReleaseSignatureCheck{Sha256: hash}, nil
	}
	for _, test := range []struct {
		name  string
		files map[string][]byte
		check func(string, string, []byte, []byte, []byte) (*ReleaseSignatureCheck, error)
		err   error
	}{
		{name: "signed", files: map[string][]byte{"SHA256SUMS": sums, plan.file: content}, check: signed},
		{name: "another file", files: map[string][]byte{"SHA256SUMS": sums, plan.file: content[1:]}, check: signed, err: errLinuxServiceCheck},
		{name: "not signed", files: map[string][]byte{"SHA256SUMS": sums, plan.file: content}, check: CheckReleaseSignatures, err: errLinuxServiceCheck},
		{name: "a signature that isn't ours", files: map[string][]byte{"SHA256SUMS": sums, "SHA256SUMS.sig": []byte(strings.Repeat("A", 86) + "=="), plan.file: content},
			check: CheckReleaseSignatures, err: errLinuxServiceCheck},
		{name: "no such release", files: map[string][]byte{}, check: signed, err: errLinuxServiceNotReleased},
		{name: "a release without the package", files: map[string][]byte{"SHA256SUMS": []byte(hash + "  another\n")}, check: signed, err: errLinuxServiceNotReleased},
	} {
		computer := testLinuxServiceComputer(t, test.files)
		computer.check = test.check
		percents := []int{}
		download, err := computer.download(t.Context(), plan, func(percent int) { percents = append(percents, percent) })
		if !errors.Is(err, test.err) || (err == nil) != (test.err == nil) {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		if err != nil {
			if left, _ := filepath.Glob(computer.folder + "/*"); len(left) != 0 {
				t.Errorf("%s: %v is left", test.name, left)
			}
			continue
		}
		written, err := os.ReadFile(download.path)
		if err != nil || !slices.Equal(written, content) || download.sha256 != hash || percents[len(percents)-1] != 100 || !slices.IsSorted(percents) {
			t.Errorf("%s: %v %v", test.name, err, percents)
		}
		computer.discard(download)
		if _, err := os.Stat(computer.folder); !os.IsNotExist(err) {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

func TestLinuxServiceLook(t *testing.T) {
	write := func(root string, name string, content string, mode os.FileMode) {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	computer := testLinuxServiceComputer(t, nil)
	write(computer.root, "etc/os-release", "NAME=\"Linux Mint\"\nID=linuxmint\nID_LIKE=\"ubuntu debian\"\n", 0o644)
	write(computer.root, "usr/bin/apt-get", "", 0o755)
	write(computer.root, "usr/lib/urnetwork/urnetworkd", "#!/bin/sh\necho 'urnetworkd 2026.11.28-1111074470 (control protocol 1, sdk x)'\n", 0o755)
	write(computer.root, "run/systemd/system/x", "", 0o644)
	look, err := computer.look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !look.systemd || look.flatpak || look.fixedUsr || look.folder || look.fromArchive || !look.installed || look.serviceVersion != "2026.11.28-1111074470" ||
		!slices.Equal(look.systems, []string{"linuxmint", "ubuntu", "debian"}) || !slices.Equal(look.programs, []string{"apt-get"}) {
		t.Fatalf("%+v", look)
	}

	// a Flatpak has the computer's name from its host, and doesn't take the sandbox's folders for the computer's
	write(computer.root, ".flatpak-info", "", 0o644)
	write(computer.root, "run/host/os-release", "ID=fedora\nOSTREE_VERSION='43.1'\n", 0o644)
	if look, err = computer.look(t.Context()); err != nil || !look.flatpak || look.system != "fedora" || !look.fixedUsr || look.installed || look.programs != nil {
		t.Fatalf("%+v %v", look, err)
	}

	// a bus that didn't answer isn't a service that is missing
	computer.prompt = func(ctx context.Context) (bool, error) { return false, context.DeadlineExceeded }
	if look, err = computer.look(t.Context()); err == nil {
		t.Fatalf("%+v", look)
	}
}

// The words are systemd-run's own (systemd 255 to 263).
func TestLinuxServiceRootEnds(t *testing.T) {
	exit := func(code string) error { return exec.Command("/bin/sh", "-c", "exit "+code).Run() }
	other := errors.New("another failure")
	for _, test := range []struct {
		said string
		err  error
		is   error
	}{
		{said: "Failed to start transient service unit: Access denied\n", err: exit("1"), is: errLinuxServiceClosed},
		{said: "Failed to start transient service unit: Interactive authentication required.\n", err: exit("1"), is: errLinuxServiceNoWindow},
		{said: "Failed to start transient service unit: Access denied as the requested operation requires interactive authentication. However, interactive authentication has not been enabled by the calling program.\n",
			err: exit("1"), is: errLinuxServiceNoWindow},
		{said: "Failed to start transient service unit: Connection timed out\n", err: exit("1"), is: errLinuxServiceClosed},
		{said: "Failed to start transient service unit: Method call timed out\n", err: exit("1"), is: errLinuxServiceClosed},
		{err: exit("91"), is: errLinuxServiceClosed},
		{err: exit("92"), is: errLinuxServiceNoWindow},
		{err: exit("93"), is: errLinuxServiceCheck},
		{err: exit("94"), is: errLinuxServiceNewer},
		{err: other, is: other},
	} {
		if err := linuxServiceRootError([]byte(test.said), test.err); !errors.Is(err, test.is) {
			t.Errorf("%q %v: %v", test.said, test.err, err)
		}
	}
	if err := linuxServiceRootError(nil, nil); err != nil {
		t.Error(err)
	}
}

// The password window's words are short and none of the script's arguments are missing: what systemd is given.
func TestLinuxServiceRootCall(t *testing.T) {
	computer := testLinuxServiceComputer(t, nil)
	calls := [][]string{}
	computer.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	}
	look := testLinuxServiceUbuntu()
	plan := linuxServicePlanOf(&look, testLinuxServiceVersion)
	if err := errors.Join(computer.start(t.Context()), computer.install(t.Context(), plan, &linuxServiceDownload{path: "/p.deb", sha256: "ab"})); err != nil {
		t.Fatal(err)
	}
	head := []string{"/bin/sh", "-c", linuxServiceRootScript, "sh", "systemd-run", "--quiet", "--wait", "--collect", "--unit=urnetwork-install", "--description=Install the URnetwork service",
		"/bin/sh", "-c", linuxServiceInstallScript, "urnetwork-install"}
	if !slices.Equal(calls[0], append(slices.Clone(head), "start")) || !slices.Equal(calls[1], append(slices.Clone(head), "deb", "/p.deb", "ab", "1112000000", linuxServiceAptKey)) {
		t.Fatalf("%q", calls)
	}
}

// One password window at most: polkit's where it keeps the answer, and systemd's own where it doesn't. The stand-ins are
// pkcheck, whose words and ends are polkit 124 to 127's, and systemd-run.
func TestLinuxServiceRootAsksOnce(t *testing.T) {
	desktop := "polkit\\56retains_authorization_after_challenge=true"
	for _, test := range []struct {
		name string
		// what polkit says without a window, "-" where there is no pkcheck
		said string
		// the end of its window
		end   string
		calls string
		is    error
	}{
		{name: "a desktop", said: desktop, end: "0", calls: "window\nsystemd-run --wait x y\n"},
		{name: "closed", said: desktop, end: "3", calls: "window\n", is: errLinuxServiceClosed},
		{name: "a wrong password", said: desktop, end: "1", calls: "window\n", is: errLinuxServiceClosed},
		{name: "no window", said: desktop, end: "2", calls: "window\n", is: errLinuxServiceNoWindow},
		{name: "another session", said: "polkit\\56result=auth_admin", end: "0", calls: "systemd-run --wait x y\n"},
		{name: "no pkcheck", said: "-", calls: "systemd-run --wait x y\n"},
	} {
		folder := t.TempDir()
		programs := map[string]string{"systemd-run": "echo systemd-run \"$@\" >> " + folder + "/calls"}
		if test.said != "-" {
			programs["pkcheck"] = "case \"$*\" in\n*--allow-user-interaction) echo window >> " + folder + "/calls; exit " + test.end + " ;;\nesac\n" +
				"echo '" + test.said + "'\nexit 2"
		}
		for name, script := range programs {
			if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		command := exec.Command("/bin/sh", "-c", linuxServiceRootScript, "sh", "systemd-run", "--wait", "x y")
		command.Env = []string{"PATH=" + folder}
		output, err := command.CombinedOutput()
		calls, _ := os.ReadFile(folder + "/calls")
		if err := linuxServiceRootError(output, err); !errors.Is(err, test.is) || string(calls) != test.calls {
			t.Errorf("%s: %v %q %s", test.name, err, calls, output)
		}
	}
}

// The script with stand-ins for the system's programs: a changed file never reaches one.
func TestLinuxServiceScript(t *testing.T) {
	folder := t.TempDir()
	for name, script := range map[string]string{
		"dnf":       "echo dnf \"$@\" >> " + folder + "/calls",
		"zypper":    "echo zypper \"$@\" >> " + folder + "/calls\nexit \"$ZYPPER\"",
		"systemctl": "echo systemctl \"$@\" >> " + folder + "/calls",
		// whether the package is installed, and a file's name
		"rpm": "[ \"$1\" = -q ] && exit \"$MISSING\"\necho urnetwork-daemon-1.x86_64",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// PATH is this folder alone, so the computer's own systemctl or dnf is never found
	for _, name := range []string{"basename", "chmod", "cp", "mktemp", "rm", "sed", "sha256sum"} {
		program, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(program, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(folder, "p.rpm")
	if err := os.WriteFile(file, []byte("a package"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("a package"))
	missing, zypper := "1", "0"
	run := func(args ...string) (string, error) {
		os.Remove(folder + "/calls")
		command := exec.Command("/bin/sh", append([]string{"-c", linuxServiceInstallScript, "urnetwork-install"}, args...)...)
		command.Env = []string{"PATH=" + folder, "MISSING=" + missing, "ZYPPER=" + zypper}
		err := command.Run()
		calls, _ := os.ReadFile(folder + "/calls")
		return string(calls), err
	}
	if calls, err := run("start"); err != nil || calls != "systemctl enable --now urnetworkd.service\n" {
		t.Errorf("start: %q %v", calls, err)
	}
	calls, err := run("dnf", file, hex.EncodeToString(sum[:]), "9999999999", "")
	lines := strings.Split(calls, "\n")
	if err != nil || len(lines) != 6 || !strings.HasPrefix(lines[0], "dnf install -y /var/tmp/urnetwork-install.") || lines[1] != "systemctl stop ur-unlock.service" || lines[4] != "systemctl restart urnetworkd.service" {
		t.Errorf("install: %q %v", calls, err)
	}
	if left := strings.TrimPrefix(lines[0], "dnf install -y "); left != "" {
		if _, err := os.Stat(filepath.Dir(left)); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", filepath.Dir(left), err)
		}
	}
	// the same release again brings what it lost
	missing = "0"
	if calls, err := run("dnf", file, hex.EncodeToString(sum[:]), "9999999999", ""); err != nil || !strings.HasPrefix(calls, "dnf reinstall -y /var/tmp/urnetwork-install.") {
		t.Errorf("again: %q %v", calls, err)
	}
	// zypper's 106 says that a repository didn't answer, and the package is in; its 4 is a failure
	for _, test := range []struct {
		end    string
		starts bool
	}{{"0", true}, {"106", true}, {"4", false}} {
		zypper = test.end
		calls, err := run("zypper", file, hex.EncodeToString(sum[:]), "9999999999", "")
		if (err == nil) != test.starts || strings.Contains(calls, "systemctl restart urnetworkd.service") != test.starts || !strings.HasPrefix(calls, "zypper ") {
			t.Errorf("zypper %s: %q %v", test.end, calls, err)
		}
	}
	calls, err = run("dnf", file, strings.Repeat("0", 64), "9999999999", "")
	if !errors.Is(linuxServiceRootError(nil, err), errLinuxServiceCheck) || calls != "" {
		t.Errorf("changed: %q %v", calls, err)
	}
}

func TestLinuxServiceAptKeyIsTheOneThatInstallShPins(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString(linuxServiceAptKey)
	if err != nil {
		t.Fatal(err)
	}
	// the first packet of the old format, a public key: its fingerprint is of 0x99, its length in two bytes, and it
	if key[0] != 0x98 {
		t.Fatalf("%x", key[0])
	}
	packet := key[2 : 2+int(key[1])]
	fingerprint := sha1.Sum(append([]byte{0x99, 0, byte(len(packet))}, packet...))
	if printed := strings.ToUpper(hex.EncodeToString(fingerprint[:])); printed != "17C720E7019C7726FE603515E9C0F6EDD7712D5E" {
		t.Error(printed)
	}
}
