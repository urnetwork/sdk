//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func newTestPageFiles() *sidecarPageFiles {
	return newSidecarPageFiles(&sidecarPageFilesSettings{FileMaxCount: 2, ByteMaxCount: 10})
}

func addTestPageFile(t *testing.T, files *sidecarPageFiles, text string) string {
	t.Helper()
	name, err := files.add(int64(len(text)), strings.NewReader(text))
	if err != nil || !sidecarPageFileNameFits(name) {
		t.Fatalf("%q was added as %q: %v", text, name, err)
	}
	return name
}

func readTestPageFile(view *sidecarPageViewFiles, name string) string {
	input, err := view.read(name)
	if err != nil {
		return err.Error()
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// Fails the test when a byte is asked for.
type testPageFileUnread struct{ t *testing.T }

func (self testPageFileUnread) Read(data []byte) (int, error) {
	self.t.Error("a refused file was read")
	return 0, io.EOF
}

func TestSidecarPageFilesOfThePerson(t *testing.T) {
	files := newTestPageFiles()
	first := addTestPageFile(t, files, "first")
	view := files.ofView()
	// read again after a review that failed, by the view that opened it alone
	for range 2 {
		if got := readTestPageFile(view, first); got != "first" {
			t.Fatalf("read %q", got)
		}
	}
	if got := readTestPageFile(files.ofView(), first); got != errSidecarPageFile.Error() {
		t.Fatalf("another view read %q", got)
	}
	// what the person picked is never handed back
	if _, err := files.take(first); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("a picked file was taken: %v", err)
	}
	view.close()
	if got := readTestPageFile(files.ofView(), first); got != errSidecarPageFile.Error() {
		t.Fatalf("after its view closed another read %q", got)
	}
}

func TestSidecarPageFilesRefuseBeforeReading(t *testing.T) {
	files := newTestPageFiles()
	for _, byteCount := range []int64{11, 1 << 40, -1} {
		if _, err := files.add(byteCount, testPageFileUnread{t}); !errors.Is(err, errSidecarPageFileTooLarge) {
			t.Fatalf("%d bytes: %v", byteCount, err)
		}
	}
	first, second := addTestPageFile(t, files, "first"), addTestPageFile(t, files, "two")
	opened := files.ofView()
	readTestPageFile(opened, first)
	readTestPageFile(files.ofView(), second)
	if _, err := files.add(1, testPageFileUnread{t}); !errors.Is(err, errSidecarPageFilesFull) {
		t.Fatalf("a third file: %v", err)
	}
	opened.close()
	if _, err := files.add(8, testPageFileUnread{t}); !errors.Is(err, errSidecarPageFilesFull) {
		t.Fatalf("too much together: %v", err)
	}
	addTestPageFile(t, files, "seven..")
}

// A file the person picked and then left behind does not stand in the way of the next.
func TestSidecarPageFilesLetUnopenedOnesGo(t *testing.T) {
	files := newTestPageFiles()
	names := []string{}
	for _, text := range []string{"one", "two", "three"} {
		names = append(names, addTestPageFile(t, files, text))
	}
	view := files.ofView()
	got := []string{readTestPageFile(view, names[0]), readTestPageFile(view, names[1]), readTestPageFile(view, names[2])}
	if want := []string{errSidecarPageFile.Error(), "two", "three"}; !slices.Equal(got, want) {
		t.Fatalf("read %q", got)
	}
}

// Nor of what a controller writes, whose size nobody knows before.
func TestSidecarPageFilesLetUnopenedOnesGoForAWrittenOne(t *testing.T) {
	files := newTestPageFiles()
	picked := addTestPageFile(t, files, "picked")
	view := files.ofView()
	name, err := view.write(func(output io.Writer) error {
		for _, text := range []string{"wri", "tten"} {
			if _, err := io.WriteString(output, text); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := files.take(name); err != nil || string(data) != "written" {
		t.Fatalf("took %q: %v", data, err)
	}
	if got := readTestPageFile(view, picked); got != errSidecarPageFile.Error() {
		t.Fatalf("read %q", got)
	}
	// one that a view reads stays
	opened := addTestPageFile(t, files, "opened")
	readTestPageFile(view, opened)
	if _, err := view.write(func(output io.Writer) error {
		_, err := io.WriteString(output, "written")
		return err
	}); !errors.Is(err, errSidecarPageFileTooLarge) || readTestPageFile(view, opened) != "opened" {
		t.Fatalf("beside an open file: %v", err)
	}
}

func TestSidecarPageFilesHoldOnlyWhatIsWhole(t *testing.T) {
	files := newTestPageFiles()
	for name, input := range map[string]io.Reader{
		"shorter": strings.NewReader("fou"),
		"longer":  strings.NewReader("fours"),
		"failed":  io.MultiReader(strings.NewReader("fo"), errorTestPageFile{}),
	} {
		if _, err := files.add(4, input); !errors.Is(err, errSidecarPageFile) || len(files.files) != 0 {
			t.Fatalf("%s: %v, %d held", name, err, len(files.files))
		}
	}
}

type errorTestPageFile struct{}

func (self errorTestPageFile) Read(data []byte) (int, error) {
	return 0, errors.New("withheld")
}

func TestSidecarPageFilesOfAController(t *testing.T) {
	files := newTestPageFiles()
	view := files.ofView()
	name, err := view.write(func(output io.Writer) error {
		_, err := io.WriteString(output, "written")
		return err
	})
	if err != nil || !sidecarPageFileNameFits(name) {
		t.Fatalf("written as %q: %v", name, err)
	}
	if got := readTestPageFile(view, name); got != errSidecarPageFile.Error() {
		t.Fatalf("a controller read %q", got)
	}
	for _, other := range []string{"", "/etc/hosts", "page-file-", sidecarPageFilePrefix + strings.Repeat("0", 32)} {
		if _, err := files.take(other); !errors.Is(err, errSidecarPageFile) {
			t.Fatalf("%q was taken: %v", other, err)
		}
	}
	if data, err := files.take(name); err != nil || !bytes.Equal(data, []byte("written")) {
		t.Fatalf("took %q: %v", data, err)
	}
	if _, err := files.take(name); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("taken twice: %v", err)
	}
	// nothing of one that failed or does not fit is kept
	for name, write := range map[string]func(output io.Writer) error{
		"failed": func(output io.Writer) error { return errors.New("withheld") },
		"too large": func(output io.Writer) error {
			for range 3 {
				if _, err := output.Write(make([]byte, 5)); err != nil {
					return err
				}
			}
			return nil
		},
	} {
		if _, err := view.write(write); err == nil || len(files.files) != 0 {
			t.Fatalf("%s: %v, %d held", name, err, len(files.files))
		}
	}
	if _, err := view.write(func(output io.Writer) error { view.close(); return nil }); !errors.Is(err, errSidecarPageFile) || len(files.files) != 0 {
		t.Fatalf("written for a view that closed: %v, %d held", err, len(files.files))
	}
}

func TestSidecarPageFilesEndTogether(t *testing.T) {
	files := newTestPageFiles()
	view := files.ofView()
	picked := addTestPageFile(t, files, "picked")
	readTestPageFile(view, picked)
	written, err := view.write(func(output io.Writer) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	files.close()
	if _, err := files.take(written); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("taken after the end: %v", err)
	}
	if got := readTestPageFile(view, picked); got != errSidecarPageFile.Error() {
		t.Fatalf("read %q after the end", got)
	}
	if _, err := files.add(1, testPageFileUnread{t}); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("added after the end: %v", err)
	}
}

func TestSidecarPageFileNameIsNoPath(t *testing.T) {
	digits := strings.Repeat("0a", 16)
	for name, fits := range map[string]bool{
		"page-file-" + digits: true, digits: false, "": false, "page-file-": false, "/page-file-" + digits: false,
		"page-file-" + digits + "0": false, "page-file-" + strings.ToUpper(digits): false,
		"page-file-" + digits[:30] + "..": false, "page-file-" + digits[:30] + "/a": false,
	} {
		if sidecarPageFileNameFits(name) != fits {
			t.Errorf("%q", name)
		}
	}
}

// What takes a file for good reads it alone, and nothing of it stays. One that nothing opened is dropped by its name.
func TestSidecarPageFilesOpenedForGood(t *testing.T) {
	files := newTestPageFiles()
	held := func() int {
		files.stateLock.Lock()
		defer files.stateLock.Unlock()
		return len(files.files)
	}
	name := addTestPageFile(t, files, "picked")
	input, err := files.open(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.open(name); !errors.Is(err, errSidecarPageFile) {
		t.Errorf("it opens twice: %v", err)
	}
	// an opened one is its reader's
	if files.drop(name); held() != 1 {
		t.Error("an opened file was dropped under its reader")
	}
	if data, err := io.ReadAll(input); err != nil || string(data) != "picked" {
		t.Errorf("read %q: %v", data, err)
	}
	if err := input.Close(); err != nil || held() != 0 {
		t.Errorf("%d files stay once it is closed: %v", held(), err)
	}
	if _, err := files.open(name); !errors.Is(err, errSidecarPageFile) {
		t.Errorf("it opens again: %v", err)
	}
	left := addTestPageFile(t, files, "left")
	if files.drop(left); held() != 0 {
		t.Error("a file that nothing opened stays")
	}
	// one that is asked for keeps its room until it is opened or dropped
	claimed := addTestPageFile(t, files, "one")
	files.claim(claimed)
	addTestPageFile(t, files, "two")
	addTestPageFile(t, files, "three")
	if input, err := files.open(claimed); err != nil {
		t.Errorf("a claimed file went: %v", err)
	} else {
		input.Close()
	}
	claimed = addTestPageFile(t, files, "one")
	files.claim(claimed)
	files.drop(claimed)
	if _, err := files.open(claimed); !errors.Is(err, errSidecarPageFile) {
		t.Errorf("a claimed file can't be dropped: %v", err)
	}
	files.drop("/etc/hosts")
}

// A file link of the page takes the picked file, which stays for a try again until the link holds it; what a link
// brought is handed over once, and goes with the view.
func TestSidecarPageFilesOfAFileLink(t *testing.T) {
	files := newTestPageFiles()
	picked := addTestPageFile(t, files, "first")
	view := files.ofView()
	for range 2 {
		if content, _, err := view.content(picked); err != nil || string(content) != "first" {
			t.Fatalf("the picked file is %q, %v", content, err)
		}
	}
	content, release, err := view.content(picked)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if got := readTestPageFile(view, picked); got != errSidecarPageFile.Error() || string(content) != "first" {
		t.Fatalf("after its release the page has %q, and the link %q", got, content)
	}

	got, err := view.hold([]byte("came"))
	if err != nil {
		t.Fatal(err)
	}
	if data, err := files.take(got); err != nil || string(data) != "came" {
		t.Fatalf("took %q, %v", data, err)
	}
	if _, err := files.take(got); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("taken twice: %v", err)
	}
	if _, err := view.hold([]byte("more than ten bytes")); err == nil {
		t.Fatal("a file past the page's room was held")
	}
	left, err := view.hold([]byte("left"))
	if err != nil {
		t.Fatal(err)
	}
	view.close()
	if _, err := files.take(left); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("a closed view's file was taken: %v", err)
	}
	if _, err := view.hold([]byte("late")); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("a closed view holds a file: %v", err)
	}
}
