//go:build sidecar_alone

package alone

// ur_test.go -- the person who has only ur: the released program, its daemon and a terminal.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	// starts its app where nothing has yet, nil for a ur without a daemon of its own
	begin  func()
	daemon *exec.Cmd
	ended  chan struct{}
	// the network that ur has yet to connect to, "" once it did
	network string
	// all that its commands showed
	shown string
	// the last of them, with what it showed
	last string
	// its person let this computer receive the network's mail, which ur asks with the first address (MakeAddress)
	receives bool
}

// The service manager of a person's login (systemctl --user), which the journeys' computer has once for all of them. It takes a
// unit that ur wrote; the daemon itself runs already, as its service starts it (startUr).
const serviceManager = `#!/bin/sh
[ "$1" = --user ] || exec /usr/bin/systemctl "$@"
shift
case "$1" in
daemon-reload) exit 0 ;;
enable)
	for unit; do :; done
	for file in "$XDG_CONFIG_HOME/systemd/user/$unit" "$XDG_CONFIG_HOME/systemd/user/$unit.service"; do
		[ ! -s "$file" ] || exit 0
	done
	echo "Failed to enable unit: Unit $unit does not exist" >&2
	exit 1
	;;
esac
echo "this journey's service manager doesn't know $*" >&2
exit 1
`

// What ur asks of the login itself (loginctl) on a computer with no screen, as here: that its service goes on when nobody is
// signed in.
const loginManager = `#!/bin/sh
[ "$*" != enable-linger ] || exit 0
echo "this journey's login doesn't know $*" >&2
exit 1
`

// The first run is ur's own: its daemon, as its service starts it.
func (self *App) startUr() {
	self.t.Helper()
	manager := self.t.TempDir()
	for name, program := range map[string]string{"systemctl": serviceManager, "loginctl": loginManager} {
		if err := os.WriteFile(filepath.Join(manager, name), []byte(program), 0o700); err != nil {
			self.t.Fatal(err)
		}
	}
	self.ur.environment = append(self.environment(), "PATH="+manager+":/usr/local/bin:/usr/bin:/bin", "UR_INSTANCE=alone",
		"XDG_STATE_HOME="+self.directory, "XDG_CONFIG_HOME="+self.directory, "XDG_CACHE_HOME="+self.directory)
	// ur asks the platform's store alone, also for our server
	if self.world.TrustFile == "" {
		self.ur.environment = append(self.ur.environment, "SSL_CERT_FILE="+self.world.CaFile)
	}
	log, err := os.OpenFile(self.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		self.t.Fatal(err)
	}
	defer log.Close()
	// begin waits for this start, so what the start itself runs doesn't ask for one
	starting := &urApp{program: self.ur.program, directory: self.ur.directory, environment: self.ur.environment}
	daemon := starting.command(context.Background(), "daemon")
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
	starting.awaitStatus(self.t, "its daemon", func(*urStatus) bool { return true })
}

func (self *urApp) started() {
	if self.begin != nil {
		self.begin()
	}
}

func (self *urApp) command(ctx context.Context, args ...string) *exec.Cmd {
	self.started()
	command := exec.CommandContext(ctx, self.program, args...)
	command.Env, command.Dir, command.WaitDelay = self.environment, self.directory, 10*time.Second
	return command
}

func (self *urApp) kill() {
	self.started()
	self.daemon.Process.Kill()
	<-self.ended
}

