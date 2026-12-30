//go:build sidecar_alone

// legs <leg> <overlay.json> <out.json>: how the journeys' program of a phone's or the Mac's app is built on Linux with the
// files that app is built with. It asks the repositories' own build lines which files the app's real build has and this
// one doesn't, and the other way round. Each of the app's comes into the overlay as it stands, but for its build line, and
// each that only this computer would add goes. Files that are the system itself stay this computer's: they are named in
// stays with the reason. It stops at a file that nothing here names, so no app's build moves away from its journeys unseen.
//
// Run in sdk/cgo. The overlay it starts from is the one every program of the journeys has.
package main

import (
	"encoding/json"
	"fmt"
	"go/build"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type leg struct {
	// the app's own build (sdk/build/Makefile)
	goos string
	tags []string
	// files of the app's build that come in, and of this computer's that go, as regular expressions over <repository>/<file>
	on, off string
}

// What automatic approvals run on, which these three apps have in their own process.
const checkOn, checkOff = `|^sidecar/(infer_engine_classify_ort(_unix)?|safety_bundled_ort)\.go$`, `|^sidecar/safety_bundled_none\.go$`

// Where the keys of a device that forwards mail are kept: these three apps hand their system's key store over.
const keysOn, keysOff = `|^sdk/device_sidecar_forward_keystore_default_other\.go$`, `|^sdk/device_sidecar_forward_keystore_default_linux\.go$`

// The engine for models of the device, which these three apps have in their own process.
const engineOn, engineOff = `|^sidecar/infer_engine_(litert(_unix)?|bundled_litert)\.go$`, `|^sidecar/infer_engine_bundled_none\.go$`

const phoneOn = `^sidecar/(harness_(cgroup|host_jobserver|host_prefetch|priority|meter)|listeners_discover(_netns)?|infer_engine_(caps|confine)|state_machine)_other\.go$|` +
	`^sdk/(device_local_extender|sidecar_daemon_host|sidecar_remote_dial)_mobile\.go$|^sdk/sidecar_(storage_engines_app|file_links_daemon_none)\.go$`

const phoneOff = `^sidecar/(harness_(cgroup|host_jobserver|host_prefetch|priority|meter|pressure)|listeners_discover(_netns)?|infer_engine_(caps|confine)|state_machine|settings_leg)_(linux|other)\.go$|` +
	`^sidecar/(daemon_(client|hello|lock_unix|socket_unix)|identity_erase_left_desktop|evs_store_log_custody|evs_local_object_linux)\.go$|^sidecar/(goapp/tool_process\.go|goappbuilder/|goappengine/|tlsacme/)|` +
	`^sdk/(device_local_extender_native|linux_service_\w+|sidecar_connections_daemon|sidecar_daemon_host(_unix)?|sidecar_file_links_daemon|sidecar_linux_service_install|sidecar_plans_daemon|sidecar_remote_dial)\.go$|` +
	`^sdk/cgo/in_app_daemon\.go$`

var legs = map[string]*leg{
	"android": {goos: "android", tags: []string{"sdk_mobile_bind"},
		on:  phoneOn + `|^sidecar/(settings_leg|storage_clock)_android\.go$` + checkOn + engineOn + keysOn,
		off: phoneOff + `|^sidecar/(storage_clock_linux|harness_cgroup)\.go$` + checkOff + engineOff + keysOff},
	"ios": {goos: "ios", tags: []string{"sdk_mobile_bind"},
		on:  phoneOn + `|^sidecar/settings_leg_ios\.go$` + checkOn + engineOn + keysOn,
		off: phoneOff + checkOff + engineOff + keysOff},
	"mac": {goos: "darwin", tags: []string{"sdk_mobile_bind", "macos"},
		on:  `^sidecar/(file_folder_disk|file_folder_watch|file_open_folders|thread_folder_coverage_desktop)\.go$|^sdk/(sidecar_approvals_unlock_mac|sidecar_assistants_mac|sidecar_human_input_unlock_mac|sidecar_names_here_mac|sidecar_storage_engines_app)\.go$` + checkOn + engineOn + keysOn,
		off: `^sidecar/evs_(local_object_linux|store_log_custody)\.go$|^sdk/sidecar_(approvals_unlock|assistants|human_input_unlock|names_here)_other\.go$|^sdk/cgo/in_app_daemon\.go$` + checkOff + engineOff + keysOff},
}

// Files of the app's build whose question this computer answers by a call of its own: the text that stands in their place.
var answers = map[string]map[string]string{
	"mac": {"sidecar/nativehost/app_peer_other.go": macBrowserPeer},
}

// nativehost/app_peer_darwin.go by Linux's call: the other end is a program of this person's.
const macBrowserPeer = `package nativehost

import (
	"errors"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func checkAppPeer(conn net.Conn) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a unix socket")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		peer, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if int(peer.Uid) != os.Getuid() {
		return errors.New("a peer of another uid")
	}
	return nil
}
`

// What stays this computer's in every leg, and why.
var stays = []struct{ files, why string }{
	{`^connect/`, "sockets, disks and the clock of the system itself"},
	{`^sidecar/(cli|sidecartest|smtpedgeservice|smtpproof)/`, "no app of these three has it"},
	{`^sidecar/enclave/image/`, "a cloud computer's image and what tests it: programs of their own, which no app has"},
	{`^sidecar/(git_file_clone|git_stat|storage_fs|storage_clock|infer_download_space|rg_walk_workspace_link_search|state_machine|mcp/restore_ctime|goappengine/memory_free|file_internet_mark|listeners_discover)_(linux|darwin|other)\.go$`, "the system's own files and calls"},
	{`^sidecar/(file_internet_mark|listeners_discover_netns_(linux|other)|person_home|person_home_other)\.go$`, "the system's own files and calls"},
	{`^sidecar/(daemon_(peercred|proc)|mcp/(harness_uninstall_directory|restore_rename)|scrub_store_open)_(linux|darwin)\.go$`, "the system's own files and calls"},
	{`^sidecar/harness_\w+_(linux|darwin|other)\.go$`, "how the system starts and measures a program"},
	{`^sidecar/infer_engine_\w+\.go$`, "how the system confines the engine and opens a library of another kind"},
	{`^sidecar/provider_key_roots(_android)?\.go$`, "Android's folder of certificate authorities, which this computer hasn't"},
	{`^sidecar/(evs_export_sync|mail_attachment_mark|nativehost/app_peer|program_import_room_layer|tls_names_boot)_(linux|darwin|other)\.go$`, "the system's own files and calls"},
	{`^sidecar/(internal/fileevents|macfolders)/`, "a Mac's own folder events"},
	{`^sdk/(glog|goroutine_stacks|local_route_nat_stats|memory_peak_diag)_\w+\.go$|^sdk/stderr_\w+\.go$`, "the system's log and measures"},
	{`^sdk/(goroutine_profile_pprof|heap_profile_diag_pprof|memory_owner_census|memory_stats_pprof)\.go$`, "the system's log and measures"},
	{`^sdk/(hotspot|internal/storesync)/`, "the system's network names and disks"},
	{`^sdk/sidecar_local_(mac|other)\.go$`, "it stands on a Mac's own folder events"},
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func main() {
	if len(os.Args) != 4 || legs[os.Args[1]] == nil {
		fail("legs android|ios|mac <overlay.json> <out.json>")
	}
	leg, out := legs[os.Args[1]], os.Args[3]
	overlay := struct{ Replace map[string]string }{}
	content, err := os.ReadFile(os.Args[2])
	if err == nil {
		err = json.Unmarshal(content, &overlay)
	}
	if err != nil {
		fail("%s", err)
	}
	real, here := build.Default, build.Default
	real.GOOS, real.CgoEnabled, real.BuildTags = leg.goos, true, leg.tags
	here.CgoEnabled, here.BuildTags = true, append([]string{"sidecar_alone"}, leg.tags...)
	on, off := regexp.MustCompile(leg.on), regexp.MustCompile(leg.off)
	buildLine := regexp.MustCompile(`(?m)^//go:build .*\n`)
	came, went, unknown := []string{}, []string{}, []string{}
	for repo, folder := range map[string]string{"sdk": "..", "sidecar": "../../sidecar", "connect": "../../connect"} {
		root, err := filepath.EvalSymlinks(folder)
		if err == nil {
			root, err = filepath.Abs(root)
		}
		if err != nil {
			fail("%s", err)
		}
		err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if slices.Contains([]string{"testdata", "node_modules", ".git", "alone", "examples"}, entry.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
				return nil
			}
			inReal, err := real.MatchFile(filepath.Dir(file), entry.Name())
			if err != nil {
				return err
			}
			inHere, err := here.MatchFile(filepath.Dir(file), entry.Name())
			if err != nil {
				return err
			}
			name, _ := filepath.Rel(root, file)
			name = path.Join(repo, filepath.ToSlash(name))
			if answer := answers[os.Args[1]][name]; answer != "" && inHere {
				if inReal {
					return fmt.Errorf("the app has %s itself", name)
				}
				answered := out + "." + strings.ReplaceAll(name, "/", "-")
				if err := os.WriteFile(answered, []byte(answer), 0o644); err != nil {
					return err
				}
				overlay.Replace[file] = answered
				came = append(came, name)
				return nil
			}
			switch {
			case inReal == inHere:
			case inReal && on.MatchString(name):
				source, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				if len(buildLine.FindAll(source, -1)) > 1 {
					return fmt.Errorf("%s has two build lines", name)
				}
				// a name whose end is no system's
				copied := out + "." + strings.ReplaceAll(strings.TrimSuffix(name, ".go"), "/", "-") + "_alone.go"
				if err := os.WriteFile(copied, buildLine.ReplaceAll(source, nil), 0o644); err != nil {
					return err
				}
				overlay.Replace[strings.TrimSuffix(file, ".go")+"_alone.go"] = copied
				came = append(came, name)
			case inHere && off.MatchString(name):
				overlay.Replace[file] = ""
				went = append(went, name)
			case !slices.ContainsFunc(stays, func(row struct{ files, why string }) bool {
				return regexp.MustCompile(row.files).MatchString(name)
			}):
				unknown = append(unknown, name)
			}
			return nil
		})
		if err != nil {
			fail("%s", err)
		}
	}
	if 0 < len(unknown) {
		slices.Sort(unknown)
		fail("the %s app's build and its journeys' differ in files that nothing names (sdk/cgo/alone/legs): %s", os.Args[1], strings.Join(unknown, " "))
	}
	content, err = json.MarshalIndent(overlay, "", " ")
	if err == nil {
		err = os.WriteFile(out, content, 0o644)
	}
	if err != nil {
		fail("%s", err)
	}
	slices.Sort(came)
	slices.Sort(went)
	fmt.Printf("%s: came %s\nwent %s\n", os.Args[1], strings.Join(came, " "), strings.Join(went, " "))
}
