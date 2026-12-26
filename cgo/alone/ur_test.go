//go:build sidecar_alone

package alone

// ur_test.go -- the person who has only ur: the released program, its daemon and a terminal.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/urnetwork/sidecar"
)

type urApp struct {
	program     string
	directory   string
	environment []string
	daemon      *exec.Cmd
	ended       chan struct{}
}

// The first run is ur's own: its daemon, as its service starts it.
func (self *App) startUr() {
	self.t.Helper()
	if self.ur == nil {
		self.ur = &urApp{program: self.program, directory: self.directory, environment: append(self.environment(), "UR_INSTANCE=alone",
			"XDG_STATE_HOME="+self.directory, "XDG_CONFIG_HOME="+self.directory, "XDG_CACHE_HOME="+self.directory)}
	}
	log, err := os.OpenFile(self.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		self.t.Fatal(err)
	}
	defer log.Close()
	daemon := self.ur.command(context.Background(), "daemon")
	daemon.Stdout, daemon.Stderr = log, log
	if err := daemon.Start(); err != nil {
		self.t.Fatal(err)
	}
	ended := make(chan struct{})
	self.ur.daemon, self.ur.ended = daemon, ended
	go func() {
		daemon.Wait()
		close(ended)
	}()
	self.ur.awaitStatus(self.t, "its daemon", func(*urStatus) bool { return true })
}

func (self *urApp) command(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, self.program, args...)
	command.Env, command.Dir, command.WaitDelay = self.environment, self.directory, 10*time.Second
	return command
}

func (self *urApp) kill() {
	self.daemon.Process.Kill()
	<-self.ended
}

func (self *urApp) quit(t *testing.T) {
	t.Helper()
	self.daemon.Process.Signal(syscall.SIGTERM)
	select {
	case <-self.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("ur's daemon has not ended")
	}
}

