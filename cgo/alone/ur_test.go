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
	"regexp"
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
	// the person's sign-in on our site, until ur has a key from there
	credential string
	// all that its commands showed
	shown string
}

// The first run is ur's own: its daemon, as its service starts it.
func (self *App) startUr() {
	self.t.Helper()
	if self.ur == nil {
		self.ur = &urApp{program: self.program, directory: self.directory}
	}
	self.ur.environment = append(self.environment(), "UR_INSTANCE=alone",
		"XDG_STATE_HOME="+self.directory, "XDG_CONFIG_HOME="+self.directory, "XDG_CACHE_HOME="+self.directory,
		"SSL_CERT_FILE="+self.world.CaFile)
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
	// the last ones alone: the command may end without this prompt
	optional bool
	// what the person does, before they type an answer if there is one, once the screen shows all that it takes: false until then
	does func(shown string) bool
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

// The question at the end of what a command shows, "" for none.
func unanswered(shown []byte) string {
	for _, prompt := range []string{"[y/N] ", "[y/n] ", "Password: ", "(not shown): "} {
		if bytes.HasSuffix(shown, []byte(prompt)) {
			line := shown[bytes.LastIndexByte(shown, '\n')+1:]
			return string(line)
		}
	}
	return ""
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
			if does := answers[0].does; does != nil {
				if !does(strings.ReplaceAll(shown.String(), "\r\n", "\n")) {
					break
				}
				if answers[0].answer != "" {
					io.WriteString(screen, answers[0].answer+"\n")
				}
				from, answers = shown.Len(), answers[1:]
				continue
			}
			at := bytes.Index(shown.Bytes()[from:], []byte(answers[0].prompt))
			if at < 0 {
				break
			}
			from += at + len(answers[0].prompt)
			io.WriteString(screen, answers[0].answer+"\n")
			answers = answers[1:]
		}
		if asked := unanswered(shown.Bytes()[from:]); err == nil && len(answers) == 0 && asked != "" {
			// the journey has no answer to it, so the command would only stand there until its time is over
			command.Process.Kill()
			command.Wait()
			text := strings.ReplaceAll(shown.String(), "\r\n", "\n")
			self.shown += text
			return text, fmt.Errorf("it asks %q, and the journey has no answer to that", asked)
		}
		if err != nil {
			break
		}
	}
	err = command.Wait()
	if err == nil && len(answers) != 0 && !answers[0].optional {
		err = fmt.Errorf("it never asked %q", answers[0].prompt)
	}
	text := strings.ReplaceAll(shown.String(), "\r\n", "\n")
	self.shown += text
	return text, err
}

