//go:build !ios_extension && !js && !sidecar_http && (!ios || macos) && !android

// A desktop's sidecarDaemonHost: what a failed dial means, which ur the app starts, and running it.
//
//	which    the app's own ur first, which its package installs at the app's release, then the one the person installed.
//	         On Linux both must be root's alone to change, their folders included (D-UPD-6): a program that any process
//	         of the person's could swap is never started as the one that approves for them. UrPath is taken as the
//	         app gives it
//	run      `ur app-daemon <command>` answers one JSON object and ends; the daemon it starts is detached from this app
//	         (cli/spawn_*.go), so it outlives it. It gets a short list of the environment and no stdio: an AppImage's
//	         library paths, or a key in the app's environment, would otherwise live on in the daemon
//	sandbox  a sandboxed macOS app and a Flatpak start nothing: what they started would run in their sandbox

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/urnetwork/sidecar"
)

// The variables a started ur keeps, by exact name; LC_ and XDG_ ones too.
var sidecarDaemonEnvironmentNames = map[string]bool{
	"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "LANG": true, "LANGUAGE": true, "TZ": true,
	"TMPDIR": true, "DISPLAY": true, "WAYLAND_DISPLAY": true, "DBUS_SESSION_BUS_ADDRESS": true, "SSH_AUTH_SOCK": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
	// Windows'
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
	"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
	"TEMP": true, "TMP": true, "USERNAME": true, "USERDOMAIN": true, "COMPUTERNAME": true, "COMSPEC": true,
	"PATHEXT": true, "NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true, "OS": true,
}

// PATH of a started ur on a Unix system, since an app's own may name its mount.
const sidecarDaemonUnixPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// What an app-daemon answer may hold, past which it is no answer.
const sidecarDaemonAnswerMaxByteCount = 64 * 1024

type sidecarDaemonDesktop struct{}

func newSidecarDaemonHost() sidecarDaemonHost {
	return &sidecarDaemonDesktop{}
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) version() string {
	return sidecar.Version
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) reasonOf(err error) (string, string) {
	var refusal *sidecar.DaemonHelloRefusal
	switch {
	case errors.As(err, &refusal):
		if refusal.Code == sidecar.DaemonHelloErrorVersionSkew {
			return SidecarDaemonReasonOtherVersion, refusal.Version
		}
		return SidecarDaemonReasonRefused, refusal.Version
	case errors.Is(err, sidecar.ErrDaemonSocketOwner), errors.Is(err, fs.ErrPermission):
		return SidecarDaemonReasonRefused, ""
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		// a killed daemon leaves its socket behind
		return SidecarDaemonReasonNoDaemon, ""
	}
	return SidecarDaemonReasonFailed, ""
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) unlockErrorOf(err error) string {
	err = sidecarRemoteKnown(err, sidecar.ErrDaemonUnlockRefused, sidecar.ErrSidecarPassRefused, sidecar.ErrSidecarPassLimited,
		sidecar.ErrSidecarStoreLocked)
	var refusal *sidecarControlError
	switch {
	case errors.Is(err, sidecar.ErrDaemonUnlockRefused):
		return SidecarDaemonErrorUnlockRefused
	case errors.Is(err, sidecar.ErrSidecarPassLimited):
		return SidecarDaemonErrorTooManyTries
	case errors.Is(err, sidecar.ErrSidecarPassRefused):
		return SidecarDaemonErrorWrongPass
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		return SidecarDaemonErrorStillLocked
	case errors.As(err, &refusal):
		return SidecarDaemonErrorFailed
	}
	return SidecarDaemonErrorDaemonLost
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) canStart() bool {
	switch runtime.GOOS {
	case "darwin":
		return os.Getenv("APP_SANDBOX_CONTAINER_ID") == ""
	case "linux":
		// flatpak writes it into every sandbox
		_, err := os.Stat("/.flatpak-info")
		return err != nil
	}
	return true
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) hasInApp() bool {
	return sidecar.HasInAppDaemon()
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) isInApp() bool {
	return IsSidecarInApp()
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	return sidecarInApp.start(ctx, &sidecar.InAppDaemonArgs{
		Instance:         instance,
		Log:              sidecarInAppLog{},
		UrPath:           urPath,
		HelperDirectory:  helperDirectory,
		PromptWindow:     sidecarInAppPromptOver,
		ProgramsLeaveVpn: sidecarInAppProgramsLeaveVpn(runtime.GOOS),
	})
}

