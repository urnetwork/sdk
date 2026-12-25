//go:build !ios_extension && !js && !sidecar_http && !ios && !android

package sdk

// sidecar_linux_service_install.go -- how the service gets onto a Linux computer: which package fits it, the download and its
// check, and the one step that runs as root.
//
//	which    the package of the computer's own system (deb, rpm, Arch) of the app's release, and the install archive for
//	         every other system that has systemd, and for one whose /usr is read-only
//	check    the release's signed list of hashes gives the file's; a release that is not signed is refused. root copies
//	         the file where nobody else can change it, and compares the hash again before anything of it runs
//	root     systemd starts one short unit, and an administrator's password is asked for once through polkit, in the window
//	         of the person's desktop. pkexec's window would show the whole script. The unit is the system's and not this app's, so an
//	         install goes on when the app closes, and it has none of the app's environment, whose libraries (an AppImage's)
//	         break the system's programs
//	Flatpak  reaches no systemd and starts nothing on the computer. It downloads and checks the same package, and the
//	         person opens it in their software app or runs a command

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/urnetwork/sidecar"
)

const linuxServiceReleases = "https://github.com/urnetwork/linux/releases/download"

// More than any package of the service is.
const linuxServicePackageMaxByteCount = 256 << 20

const linuxServiceStartCommand = "sudo systemctl enable --now urnetworkd"

// The name that the system's password window shows, and the unit's.
const linuxServiceUnit = "urnetwork-install"

var (
	errLinuxServiceNotReleased = errors.New("the release has no such file")
	errLinuxServiceCheck       = errors.New("the package is not the one that was signed")
	errLinuxServiceClosed      = errors.New("the password window was closed")
	errLinuxServiceNoWindow    = errors.New("the system has no password window")
	errLinuxServiceNewer       = errors.New("a newer service is installed")
)

// The kinds of package, as the script of the root step names them.
const (
	linuxServiceKindDeb     = "deb"
	linuxServiceKindDnf     = "dnf"
	linuxServiceKindZypper  = "zypper"
	linuxServiceKindPacman  = "pacman"
	linuxServiceKindArchive = "archive"
)

// What one look at the computer found.
type linuxServiceLook struct {
	// the service's program is there, of this version, "" where it doesn't say. A Flatpak can't see it
	installed      bool
	serviceVersion string
	// it came from the install archive, which then updates it too
	fromArchive bool
	// the helper that shows the password window can be asked
	prompt bool
	// the folder of the service's socket is there
	folder bool

	flatpak bool
	// systemd runs the computer. A Flatpak can't see it, and goes by the system's name
	systemd bool
	// /usr can't be written
	fixedUsr bool
	// "amd64", "arm64"
	arch string
	// the system's ID, and it with what it is like
	system  string
	systems []string
	// the package programs that are there; nil in a Flatpak, which can't see them
	programs []string
}

// How the service gets onto this computer.
type linuxServicePlan struct {
	// why it can't, a LinuxServiceReason* value
	reason string
	kind   string
	// the release's file
	file    string
	version string
	// the person runs a command: this app can't reach root
	command bool
	// a software app opens the package
	opens bool
}

// A checked package.
type linuxServiceDownload struct {
	path   string
	sha256 string
}

// The computer. Each method but none of the plan's runs off the view's goroutine.
type linuxServiceSystem interface {
	look(ctx context.Context) (*linuxServiceLook, error)
	download(ctx context.Context, plan *linuxServicePlan, progress func(percent int)) (*linuxServiceDownload, error)
	// lets go of a package
	discard(download *linuxServiceDownload)
	// both bring the system's password window
	install(ctx context.Context, plan *linuxServicePlan, download *linuxServiceDownload) error
	start(ctx context.Context) error
}

// Systems that run without systemd or can't take our files, by their ID, for a Flatpak, which can't look.
var (
	linuxServiceSystemsNoSystemd = []string{"alpine", "artix", "chimera", "devuan", "slackware", "void"}
	linuxServiceSystemsOther     = []string{"guix", "nixos"}
)

