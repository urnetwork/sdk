//go:build sidecar_alone

package alone

// terminal_test.go -- a command of ur's that stays open while the person works with it, such as `ur harness`.

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

type terminal struct {
	app     *App
	name    string
	command *exec.Cmd
	screen  *os.File
	ended   chan struct{}
	err     error

	stateLock sync.Mutex
	shown     []byte
	// how much of it the person has read
	read int
}

// Starts a command in a terminal of its own.
func (self *App) Terminal(args ...string) *terminal {
	self.t.Helper()
	command := self.ur.command(self.t.Context(), args...)
	screen, err := pty.StartWithSize(command, &pty.Winsize{Rows: 50, Cols: 200})
	if err != nil {
		self.t.Fatal(err)
	}
	opened := &terminal{app: self, name: "ur " + strings.Join(args, " "), command: command, screen: screen, ended: make(chan struct{})}
	go func() {
		for buffer := make([]byte, 4096); ; {
			n, err := screen.Read(buffer)
			opened.stateLock.Lock()
			opened.shown = append(opened.shown, buffer[:n]...)
			opened.stateLock.Unlock()
			if err != nil {
				break
			}
		}
		opened.err = command.Wait()
		close(opened.ended)
	}()
	self.t.Cleanup(func() {
		command.Process.Kill()
		<-opened.ended
		screen.Close()
	})
	return opened
}

func (self *terminal) unread() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.ReplaceAll(string(self.shown[self.read:]), "\r\n", "\n")
}

// All that it has shown.
func (self *terminal) all() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.ReplaceAll(string(self.shown), "\r\n", "\n")
}

// Waits until one of texts shows after what was read before, and gives it.
func (self *terminal) AwaitOne(texts ...string) string {
	self.app.t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(100 * time.Millisecond) {
		over := false
		select {
		case <-self.ended:
			over = true
		default:
		}
		if text := self.take(texts); text != "" {
			return text
		}
		if over || !time.Now().Before(end) {
			self.app.t.Fatalf("%s waited for %q (ended: %v, %v), and shows %s", self.name, texts, over, self.err, self.unread())
		}
	}
}

func (self *terminal) take(texts []string) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, text := range texts {
		if i := strings.Index(string(self.shown[self.read:]), text); 0 <= i {
			self.read += i + len(text)
			return text
		}
	}
	return ""
}

func (self *terminal) Await(text string) {
	self.app.t.Helper()
	self.AwaitOne(text)
}

// Waits for text: what shows before it, after what was read before.
func (self *terminal) AwaitText(text string) string {
	self.app.t.Helper()
	from := self.read
	self.Await(text)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.ReplaceAll(string(self.shown[from:self.read-len(text)]), "\r\n", "\n")
}

// The person's line. The terminal shows it too, so what is awaited after it is never a part of it.
func (self *terminal) Type(line string) {
	self.app.t.Helper()
	self.Enter(line)
	self.Await(line)
}

// A line that the terminal may keep to itself, as a password.
func (self *terminal) Enter(line string) {
	self.app.t.Helper()
	if _, err := io.WriteString(self.screen, line+"\n"); err != nil {
		self.app.t.Fatalf("%s: %v", self.name, err)
	}
}

func (self *terminal) AwaitEnd() {
	self.app.t.Helper()
	select {
	case <-self.ended:
	case <-time.After(waitTimeout):
		self.app.t.Fatalf("%s has not ended, and shows %s", self.name, self.unread())
	}
}
