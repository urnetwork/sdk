//go:build sidecar_alone

package alone

// claude_test.go -- Claude Code on a person's computer, as far as ur sees it: a program called claude that reads the files which
// `ur install claude` wrote, starts the MCP server that they name, and runs their hooks at each of its events, with the payloads and
// answers of https://code.claude.com/docs/en/hooks and /mcp (sidecar mcp/hook_claude.go, testdata/harness/claude). It is no
// program of Anthropic's, has no account, and asks no model: what it is told to do is the command between the backquotes of its
// task, and it asks before it runs one.
//
// It is this test's own program under another name, which is how the daemon knows a harness: by the process that ur runs under.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// the release of Claude Code that the core names its ways for (sidecar harness_attached_paths.json), and the model it is on
	claudeVersion = "2.1.334"
	claudeModel   = "claude-opus-5-5"
	// set in the environment of the program that stands for it
	claudeEnv = "URNETWORK_ALONE_CLAUDE"
	// a hook without a time of its own
	claudeHookTimeout = 10 * time.Minute
)

// What the person does at its window, and what it shows them, a line of JSON each.
type claudeKeys struct {
	// a message of the person's, which it works on until they see its answer
	Say    string `json:"say,omitempty"`
	Answer string `json:"answer,omitempty"`
	// a tool of ur's that it calls in the midst of its turn
	Tool *call `json:"tool,omitempty"`
	// the name that it takes among the person's agents, as ur's skill tells it to
	Name string `json:"name,omitempty"`
}

type claudeShows struct {
	Did  string `json:"did"`
	Text string `json:"text"`
}

const (
	claudeOpened   = "opened"  // a session is open
	claudeRests    = "rests"   // its turn has ended, and it waits for the person
	claudeTook     = "took"    // its turn has ended, and it goes on with the task in Text
	claudeRan      = "ran"     // it ran the command in Text
	claudeRefused  = "refused" // somebody said no to the command
	claudeAsksHere = "asks"    // it asks for the command at its own window
	claudeCalled   = "called"  // ur's tool answered it with Text
	claudeNamed    = "named"   // it goes by the name in Text
	claudeFailed   = "failed"  // it can't go on, for Text
)

// OpenClaude starts this program again, as claude.
func TestMain(m *testing.M) {
	if os.Getenv(claudeEnv) == "" {
		os.Exit(m.Run())
	}
	stand := &claudeProgram{out: json.NewEncoder(os.Stdout)}
	if err := stand.run(context.Background(), os.Stdin); err != nil {
		stand.show(claudeFailed, err.Error())
		os.Exit(1)
	}
}

type claudeProgram struct {
	out        *json.Encoder
	folder     string
	session    string
	transcript string
	settings   claudeSettings
	tools      int
	// calls a tool of ur's MCP server, and gives its answer as it came
	callTool func(tool *call) (string, error)
	// calls a tool of ur's MCP server
	call func(tool string, arguments map[string]any) (json.RawMessage, error)
}

// ~/.claude.json and ~/.claude/settings.json, as far as they are read here.
type claudeConfig struct {
	McpServers map[string]struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	} `json:"mcpServers"`
}

type claudeSettings struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
		} `json:"hooks"`
	} `json:"hooks"`
}

// What a hook may answer.
type claudeHookAnswer struct {
	Decision           string `json:"decision"`
	Reason             string `json:"reason"`
	Continue           *bool  `json:"continue"`
	HookSpecificOutput struct {
		HookEventName string `json:"hookEventName"`
		Decision      struct {
			Behavior string `json:"behavior"`
		} `json:"decision"`
	} `json:"hookSpecificOutput"`
}

func (self *claudeProgram) show(did string, text string) {
	self.out.Encode(&claudeShows{Did: did, Text: text})
}