func linuxServicePlanOf(look *linuxServiceLook, version string) *linuxServicePlan {
	plan := &linuxServicePlan{version: version, command: look.flatpak}
	rpmArch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[look.arch]
	switch {
	case slices.Contains(linuxServiceSystemsOther, look.system), rpmArch == "":
		plan.reason = LinuxServiceReasonSystem
	case !look.systemd && !look.flatpak, look.flatpak && slices.Contains(linuxServiceSystemsNoSystemd, look.system):
		plan.reason = LinuxServiceReasonNoSystemd
	case linuxServiceReleaseCode(version) == 0:
		plan.reason = LinuxServiceReasonBuild
	}
	if plan.reason != LinuxServiceReasonNone {
		return plan
	}
	// ids name the system, and program is what installs its packages
	is := func(program string, ids ...string) bool {
		named := slices.ContainsFunc(look.systems, func(id string) bool { return slices.Contains(ids, id) })
		return named && !look.fixedUsr && !look.fromArchive && (look.flatpak || slices.Contains(look.programs, program))
	}
	switch {
	case is("apt-get", "debian", "ubuntu"):
		plan.kind, plan.opens = linuxServiceKindDeb, look.flatpak
		plan.file = "urnetwork-daemon_" + version + "_" + look.arch + ".deb"
	case is("dnf", "fedora", "rhel", "centos"):
		plan.kind, plan.opens = linuxServiceKindDnf, look.flatpak
		plan.file = "urnetwork-daemon-" + version + "." + rpmArch + ".rpm"
	case is("zypper", "suse", "opensuse"):
		plan.kind, plan.opens = linuxServiceKindZypper, look.flatpak
		plan.file = "urnetwork-daemon-" + version + "." + rpmArch + ".rpm"
	case is("pacman", "arch"):
		plan.kind = linuxServiceKindPacman
		plan.file = "urnetwork-daemon-" + version + "-" + rpmArch + ".pkg.tar.zst"
	default:
		plan.kind = linuxServiceKindArchive
		plan.file = "urnetwork-daemon-" + version + "-" + look.arch + ".install.tar.gz"
	}
	return plan
}

// What a person runs in a terminal to install download themselves.
func (self *linuxServicePlan) commandFor(download *linuxServiceDownload) string {
	quoted := linuxServiceQuoted(download.path)
	switch self.kind {
	case linuxServiceKindDeb:
		return "sudo apt install " + quoted
	case linuxServiceKindDnf:
		return "sudo dnf install " + quoted
	case linuxServiceKindZypper:
		// openSUSE leaves a package's service off, and zypper can end with 106 after an install that went through
		return "sudo zypper install --allow-unsigned-rpm " + quoted + "; " + linuxServiceStartCommand
	case linuxServiceKindPacman:
		return "sudo pacman -U " + quoted
	}
	folder := path.Dir(download.path)
	return "tar -xzf " + quoted + " -C " + linuxServiceQuoted(folder) + " && sudo " + linuxServiceQuoted(folder+"/urnetwork-daemon/install.sh")
}