func (self *urApp) quit(t *testing.T) {
	t.Helper()
	self.started()
	self.daemon.Process.Signal(syscall.SIGTERM)
	select {
	case <-self.ended:
	case <-time.After(30 * time.Second):
		// Go's runtime writes what each goroutine waits for, and ends the program
		self.daemon.Process.Signal(syscall.SIGQUIT)
		defer time.AfterFunc(10*time.Second, func() { self.daemon.Process.Kill() }).Stop()
		<-self.ended
		t.Fatalf("ur's daemon has not ended; what still closes:\n%s", stillCloses(filepath.Join(self.directory, "app.log")))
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
	// what refused them there, "" for nothing: the command can't go on then, and the person ends it
	refused *string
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

// The question at the end of what a command shows, "" for none. After an answer, shown begins behind the words that it was given to,
// and the rest of their line is still that question's.
func unanswered(shown []byte, answered bool) string {
	for _, prompt := range []string{"[y/N] ", "[y/n] ", "Password: ", "(not shown): ", "answer later: ", "[once/run/save] "} {
		if !bytes.HasSuffix(shown, []byte(prompt)) {
			continue
		}
		start := bytes.LastIndexByte(shown, '\n') + 1
		if answered && start == 0 {
			return ""
		}
		return string(shown[start:])
	}
	return ""
}

func TestUrsQuestionIsAnsweredOnce(t *testing.T) {
	for _, each := range []struct {
		shown    string
		answered bool
		asked    string
	}{
		{"This makes your code.\r\nrotate the recovery code? [y/N] ", false, "rotate the recovery code? [y/N] "},
		// the answer went to "rotate the recovery code?"
		{" [y/N] ", true, ""},
		{" [y/N] y\r\nPassword: ", true, "Password: "},
		{"Password: ", false, "Password: "},
		{" [y/N] y\r\nthe code: words\r\n", true, ""},
	} {
		if asked := unanswered([]byte(each.shown), each.answered); asked != each.asked {
			t.Errorf("after %q it asks %q, not %q", each.shown, asked, each.asked)
		}
	}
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
	shown, from, refusal := bytes.Buffer{}, 0, ""
	for buffer := make([]byte, 4096); ; {
		n, err := screen.Read(buffer)
		shown.Write(buffer[:n])
		for 0 < len(answers) {
			if does := answers[0].does; does != nil {
				if !does(strings.ReplaceAll(shown.String(), "\r\n", "\n")) {
					break
				}
				if refused := answers[0].refused; refused != nil && *refused != "" {
					io.WriteString(screen, "\x03")
					refusal, answers = *refused, nil
					break
				}
				if answers[0].answer != "" {
					io.WriteString(screen, answers[0].answer+"\n")
				}
				from, answers = shown.Len(), answers[1:]
				continue
			}
			// a question that wasn't asked is passed over once the next one stands there
			at := bytes.Index(shown.Bytes()[from:], []byte(answers[0].prompt))
			for i := 1; at < 0 && i < len(answers) && answers[i-1].optional && answers[i].does == nil; i++ {
				if at = bytes.Index(shown.Bytes()[from:], []byte(answers[i].prompt)); 0 <= at {
					answers = answers[i:]
				}
			}
			if at < 0 {
				break
			}
			from += at + len(answers[0].prompt)
			if strings.HasPrefix(answers[0].prompt, "Password") || strings.HasSuffix(answers[0].prompt, "(not shown): ") ||
				strings.HasPrefix(answers[0].prompt, "(hidden") ||
				strings.HasSuffix(answers[0].prompt, "answer later: ") {
				typeHidden(screen, answers[0].answer)
			} else {
				io.WriteString(screen, answers[0].answer+"\n")
			}
			answers = answers[1:]
		}
		if asked := unanswered(shown.Bytes()[from:], 0 < from); err == nil && len(answers) == 0 && refusal == "" && asked != "" {
			// the journey has no answer to it, so the command would only stand there until its time is over
			command.Process.Kill()
			command.Wait()
			text := strings.ReplaceAll(shown.String(), "\r\n", "\n")
			self.shown, self.last = self.shown+text, strings.Join(args, " ")+": "+text
			return text, fmt.Errorf("it asks %q, and the journey has no answer to that", asked)
		}
		if err != nil {
			break
		}
	}
	err = command.Wait()
	if i := slices.IndexFunc(answers, func(answer typed) bool { return !answer.optional }); err == nil && 0 <= i {
		err = fmt.Errorf("it never asked %q", answers[i].prompt)
	}
	text := strings.ReplaceAll(shown.String(), "\r\n", "\n")
	if refusal != "" {
		text, err = text+refusal, fmt.Errorf("the person ended it, since its sign-in was refused")
	}
	self.shown, self.last = self.shown+text, strings.Join(args, " ")+": "+text
	return text, err
}

type urStatus struct {
	Networks []struct {
		NetworkId string `json:"network_id"`
		State     string `json:"state"`
		Reason    string `json:"reason"`
		Config    string `json:"config"`
		ConfigPin uint64 `json:"config_pin"`
		SidecarId string `json:"sidecar_id"`
		Standing  struct {
			Role      string `json:"role"`
			NoCode    bool   `json:"no_code"`
			CodeWaits bool   `json:"code_waits"`
		} `json:"standing"`
	} `json:"networks"`
}

func (self *urApp) status(ctx context.Context) (*urStatus, error) {
	self.started()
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

// After a Team that the person left, its network may still be listed beside theirs.
func (self *urApp) awaitOnline(t *testing.T, networkId string) {
	t.Helper()
	self.awaitStatus(t, "its network", func(status *urStatus) bool {
		for _, network := range status.Networks {
			if network.NetworkId == networkId {
				return network.State == "online" && 0 < network.ConfigPin
			}
		}
		return false
	})
}

// ur makes the network as it connects; its code is a command of its own.
func (self *urApp) setUp(t *testing.T, networkId string) (words []string) {
	t.Helper()
	self.awaitOnline(t, networkId)
	// ur shows a code only to the person who unlocks this computer
	answers := []typed{{prompt: "rotate the recovery code?", answer: "y"}, {prompt: "Password: ", answer: password(t)}}
	shown, err := self.enter(t.Context(), answers, "keychain", "recovery-rotate")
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
// so it connects at the set-up.
func (self *App) signUpForUr(name string) {
	self.t.Helper()
	self.begin()
	made := struct {
		Network struct {
			NetworkId string `json:"network_id"`
		} `json:"network"`
	}{}
	self.site("/auth/network-create", "", map[string]any{"user_name": "Dana", "network_name": name, "user_auth": self.Address,
		"password": self.password, "terms": true, "verify_use_numeric": true}, &made)
	self.NetworkId = made.Network.NetworkId
	self.site("/auth/verify", "", map[string]any{"user_auth": self.Address, "verify_code": self.world.code(self.t, self.Address)}, &siteSignIn{})
	self.ur.network = self.NetworkId
}

func (self *App) setUpUr() (words []string) {
	self.t.Helper()
	if network := self.ur.network; network != "" {
		self.connectUr(network)
	}
	return self.ur.setUp(self.t, self.NetworkId)
}

type siteSignIn struct {
	Network struct {
		ByJwt string `json:"by_jwt"`
	} `json:"network"`
	VerificationRequired any `json:"verification_required"`
	Error                any `json:"error"`
}

// The person signs in on our site with their address and password.
func (self *App) siteSignIn() (credential string) {
	self.t.Helper()
	signedIn := siteSignIn{}
	self.site("/auth/login-with-password", "", map[string]any{"user_auth": self.Address, "password": self.password, "verify_otp_numeric": true}, &signedIn)
	if signedIn.Network.ByJwt == "" {
		self.t.Fatalf("the password signs nobody in: error %v, verification %v", signedIn.Error, signedIn.VerificationRequired)
	}
	return signedIn.Network.ByJwt
}

// The person signs in on the terminal, for the one command that asks.
func (self *App) personSigningIn() []typed {
	return []typed{{prompt: "\nSign in: ", answer: self.Address}, {prompt: "Password: ", answer: self.password}}
}

// The person's answers to a command that sells: a network that keeps its files itself asks first who buys, unless the page is open
// already.
func (self *App) urSells(answers ...typed) []typed {
	signingIn := self.personSigningIn()
	for i := range signingIn {
		signingIn[i].optional = true
	}
	return append(signingIn, answers...)
}

// ur connects to network, one of the person's, with a key that it made for itself.
func (self *App) connectUr(network string) {
	self.t.Helper()
	self.Ur("connect", "--token-file="+self.keyForUr(network))
	self.ur.network = ""
}

var (
	urKeyPattern  = regexp.MustCompile(`(?m)Use it with ur connect --token on the device:\n(\S+)$`)
	urMadePattern = regexp.MustCompile(`(?m)^made (\S+)$`)
	urYes         = typed{prompt: "[y/N] ", answer: "y"}
	urNo          = typed{prompt: "[y/N] ", answer: "n"}
)

// The key goes into a file of the person's, never into an argument.
func (self *App) keyForUr(network string) (path string) {
	self.t.Helper()
	shown := self.UrAsPerson([]typed{urYes}, "admin", "auth-keys", "create", "--expires=5m", "--network="+network)
	key := urKeyPattern.FindStringSubmatch(shown)
	if key == nil {
		self.t.Fatalf("ur makes no key for this computer: %s", shown)
	}
	path = filepath.Join(self.directory, "key")
	if err := os.WriteFile(path, []byte(key[1]), 0o600); err != nil {
		self.t.Fatal(err)
	}
	return path
}

// One command that signs the person in for itself alone, with their address and password at the terminal. more is what it asks
// after that.
func (self *App) UrAsPerson(more []typed, args ...string) (shown string) {
	self.t.Helper()
	shown, err := self.UrTryAsPerson(more, args...)
	if err != nil {
		self.t.Fatalf("ur %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

// What the network spent, by one command: a network that keeps its files itself has the person allow each read on our site, and
// for any other the server knows the device.
func (self *App) urTryReadingSpend(args ...string) (shown string, err error) {
	self.t.Helper()
	allowing := self.signingIn(args[0])
	allowing.optional = true
	return self.ur.enter(self.t.Context(), []typed{allowing}, append(args, "--device")...)
}

func (self *App) urReadsSpend(args ...string) string {
	self.t.Helper()
	shown, err := self.urTryReadingSpend(args...)
	if err != nil {
		self.t.Fatalf("ur %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

// Waits for what urReadsSpend shows. The server takes a few sign-ins a minute.
func (self *App) awaitUrSpend(what string, is func(shown string) bool, args ...string) {
	self.t.Helper()
	for end := time.Now().Add(waitTimeout); !is(self.urReadsSpend(args...)); time.Sleep(20 * time.Second) {
		if !time.Now().Before(end) {
			self.t.Fatalf("ur waited for %s", what)
		}
	}
}

// UrAsPerson, for a command that may refuse.
func (self *App) UrTryAsPerson(more []typed, args ...string) (shown string, err error) {
	self.t.Helper()
	return self.ur.enter(self.t.Context(), append(self.personSigningIn(), more...), args...)
}

// Reaches our server as a browser or a program of the person's does.
func (self *App) siteClient() *http.Client {
	self.t.Helper()
	pem, err := os.ReadFile(self.world.CaFile)
	if err != nil {
		self.t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		self.t.Fatal("the server's certificate can't be read")
	}
	// from the person's home, as their browser
	dialer := &net.Dialer{}
	if self.home != "" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP("127." + self.home + ".1")}
	}
	return &http.Client{Timeout: time.Minute, Transport: &http.Transport{DialContext: dialer.DialContext, TLSClientConfig: &tls.Config{RootCAs: roots}}}
}

// One call of our site's own, with the person's sign-in there.
func (self *App) site(path string, credential string, args any, result any) {
	self.t.Helper()
	self.siteCall(http.MethodPost, path, credential, args, result)
}

func (self *App) siteCall(method string, path string, credential string, args any, result any) {
	self.t.Helper()
	if status, answer := self.siteAnswerTo(method, path, credential, args, result); status != http.StatusOK {
		self.t.Fatalf("%s: %d: %s", path, status, answer)
	}
}

// As site, for a call that our site may refuse.
func (self *App) siteAnswer(path string, credential string, args any, result any) (status int, said string) {
	self.t.Helper()
	return self.siteAnswerTo(http.MethodPost, path, credential, args, result)
}

func (self *App) siteAnswerTo(method string, path string, credential string, args any, result any) (status int, said string) {
	self.t.Helper()
	site := self.siteClient()
	defer site.CloseIdleConnections()
	// a browser's GET has no body, and our server refuses one
	sent := io.Reader(nil)
	if args != nil {
		body, err := json.Marshal(args)
		if err != nil {
			self.t.Fatal(err)
		}
		sent = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(self.t.Context(), method, self.world.ApiUrl+path, sent)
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
	if err == nil && response.StatusCode == http.StatusOK {
		err = json.Unmarshal(answer, result)
	}
	if err != nil {
		self.t.Fatalf("%s: %s: %s (%v)", path, response.Status, answer, err)
	}
	return response.StatusCode, string(answer)
}

var urSignInPrompt = regexp.MustCompile(`and enter the code:\n\n  (\S+)\n\nOr on another terminal of yours, where ur runs: ur approve login \S+\n\nApprove only if it shows this code:\n\n  (\S+)\n`)

// One command that signs the person in by a code. They answer it on another terminal of theirs, which shows the same second
// code as this one. more is what the command asks after it.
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
	answers := append([]typed{self.signingIn(args[0])}, more...)
	if args[0] == "login" && slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--invite=") }) {
		// what the invitation is for, before the sign-in
		answers = append([]typed{{prompt: "Join this team with your URnetwork sign-in? [y/N] ", answer: "y"}}, answers...)
	}
	return self.ur.enter(self.t.Context(), answers, append(args, "--device")...)
}

// How our server says that somebody's role in a Team hasn't got what they ask for.
const urRoleRefusal = "Your role in this network does not permit this route."

// The code that a command shows, and what the person does with it on another terminal: ur says there what is asked and in which
// network. An act of a Team is allowed in the Team, and whose role hasn't got it is told so on that terminal.
func (self *App) signingIn(act string) typed {
	self.t.Helper()
	refused := ""
	return typed{prompt: "a code for another device", refused: &refused, does: func(shown string) bool {
		codes := urSignInPrompt.FindStringSubmatch(shown)
		if codes == nil {
			return false
		}
		answer, says := "n", "not allowed: "
		if self.Person(Ask{Kind: "consent", Act: act}) {
			answer, says = "y", "\nallowed: "
		}
		args := []string{"approve", "login", codes[1]}
		if self.NetworkId != "" {
			args = append(args, "--network="+self.NetworkId)
		}
		answered, err := self.UrTryAsPerson([]typed{{prompt: "allow?", answer: answer, does: func(page string) bool {
			if !strings.Contains(page, "allow? [y/N] ") {
				return false
			}
			if !strings.Contains(page, "shows this code:\n\n  "+codes[2]+"\n") {
				self.t.Errorf("the other terminal shows another code than %s: %s", codes[2], page)
			}
			return true
		}}}, args...)
		switch {
		case err != nil && strings.Contains(answered, urRoleRefusal):
			refused = answered
		case err != nil:
			self.t.Fatalf("ur approve login: %v: %s", err, answered)
		case !strings.Contains(answered, says):
			self.t.Errorf("ur approve login, answered %s: %s", answer, answered)
		}
		return true
	}}
}