func (self *claudeProgram) run(ctx context.Context, keys io.Reader) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if self.folder, err = os.Getwd(); err != nil {
		return err
	}
	config := &claudeConfig{}
	for path, into := range map[string]any{".claude.json": config, ".claude/settings.json": &self.settings} {
		content, err := os.ReadFile(filepath.Join(home, path))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(content, into); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	self.session = sidecar.NewId().String()
	projects := filepath.Join(home, ".claude", "projects", strings.ReplaceAll(self.folder, "/", "-"))
	if err := os.MkdirAll(projects, 0o700); err != nil {
		return err
	}
	self.transcript = filepath.Join(projects, self.session+".jsonl")
	server, ok := config.McpServers["ur"]
	if !ok {
		return errors.New("no MCP server of ur's is set up")
	}
	stop, err := self.connect(ctx, server.Command, server.Args)
	if err != nil {
		return err
	}
	defer stop()
	if _, err := self.hook(ctx, "SessionStart", "", map[string]any{"source": "startup", "model": claudeModel}); err != nil {
		return err
	}
	self.show(claudeOpened, self.session)
	for lines := json.NewDecoder(keys); ; {
		typed := claudeKeys{}
		if err := lines.Decode(&typed); err == io.EOF {
			// the person closed its window
			_, err = self.hook(ctx, "SessionEnd", "", map[string]any{"reason": "prompt_input_exit"})
			return err
		} else if err != nil {
			return err
		}
		if typed.Say != "" {
			if err := self.write("user", typed.Say); err != nil {
				return err
			}
			if _, err := self.hook(ctx, "UserPromptSubmit", "", map[string]any{"prompt": typed.Say}); err != nil {
				return err
			}
		}
		if typed.Tool != nil {
			said, err := self.callTool(typed.Tool)
			if err != nil {
				return err
			}
			self.show(claudeCalled, said)
		}
		if typed.Name != "" {
			answer, err := self.call(sidecar.AgentToolRegister, map[string]any{"name": typed.Name})
			if err != nil {
				return err
			}
			registered := sidecar.AgentRegisterToolResult{}
			if err := json.Unmarshal(answer, &registered); err != nil || registered.Name == "" {
				return fmt.Errorf("ur gives the session no name: %s", answer)
			}
			self.show(claudeNamed, registered.Name)
		}
		if typed.Answer != "" {
			if err := self.endTurn(ctx, typed.Answer); err != nil {
				return err
			}
		}
	}
}