type urStatus struct {
	Networks []struct {
		State     string `json:"state"`
		Reason    string `json:"reason"`
		Config    string `json:"config"`
		ConfigPin uint64 `json:"config_pin"`
		SidecarId string `json:"sidecar_id"`
		Standing  struct {
			NoCode    bool `json:"no_code"`
			CodeWaits bool `json:"code_waits"`
		} `json:"standing"`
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

// The person of ur signs up on our site, in any browser. ur starts their network as it connects, by the plan they have then,
// so it gets its key from there at the set-up.
func (self *App) signUpForUr(name string) {
	self.t.Helper()
	made := struct {
		Network struct {
			NetworkId string `json:"network_id"`
		} `json:"network"`
	}{}
	self.site("/auth/network-create", "", map[string]any{"user_name": "Dana", "network_name": name, "user_auth": self.Address,
		"password": self.password, "terms": true, "verify_use_numeric": true}, &made)
	self.NetworkId = made.Network.NetworkId
	verified := siteSignIn{}
	self.site("/auth/verify", "", map[string]any{"user_auth": self.Address, "verify_code": self.world.code(self.t, self.Address)}, &verified)
	self.ur.credential = verified.Network.ByJwt
}

func (self *App) setUpUr() (words []string) {
	self.t.Helper()
	if credential := self.ur.credential; credential != "" {
		self.ur.credential = ""
		self.connectUr(credential)
	}
	return self.ur.setUp(self.t)
}

type siteSignIn struct {
	Network struct {
		ByJwt string `json:"by_jwt"`
	} `json:"network"`
}

// The person signs in on our site with their address and password.
func (self *App) siteSignIn() (credential string) {
	self.t.Helper()
	signedIn := siteSignIn{}
	self.site("/auth/login-with-password", "", map[string]any{"user_auth": self.Address, "password": self.password, "verify_otp_numeric": true}, &signedIn)
	if signedIn.Network.ByJwt == "" {
		self.t.Fatal("the password signs nobody in")
	}
	return signedIn.Network.ByJwt
}

// The person signs in on the terminal, for the one command that asks.
func (self *App) personSigningIn() []typed {
	return []typed{{prompt: "or a seed phrase: ", answer: self.Address}, {prompt: "Password: ", answer: self.password}}
}

// Gives ur a key that the person made on our site.
func (self *App) connectUr(credential string) {
	self.t.Helper()
	self.Ur("connect", "--token-file="+self.keyForUr(credential))
}

// ur tells a person outside the beta so, and holds no network.
func (self *App) requireUrOutside() {
	self.t.Helper()
	shown, err := self.ur.enter(self.t.Context(), nil, "connect", "--token-file="+self.keyForUr(self.ur.credential))
	if err == nil || !strings.Contains(shown, "not in the preview") {
		self.t.Fatalf("ur connects for an account outside the beta (%v): %s", err, shown)
	}
	self.ur.awaitStatus(self.t, "no network", func(status *urStatus) bool { return len(status.Networks) == 0 })
}

func (self *App) keyForUr(credential string) (path string) {
	self.t.Helper()
	key := struct {
		AuthKey string `json:"auth_key"`
	}{}
	self.site("/network/auth-keys", credential, map[string]any{"duration_seconds": 300, "max_uses": 1}, &key)
	path = filepath.Join(self.directory, "key")
	if err := os.WriteFile(path, []byte(key.AuthKey), 0o600); err != nil {
		self.t.Fatal(err)
	}
	return path
}

// One call of our site's own, with the person's sign-in there.
func (self *App) site(path string, credential string, args any, result any) {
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
	defer site.CloseIdleConnections()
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

var urSignInPrompt = regexp.MustCompile(`and enter the code:\n\n  (\S+)\n\nApprove only if the page shows this code:\n\n  (\S+)\n`)

// One command that signs the person in by a code. They open our site on any device with a browser, enter the code there, see
// that the page and the terminal show the same second code, and say yes. more is what the command asks after it.
func (self *App) UrSigningIn(more []typed, args ...string) (shown string) {
	self.t.Helper()
	shown, err := self.UrTrySigningIn(more, args...)
	if err != nil {
		self.t.Fatalf("ur %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

// UrSigningIn, for a command that may refuse what the person asks after it.
func (self *App) UrTrySigningIn(more []typed, args ...string) (shown string, err error) {
	self.t.Helper()
	return self.ur.enter(self.t.Context(), append([]typed{self.signingIn()}, more...), append(args, "--device")...)
}

// The code that a command shows for our site, and what the person does with it there.
func (self *App) signingIn() typed {
	self.t.Helper()
	return typed{prompt: "a code for our site", does: func(shown string) bool {
		codes := urSignInPrompt.FindStringSubmatch(shown)
		if codes == nil {
			return false
		}
		credential, asks := self.siteSignIn(), map[string]any{"user_code": codes[1]}
		consent := struct {
			AdminCommand *struct {
				Receipt     string `json:"consent_receipt"`
				ConsentCode string `json:"consent_code"`
			} `json:"admin_command"`
		}{}
		self.site("/oauth/device_consent", credential, asks, &consent)
		if consent.AdminCommand == nil || consent.AdminCommand.ConsentCode != codes[2] {
			self.t.Errorf("the page shows another code than ur's %s: %+v", codes[2], consent.AdminCommand)
			return true
		}
		asks["consent_receipt"], asks["approve"] = consent.AdminCommand.Receipt, true
		decided := struct {
			Approved bool `json:"approved"`
		}{}
		if self.site("/oauth/device_approve", credential, asks, &decided); !decided.Approved {
			self.t.Error("the page didn't take the yes")
		}
		return true
	}}
}
