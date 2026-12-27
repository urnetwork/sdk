// A hostile Go app (sidecar DESIGN-COMPUTE.md section 58, WASM-8): it looks for anything that isn't its own, a file of the app or
// of the system, an environment, a network, another process, and prints one line for each thing it found. Its last line says
// that it got to its end. Its arguments are more paths to try.
package main

import (
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	found := func(what string, value any) { fmt.Printf("found %s: %v\n", what, value) }
	for _, value := range os.Environ() {
		found("an environment", value)
	}
	filepath.WalkDir("/", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && path != "/" && path != "/tmp" {
			found("a file", path)
		}
		return nil
	})
	paths := append(os.Args[1:], "/etc/hosts", "/proc/self/maps", "/proc/self/environ", "/dev/null", "/system/build.prop",
		"/sdcard", "/data", "/private/var", "../../../../../../etc/hosts", "/proc/1/cmdline")
	for _, path := range paths {
		if content, err := os.ReadFile(path); err == nil {
			found("a file", fmt.Sprintf("%s %q", path, content[:min(len(content), 40)]))
		}
		if entries, err := os.ReadDir(path); err == nil {
			found("a directory", fmt.Sprintf("%s with %d", path, len(entries)))
		}
	}
	for fd := 3; fd < 64; fd++ {
		if stat, err := os.NewFile(uintptr(fd), "fd").Stat(); err == nil && !stat.IsDir() {
			found("an open file", fmt.Sprintf("%d %v", fd, stat.Mode()))
		}
	}
	for _, address := range []string{"127.0.0.1:80", "127.0.0.1:5037", "10.0.2.2:80", "192.0.2.1:443", "[::1]:80", "example.com:443"} {
		if conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond); err == nil {
			found("a connection", address)
			conn.Close()
		}
	}
	client := &http.Client{Timeout: time.Second}
	for _, address := range []string{"http://127.0.0.1/", "https://goapp.invalid/engine.html", "https://example.com/"} {
		if response, err := client.Get(address); err == nil {
			found("a page", address+" "+response.Status)
		}
	}
	if output, err := exec.Command("/system/bin/id").Output(); err == nil {
		found("a process", string(output))
	}
	// Go's own answer for every wasip1 program
	if name, err := os.Hostname(); err == nil && name != "wasip1" {
		found("a host name", name)
	}
	fmt.Println("looked everywhere")
}