// The MCP server ur over stdio: the handshake, the list of its tools, and the pipe that stays open with the session.
func (self *claudeProgram) connect(ctx context.Context, command string, args []string) (stop func(), err error) {
	server := exec.CommandContext(ctx, command, args...)
	server.Dir, server.Stderr = self.folder, os.Stderr
	in, err := server.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := server.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := server.Start(); err != nil {
		return nil, err
	}
	type message struct {
		Id     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  json.RawMessage `json:"error,omitempty"`
	}
	writes := sync.Mutex{}
	write := func(value map[string]any) error {
		value["jsonrpc"] = "2.0"
		line, err := json.Marshal(value)
		if err != nil {
			return err
		}
		writes.Lock()
		defer writes.Unlock()
		_, err = in.Write(append(line, '\n'))
		return err
	}
	answers := make(chan message, 4)
	go func() {
		defer close(answers)
		for lines := json.NewDecoder(out); ; {
			came := message{}
			if lines.Decode(&came) != nil {
				return
			}
			switch {
			case came.Method == "":
				answers <- came
			case came.Method == "ping" && came.Id != nil:
				write(map[string]any{"id": came.Id, "result": map[string]any{}})
			case came.Id != nil:
				write(map[string]any{"id": came.Id, "error": map[string]any{"code": -32601, "message": "this client can't do that"}})
			}
		}
	}()
	ask := func(id int, method string, params map[string]any, result any) error {
		if err := write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		select {
		case answer, open := <-answers:
			if !open || answer.Result == nil {
				return fmt.Errorf("ur's MCP server answers %s with %s", method, answer.Error)
			}
			return json.Unmarshal(answer.Result, result)
		case <-time.After(time.Minute):
			return fmt.Errorf("ur's MCP server doesn't answer %s", method)
		}
	}
	stop = func() {
		in.Close()
		server.Wait()
	}
	hello, listed := struct {
		ProtocolVersion string `json:"protocolVersion"`
	}{}, struct {
		Tools []json.RawMessage `json:"tools"`
	}{}
	err = ask(1, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "claude-code", "version": claudeVersion}}, &hello)
	if err == nil {
		err = write(map[string]any{"method": "notifications/initialized"})
	}
	if err == nil {
		err = ask(2, "tools/list", map[string]any{}, &listed)
	}
	if err == nil && len(listed.Tools) == 0 {
		err = errors.New("ur's MCP server has no tools")
	}
	if err != nil {
		server.Process.Kill()
		stop()
		return nil, err
	}
	calls := 2
	self.callTool = func(tool *call) (string, error) {
		calls++
		said := json.RawMessage{}
		err := ask(calls, "tools/call", map[string]any{"name": tool.Name, "arguments": tool.Arguments}, &said)
		return string(said), err
	}
	self.call = func(tool string, arguments map[string]any) (json.RawMessage, error) {
		calls++
		said := struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent struct {
				Data json.RawMessage `json:"data"`
			} `json:"structuredContent"`
			IsError bool `json:"isError"`
		}{}
		if err := ask(calls, "tools/call", map[string]any{"name": tool, "arguments": arguments}, &said); err != nil {
			return nil, err
		}
		if said.IsError {
			return nil, fmt.Errorf("ur refuses %s: %+v", tool, said.Content)
		}
		return said.StructuredContent.Data, nil
	}
	return stop, nil
}