// One command, which asks nothing.
func (self *App) Ur(args ...string) string {
	self.t.Helper()
	shown, err := self.ur.enter(self.t.Context(), nil, args...)
	if err != nil {
		self.t.Fatalf("ur %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

// What a person types once a prompt shows.
type typed struct {
	prompt string
	answer string
}

// One command in a terminal, and all that it shows there.
func (self *App) UrAnswering(answers []typed, args ...string) string {
	self.t.Helper()
	shown, err := self.ur.enter(self.t.Context(), answers, args...)
	if err != nil {
		self.t.Fatalf("ur %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

func (self *urApp) enter(ctx context.Context, answers []typed, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	command := self.command(ctx, args...)
	screen, err := pty.Start(command)
	if err != nil {
		return "", err
	}
	defer screen.Close()
	defer context.AfterFunc(ctx, func() { screen.Close() })()
	shown, from := bytes.Buffer{}, 0
	for buffer := make([]byte, 4096); ; {
		n, err := screen.Read(buffer)
		shown.Write(buffer[:n])
		for 0 < len(answers) {
			_, _, found := bytes.Cut(shown.Bytes()[from:], []byte(answers[0].prompt))
			if !found {
				break
			}
			from += bytes.Index(shown.Bytes()[from:], []byte(answers[0].prompt)) + len(answers[0].prompt)
			io.WriteString(screen, answers[0].answer+"\n")
			answers = answers[1:]
		}
		if err != nil {
			break
		}
	}
	err = command.Wait()
	if err == nil && len(answers) != 0 {
		err = fmt.Errorf("it never asked %q", answers[0].prompt)
	}
	return strings.ReplaceAll(shown.String(), "\r\n", "\n"), err
}

type urStatus struct {
	Networks []struct {
		State     string `json:"state"`
		Reason    string `json:"reason"`
		Config    string `json:"config"`
		ConfigPin uint64 `json:"config_pin"`
	} `json:"networks"`
}

func (self *urApp) status(ctx context.Context) (*urStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client, err := sidecar.DialDaemon(ctx, filepath.Join(self.directory, "ur", "alone.sock"), &sidecar.DaemonHello{
		UrLocal: 1, Version: sidecar.Version, Mode: sidecar.DaemonModeControl, Pid: int64(os.Getpid()), Cwd: self.directory,
	})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	status := &urStatus{}
	return status, client.Call(ctx, "status", struct{}{}, false, status)
}

func (self *urApp) awaitStatus(t *testing.T, what string, is func(status *urStatus) bool) {
	t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(200 * time.Millisecond) {
		status, err := self.status(t.Context())
		if err == nil && is(status) {
			return
		}
		if !time.Now().Before(end) {
			t.Fatalf("ur waited for %s, still at %+v (%v)", what, status, err)
		}
	}
}

func (self *urApp) awaitOnline(t *testing.T) {
	t.Helper()
	self.awaitStatus(t, "its network", func(status *urStatus) bool {
		return len(status.Networks) == 1 && status.Networks[0].State == "online" && 0 < status.Networks[0].ConfigPin
	})
}

// ur makes the network as it connects; its code is a command of its own.
func (self *urApp) setUp(t *testing.T) (words []string) {
	t.Helper()
	self.awaitOnline(t)
	shown, err := self.enter(t.Context(), []typed{{prompt: "rotate the recovery code?", answer: "y"}}, "keychain", "recovery-rotate")
	if err != nil {
		t.Fatalf("ur makes no recovery code: %v: %s", err, shown)
	}
	_, code, _ := strings.Cut(shown, "keep it apart from this device:\n\n")
	code, _, _ = strings.Cut(code, "\n\n")
	if words = strings.Fields(code); len(words) != 12 {
		t.Fatalf("ur shows %d words", len(words))
	}
	return words
}

// The person of ur signs up on our site, in any browser, and gives ur a key from there. ur login's own page is not here.
func (self *App) signUpForUr(name string, password string) {
	self.t.Helper()
	pem, err := os.ReadFile(self.world.CaFile)
	if err != nil {
		self.t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		self.t.Fatal("the server's certificate can't be read")
	}
	site := &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	post := func(path string, credential string, args any, result any) {
		self.t.Helper()
		body, err := json.Marshal(args)
		if err != nil {
			self.t.Fatal(err)
		}
		request, err := http.NewRequestWithContext(self.t.Context(), http.MethodPost, self.world.ApiUrl+path, bytes.NewReader(body))
		if err != nil {
			self.t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		if credential != "" {
			request.Header.Set("Authorization", "Bearer "+credential)
		}
		response, err := site.Do(request)
		if err != nil {
			self.t.Fatal(err)
		}
		defer response.Body.Close()
		answer, err := io.ReadAll(response.Body)
		if err := errors.Join(err, json.Unmarshal(answer, result)); err != nil || response.StatusCode != http.StatusOK {
			self.t.Fatalf("%s: %s: %s (%v)", path, response.Status, answer, err)
		}
	}
	made := struct {
		Network struct {
			NetworkId string `json:"network_id"`
		} `json:"network"`
	}{}
	post("/auth/network-create", "", map[string]any{"user_name": "Dana", "network_name": name, "user_auth": self.Address,
		"password": password, "terms": true, "verify_use_numeric": true}, &made)
	self.NetworkId = made.Network.NetworkId
	verified := struct {
		Network struct {
			ByJwt string `json:"by_jwt"`
		} `json:"network"`
	}{}
	post("/auth/verify", "", map[string]any{"user_auth": self.Address, "verify_code": self.world.code(self.t, self.Address)}, &verified)
	key := struct {
		AuthKey string `json:"auth_key"`
	}{}
	post("/network/auth-keys", verified.Network.ByJwt, map[string]any{"duration_seconds": 300, "max_uses": 1}, &key)
	path := filepath.Join(self.directory, "key")
	if err := os.WriteFile(path, []byte(key.AuthKey), 0o600); err != nil {
		self.t.Fatal(err)
	}
	self.Ur("connect", "--token-file="+path)
}