// value as one word of a shell's line.
func linuxServiceQuoted(value string) string {
	if strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+") == "" {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// The key of URnetwork's apt source, the one install.sh pins (linux/packaging/tarball/install.sh): fingerprint
// 17C720E7019C7726FE603515E9C0F6EDD7712D5E.
const linuxServiceAptKey = "mDMEawdd2hYJKwYBBAHaRw8BAQdADe1xhM6gAbg9a2D4lX/IHGEncBKC0/vv2oGWc9AmfG+0GVVSbmV0d29yayBhcHQgPG9wc0B1ci5pbz6ItQQTFgoAXRYhBBfHIOcB" +
	"nHcm/mA1FenA9u3XcS1eBQJrB13aGxSAAAAAAAQADm1hbnUyLDIuNSsxLjEyLDAsMwIbAwUJBaOagAULCQgHAgIiAgYVCgkICwIEFgIDAQIeBwIXgAAKCRDpwPbt13EtXivL" +
	"AP0fUFbxDkPQjRKMfckdO4XdvX8X0Nfgba9moi5AS0gcgQD/RNFOJFggswbRW16i+6gieptW/5fWrnGTEUqK/YFL/wY="

// The root step: <kind> <file> <sha256> <release code> <apt key>.
//
//go:embed linux_service_install.sh
var linuxServiceInstallScript string

// What starts the root step as the person: <systemd-run and its arguments>.
//
//go:embed linux_service_root.sh
var linuxServiceRootScript string

// The ends of the two scripts, which no package manager has: the password window was closed, there is none, the file isn't
// the checked one, and a newer service is there already.
const (
	linuxServiceExitClosed   = 91
	linuxServiceExitNoWindow = 92
	linuxServiceExitCheck    = 93
	linuxServiceExitNewer    = 94
)

// This computer.
type linuxServiceComputer struct {
	// "/", and the releases' address: a test has its own
	root     string
	releases string
	// the folder of the package while it is needed
	folder string
	client *http.Client
	check  func(version string, fileName string, sums []byte, sig []byte, sigs []byte) (*ReleaseSignatureCheck, error)
	prompt sidecar.LinuxUnlockLook
	// runs a program of the system's and answers what it printed
	run func(ctx context.Context, name string, args ...string) ([]byte, error)

	// the version of the program that was last asked, by what tells it from another. For one look at a time
	programSeen    string
	programVersion string
}

func newLinuxServiceComputer() *linuxServiceComputer {
	folder, err := os.UserCacheDir()
	if err != nil {
		folder = os.TempDir()
	}
	return &linuxServiceComputer{
		root: "/", releases: linuxServiceReleases, folder: filepath.Join(folder, "urnetwork-service"),
		client: &http.Client{CheckRedirect: linuxServiceRedirect},
		check:  CheckReleaseSignatures, prompt: sidecar.LookLinuxUnlock, run: linuxServiceRun,
	}
}

func linuxServiceRedirect(request *http.Request, via []*http.Request) error {
	if request.URL.Scheme != "https" || 10 <= len(via) {
		return errors.New("a redirect that is not followed")
	}
	return nil
}

// Runs a program of the system's without the app's own environment (the file header).
func linuxServiceRun(ctx context.Context, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	for _, kept := range []string{"HOME", "USER", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(kept); ok {
			command.Env = append(command.Env, kept+"="+value)
		}
	}
	return command.CombinedOutput()
}

func (self *linuxServiceComputer) at(name string) string {
	return filepath.Join(self.root, name)
}

func (self *linuxServiceComputer) has(name string) bool {
	_, err := os.Stat(self.at(name))
	return err == nil
}

func (self *linuxServiceComputer) look(ctx context.Context) (*linuxServiceLook, error) {
	if runtime.GOOS != "linux" && self.root == "/" {
		return nil, errors.New("not a Linux computer")
	}
	prompt, err := self.prompt(ctx)
	if err != nil {
		return nil, err
	}
	look := &linuxServiceLook{
		prompt: prompt, arch: runtime.GOARCH,
		folder: self.has("run/urnetwork"), flatpak: self.has(".flatpak-info"), systemd: self.has("run/systemd/system"),
	}
	release := "etc/os-release"
	if look.flatpak {
		release = "run/host/os-release"
	}
	fields := self.osRelease(release)
	look.system = fields["ID"]
	look.systems = append([]string{fields["ID"]}, strings.Fields(fields["ID_LIKE"])...)
	// SteamOS and openSUSE's MicroOS don't say it as the ostree systems do
	look.fixedUsr = fields["OSTREE_VERSION"] != "" || self.has("run/ostree-booted") ||
		slices.Contains([]string{"steamos", "opensuse-microos", "opensuse-aeon", "opensuse-kalpa"}, look.system)
	if look.flatpak {
		return look, nil
	}
	look.fixedUsr = look.fixedUsr || errors.Is(linuxServiceWritable(self.at("usr")), syscall.EROFS)
	for _, program := range []string{"apt-get", "dnf", "zypper", "pacman"} {
		if self.has("usr/bin/" + program) {
			look.programs = append(look.programs, program)
		}
	}
	for _, folder := range []string{"usr/lib/urnetwork", "usr/local/lib/urnetwork"} {
		if program := folder + "/urnetworkd"; self.has(program) {
			look.installed, look.fromArchive = true, self.has(folder+"/.install-manifest")
			look.serviceVersion = self.versionOf(ctx, self.at(program))
			break
		}
	}
	return look, nil
}

// The version that the service's program says, asked once for each file that stands there.
func (self *linuxServiceComputer) versionOf(ctx context.Context, program string) string {
	info, err := os.Stat(program)
	if err != nil {
		return ""
	}
	seen := fmt.Sprint(program, info.Size(), info.ModTime().UnixNano())
	if self.programSeen == seen {
		return self.programVersion
	}
	output, err := self.run(ctx, program, "--version")
	if err != nil {
		return ""
	}
	// urnetworkd 2026.12.4-1112000000 (control protocol 1, sdk ...)
	fields := strings.Fields(string(output))
	if len(fields) < 2 || fields[0] != "urnetworkd" {
		return ""
	}
	self.programSeen, self.programVersion = seen, fields[1]
	return self.programVersion
}

func (self *linuxServiceComputer) osRelease(name string) map[string]string {
	fields := map[string]string{}
	encoded, _ := os.ReadFile(self.at(name))
	for line := range strings.Lines(string(encoded)) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			fields[key] = strings.Trim(value, `"'`)
		}
	}
	return fields
}

// One file of the plan's release, at most maxByteCount long.
func (self *linuxServiceComputer) open(ctx context.Context, plan *linuxServicePlan, name string) (io.ReadCloser, int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, self.releases+"/v"+plan.version+"/"+name, nil)
	if err != nil {
		return nil, 0, err
	}
	response, err := self.client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	switch response.StatusCode {
	case http.StatusOK:
		return response.Body, response.ContentLength, nil
	case http.StatusNotFound:
		err = errLinuxServiceNotReleased
	default:
		err = errors.New(response.Status)
	}
	response.Body.Close()
	return nil, 0, err
}