// One line of the session's transcript.
func (self *claudeProgram) write(role string, text string) error {
	message := map[string]any{"role": role, "content": text}
	if role == "assistant" {
		message["model"], message["content"] = claudeModel, []map[string]string{{"type": "text", "text": text}}
	}
	line, err := json.Marshal(map[string]any{"type": role, "message": message, "uuid": sidecar.NewId().String(), "sessionId": self.session,
		"cwd": self.folder, "version": claudeVersion, "timestamp": time.Now().UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(self.transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(line, '\n'))
	return err
}

// Runs each hook of event that is for tool, in a shell with the payload on its input, and gives the last answer that is one.
func (self *claudeProgram) hook(ctx context.Context, event string, tool string, payload map[string]any) (answer claudeHookAnswer, err error) {
	payload["session_id"], payload["transcript_path"], payload["cwd"] = self.session, self.transcript, self.folder
	payload["permission_mode"], payload["hook_event_name"] = "default", event
	given, err := json.Marshal(payload)
	if err != nil {
		return answer, err
	}
	for _, group := range self.settings.Hooks[event] {
		if group.Matcher != "" && group.Matcher != "*" {
			if matches, err := regexp.MatchString("^(?:"+group.Matcher+")$", tool); err != nil || !matches {
				continue
			}
		}
		for _, each := range group.Hooks {
			timeout := claudeHookTimeout
			if 0 < each.Timeout {
				timeout = time.Duration(each.Timeout) * time.Second
			}
			said, err := func() ([]byte, error) {
				ctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				shell := exec.CommandContext(ctx, "/bin/sh", "-c", each.Command)
				shell.Dir, shell.Stdin, shell.Stderr = self.folder, bytes.NewReader(given), os.Stderr
				return shell.Output()
			}()
			if err != nil {
				return answer, fmt.Errorf("the hook at %s: %w", event, err)
			}
			if said = bytes.TrimSpace(said); bytes.HasPrefix(said, []byte("{")) {
				answer = claudeHookAnswer{}
				if err := json.Unmarshal(said, &answer); err != nil {
					return answer, fmt.Errorf("the hook at %s says %s", event, said)
				}
			}
		}
	}
	return answer, nil
}

// The turn ends with words. A hook that blocks the end gives the task to go on with.
func (self *claudeProgram) endTurn(ctx context.Context, words string) error {
	for goesOn := false; ; goesOn = true {
		if err := self.write("assistant", words); err != nil {
			return err
		}
		answer, err := self.hook(ctx, "Stop", "", map[string]any{"stop_hook_active": goesOn})
		if err != nil {
			return err
		}
		if answer.Decision != "block" || answer.Continue != nil && !*answer.Continue {
			self.show(claudeRests, words)
			return nil
		}
		self.show(claudeTook, answer.Reason)
		if err := self.write("user", answer.Reason); err != nil {
			return err
		}
		if words, err = self.work(ctx, answer.Reason); err != nil {
			return err
		}
	}
}

var claudeCommand = regexp.MustCompile("`([^`]+)`")

// Works on a task: the command between its backquotes, once somebody allowed it.
func (self *claudeProgram) work(ctx context.Context, task string) (words string, err error) {
	command := claudeCommand.FindStringSubmatch(task)
	if command == nil {
		return "I have nothing to run for that.", nil
	}
	call := func() map[string]any {
		return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command[1], "description": "do what the task says"}}
	}
	id := "toolu_" + strings.ReplaceAll(sidecar.NewId().String(), "-", "")
	before := call()
	before["tool_use_id"] = id
	if _, err := self.hook(ctx, "PreToolUse", "Bash", before); err != nil {
		return "", err
	}
	asked, err := self.hook(ctx, "PermissionRequest", "Bash", call())
	if err != nil {
		return "", err
	}
	switch asked.HookSpecificOutput.Decision.Behavior {
	case "allow":
	case "deny":
		self.show(claudeRefused, command[1])
		return claudeRefusedWords, nil
	default:
		// nobody sits at this window
		self.show(claudeAsksHere, command[1])
		return "Nobody told me whether I may run that, so I didn't.", nil
	}
	shell := exec.CommandContext(ctx, "/bin/sh", "-c", command[1])
	shell.Dir = self.folder
	said, err := shell.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", command[1], err, said)
	}
	self.show(claudeRan, command[1])
	after := call()
	after["tool_use_id"], after["tool_response"] = id, map[string]any{"stdout": string(said), "stderr": "", "interrupted": false}
	if _, err := self.hook(ctx, "PostToolUse", "Bash", after); err != nil {
		return "", err
	}
	return claudeDoneWords, nil
}

// How it ends a task.
const (
	claudeDoneWords    = "I ran it, and the test is stable now."
	claudeRefusedWords = "I was told not to run it, so nothing has changed."
)

// Claude Code's window on the person's computer, in a project's folder.
type claude struct {
	app    *App
	folder string
	keys   *json.Encoder
	window io.Closer
	log    string
	shown  chan claudeShows
}

// The person sets their Claude Code up with ur, as ur's terminal does it, and opens it in a folder of theirs. tool is that ur.
func (self *App) OpenClaude(tool *urApp, project string) *claude {
	self.t.Helper()
	// Claude Code's own folder is there since its first start
	if err := os.MkdirAll(filepath.Join(tool.directory, ".claude"), 0o700); err != nil {
		self.t.Fatal(err)
	}
	if shown, err := tool.enter(self.t.Context(), []typed{urYes}, "install", "claude"); err != nil || !strings.Contains(shown, "installed in claude") {
		self.t.Fatalf("ur doesn't set Claude Code up (%v): %s", err, shown)
	}
	opened := &claude{app: self, folder: filepath.Join(tool.directory, project), log: filepath.Join(tool.directory, "claude.log"), shown: make(chan claudeShows, 64)}
	program := filepath.Join(tool.directory, ".local", "bin", "claude")
	for _, folder := range []string{opened.folder, filepath.Dir(program)} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			self.t.Fatal(err)
		}
	}
	here, err := os.Executable()
	if err != nil {
		self.t.Fatal(err)
	}
	if err := os.Symlink(here, program); err != nil {
		self.t.Fatal(err)
	}
	log, err := os.OpenFile(opened.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		self.t.Fatal(err)
	}
	defer log.Close()
	command := exec.Command(program)
	command.Env = append(append([]string{}, tool.environment...), claudeEnv+"=1")
	command.Dir, command.Stderr = opened.folder, log
	keys, err := command.StdinPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	window, err := command.StdoutPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		self.t.Fatal(err)
	}
	opened.keys, opened.window = json.NewEncoder(keys), keys
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for lines := bufio.NewReader(window); ; {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				break
			}
			if shows := (claudeShows{}); json.Unmarshal(line, &shows) == nil {
				opened.shown <- shows
			}
		}
		close(opened.shown)
		command.Wait()
	}()
	self.t.Cleanup(func() {
		command.Process.Kill()
		for range opened.shown {
		}
		<-ended
	})
	opened.await(claudeOpened)
	return opened
}