// Whether the VPN's service lets out what the app's process starts, as it does the app's own calls. Linux' tells the app by
// its cgroup, which each program that it starts is born in; Windows' by the app's own program file.
func sidecarInAppProgramsLeaveVpn(goos string) bool {
	return goos == "linux"
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) stopInApp(ctx context.Context) bool {
	return sidecarInApp.stop(ctx)
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) keepsNetwork(instance string, networkId sidecar.Id) (bool, error) {
	return sidecar.SidecarInstanceKeepsNetwork(instance, networkId)
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) left(instance string) (sidecar.SidecarStateLeft, error) {
	left, err := sidecar.SidecarInstanceLeft(instance)
	if errors.Is(err, sidecar.ErrDaemonRunning) {
		err = errSidecarLeftDataInUse
	}
	return left, err
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) eraseLeft(ctx context.Context, instance string, networkIds []sidecar.Id) error {
	err := sidecar.EraseSidecarInstanceLeft(ctx, instance, networkIds, sidecar.SidecarActConfirmed)
	if errors.Is(err, sidecar.ErrDaemonRunning) {
		return errSidecarLeftDataInUse
	}
	return err
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) findUr(urPath string) (string, string) {
	if urPath != "" {
		stamp := ""
		if filepath.IsAbs(urPath) {
			stamp = sidecarDaemonFileStamp(urPath)
		}
		if stamp == "" {
			return "", ""
		}
		return urPath, stamp
	}
	for _, path := range sidecarDaemonUrPaths() {
		stamp := sidecarDaemonFileStamp(path)
		if stamp == "" || (runtime.GOOS == "linux" && !sidecarDaemonRootOwned(path)) {
			continue
		}
		return path, stamp
	}
	return "", ""
}

// Where this system's packages put ur, the app's own first.
func sidecarDaemonUrPaths() []string {
	beside := func(elements ...string) []string {
		executable, err := os.Executable()
		if err != nil {
			return nil
		}
		return []string{filepath.Join(append([]string{filepath.Dir(executable)}, elements...)...)}
	}
	switch runtime.GOOS {
	case "linux":
		return []string{"/usr/lib/urnetwork/ur", "/usr/local/lib/urnetwork/ur", "/usr/local/bin/ur", "/usr/bin/ur"}
	case "darwin":
		// <app>/Contents/MacOS/<app> and <app>/Contents/Helpers/ur.app
		return append(beside("..", "Helpers", "ur.app", "Contents", "MacOS", "ur"), "/usr/local/bin/ur")
	case "windows":
		paths := beside("ur.exe")
		if directory := os.Getenv("LOCALAPPDATA"); directory != "" {
			paths = append(paths, filepath.Join(directory, "Programs", "URnetwork", "ur.exe"))
		}
		return paths
	}
	return nil
}

// Names the file path leads to now, "" where it is no program.
func sidecarDaemonFileStamp(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return ""
	}
	return fmt.Sprintf("%s %d %d", resolved, info.Size(), info.ModTime().UnixNano())
}

// See sidecarDaemonHost.
func (self *sidecarDaemonDesktop) runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error) {
	command := exec.CommandContext(ctx, path, args...)
	command.Env = sidecarDaemonEnvironment(os.Environ())
	command.Dir = sidecarDaemonDirectory()
	command.SysProcAttr = sidecarDaemonProcessAttributes()
	command.WaitDelay = time.Second
	output := &bytes.Buffer{}
	command.Stdout = &sidecarDaemonAnswerWriter{buffer: output}
	if err := command.Run(); err != nil {
		return nil, err
	}
	answer := &sidecarDaemonUrAnswer{}
	if err := json.Unmarshal(output.Bytes(), answer); err != nil || answer.Result == "" {
		return nil, errors.New("ur app-daemon gave no answer")
	}
	return answer, nil
}

// Where a started ur begins, and so the daemon: a folder that stays, never the app's own, which its next update replaces.
func sidecarDaemonDirectory() string {
	if runtime.GOOS != "windows" {
		return "/"
	}
	return os.Getenv("SYSTEMDRIVE") + `\`
}

// Keeps an answer's first bytes and refuses the rest.
type sidecarDaemonAnswerWriter struct {
	buffer *bytes.Buffer
}

func (self *sidecarDaemonAnswerWriter) Write(data []byte) (int, error) {
	if sidecarDaemonAnswerMaxByteCount < self.buffer.Len()+len(data) {
		return 0, errors.New("ur app-daemon's answer is too long")
	}
	return self.buffer.Write(data)
}

// The part of environment a started ur gets.
func sidecarDaemonEnvironment(environment []string) []string {
	kept := []string{}
	for _, entry := range environment {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		if sidecarDaemonEnvironmentNames[upper] || strings.HasPrefix(upper, "LC_") || strings.HasPrefix(upper, "XDG_") ||
			(runtime.GOOS == "windows" && upper == "PATH") {
			kept = append(kept, entry)
		}
	}
	if runtime.GOOS != "windows" {
		kept = append(kept, sidecarDaemonUnixPath)
	}
	return kept
}