// A small file of the release, nil for one that it doesn't have.
func (self *linuxServiceComputer) small(ctx context.Context, plan *linuxServicePlan, name string) ([]byte, error) {
	body, _, err := self.open(ctx, plan, name)
	if errors.Is(err, errLinuxServiceNotReleased) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, 1<<20))
}

func (self *linuxServiceComputer) download(ctx context.Context, plan *linuxServicePlan, progress func(percent int)) (*linuxServiceDownload, error) {
	signed := [3][]byte{}
	for i, name := range []string{"SHA256SUMS", "SHA256SUMS.sig", "SHA256SUMS.sigs"} {
		var err error
		if signed[i], err = self.small(ctx, plan, name); err != nil {
			return nil, err
		}
	}
	if signed[0] == nil {
		return nil, errLinuxServiceNotReleased
	}
	// a file that the list doesn't name isn't of this release
	if !bytes.Contains(signed[0], []byte("  "+plan.file+"\n")) {
		return nil, errLinuxServiceNotReleased
	}
	check, err := self.check(plan.version, plan.file, signed[0], signed[1], signed[2])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errLinuxServiceCheck, err)
	}
	if check.Sha256 == "" {
		// an update of the app may go by the download's own hash; what runs as root goes by our signature alone
		return nil, fmt.Errorf("%w: the release is not signed", errLinuxServiceCheck)
	}
	if err := os.RemoveAll(self.folder); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(self.folder, 0o700); err != nil {
		return nil, err
	}
	download := &linuxServiceDownload{path: filepath.Join(self.folder, plan.file), sha256: check.Sha256}
	if err := self.fetch(ctx, plan, download, progress); err != nil {
		self.discard(download)
		return nil, err
	}
	return download, nil
}

func (self *linuxServiceComputer) fetch(ctx context.Context, plan *linuxServicePlan, download *linuxServiceDownload, progress func(percent int)) error {
	body, byteCount, err := self.open(ctx, plan, plan.file)
	if err != nil {
		return err
	}
	defer body.Close()
	file, err := os.OpenFile(download.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	told := -1
	if byteCount <= 0 {
		progress(told)
	}
	written, buffer := int64(0), make([]byte, 64<<10)
	for {
		n, readErr := body.Read(buffer)
		written += int64(n)
		if linuxServicePackageMaxByteCount < written {
			return errLinuxServiceCheck
		}
		hash.Write(buffer[:n])
		if _, err := file.Write(buffer[:n]); err != nil {
			return err
		}
		if percent := int(100 * written / max(byteCount, 1)); 0 < byteCount && told < percent && percent <= 100 {
			told = percent
			progress(percent)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if hex.EncodeToString(hash.Sum(nil)) != download.sha256 {
		return errLinuxServiceCheck
	}
	return file.Close()
}

func (self *linuxServiceComputer) discard(download *linuxServiceDownload) {
	os.RemoveAll(filepath.Dir(download.path))
}

func (self *linuxServiceComputer) install(ctx context.Context, plan *linuxServicePlan, download *linuxServiceDownload) error {
	return self.asRoot(ctx, plan.kind, download.path, download.sha256, strconv.FormatInt(linuxServiceReleaseCode(plan.version), 10), linuxServiceAptKey)
}

func (self *linuxServiceComputer) start(ctx context.Context) error {
	return self.asRoot(ctx, "start")
}

// Runs the script as a unit of the system's, which asks for an administrator's password, and waits for its end. What it
// prints goes to the system's journal: a pipe to this app would end the install with the app.
func (self *linuxServiceComputer) asRoot(ctx context.Context, args ...string) error {
	output, err := self.run(ctx, "/bin/sh", append([]string{
		"-c", linuxServiceRootScript, "sh",
		"systemd-run", "--quiet", "--wait", "--collect", "--unit=" + linuxServiceUnit, "--description=Install the URnetwork service",
		"/bin/sh", "-c", linuxServiceInstallScript, linuxServiceUnit,
	}, args...)...)
	return linuxServiceRootError(output, err)
}

// What systemd-run's end means. Before the unit started it says why; after, its exit is the script's.
func linuxServiceRootError(output []byte, err error) error {
	if err == nil {
		return nil
	}
	said := string(output)
	switch {
	case strings.Contains(said, "Interactive authentication required"), strings.Contains(said, "requires interactive authentication"):
		return errLinuxServiceNoWindow
	case strings.Contains(said, "Access denied"), strings.Contains(said, "timed out"):
		// systemd closes its own window after 25 seconds
		return errLinuxServiceClosed
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case linuxServiceExitClosed:
			return errLinuxServiceClosed
		case linuxServiceExitNoWindow:
			return errLinuxServiceNoWindow
		case linuxServiceExitCheck:
			return errLinuxServiceCheck
		case linuxServiceExitNewer:
			return errLinuxServiceNewer
		}
	}
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(said))
}