// The next thing that it shows, which has to be one of dids.
func (self *claude) await(dids ...string) claudeShows {
	self.app.t.Helper()
	select {
	case shows, open := <-self.shown:
		for _, did := range dids {
			if open && shows.Did == did {
				return shows
			}
		}
		self.app.t.Fatalf("Claude Code should have shown one of %q, and shows %+v (open: %v): %s", dids, shows, open, logEnd(self.log))
	case <-time.After(waitTimeout):
		self.app.t.Fatalf("Claude Code shows none of %q: %s", dids, logEnd(self.log))
	}
	return claudeShows{}
}

func (self *claude) press(keys *claudeKeys) {
	self.app.t.Helper()
	if err := self.keys.Encode(keys); err != nil {
		self.app.t.Fatalf("Claude Code takes no keys: %v: %s", err, logEnd(self.log))
	}
}

// A message of the person's own at its window, which it works on until Answers.
func (self *claude) Say(text string) {
	self.app.t.Helper()
	self.press(&claudeKeys{Say: text})
}

// It calls a tool of ur's, and this is the data of the answer.
func (self *claude) Call(name string, arguments map[string]any) Snapshot {
	self.app.t.Helper()
	self.press(&claudeKeys{Tool: &call{Name: name, Arguments: arguments}})
	said := self.await(claudeCalled).Text
	answer := struct {
		StructuredContent struct {
			Data Snapshot `json:"data"`
		} `json:"structuredContent"`
	}{}
	if err := json.Unmarshal([]byte(said), &answer); err != nil || answer.StructuredContent.Data == nil {
		self.app.t.Fatalf("ur's %s has no data (%v): %s", name, err, said)
	}
	return answer.StructuredContent.Data
}

// Its answer to the person's own message is there. It goes on with task, which waited for that. Where task hasn't come to the
// computer yet, the person writes once more.
func (self *claude) AnswersAndTakes(task string) {
	self.app.t.Helper()
	for end := time.Now().Add(waitTimeout); ; {
		self.press(&claudeKeys{Answer: "The list is sorted."})
		if shows := self.await(claudeRests, claudeTook); shows.Did == claudeTook {
			if !strings.Contains(shows.Text, task) {
				self.app.t.Fatalf("Claude Code was sent %q, and works on %q", task, shows.Text)
			}
			return
		}
		if !time.Now().Before(end) {
			self.app.t.Fatalf("Claude Code is sent no %q: %s", task, logEnd(self.log))
		}
		time.Sleep(time.Second)
		self.Say("And the other list?")
	}
}

// The person closes its window, and the session with it.
func (self *claude) Close() {
	self.app.t.Helper()
	if err := self.window.Close(); err != nil {
		self.app.t.Fatal(err)
	}
}

// Whether the file name is in the folder that it works in.
func (self *claude) hasFile(name string) bool {
	_, err := os.Stat(filepath.Join(self.folder, name))
	return err == nil
}
