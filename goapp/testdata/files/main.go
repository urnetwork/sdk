// The files of a Go app in a web engine, as Go's own os package sees them: test/wasi.test.mjs runs this in the WASI host.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func must(ok bool, message string) {
	if !ok {
		panic(message)
	}
}

func main() {
	given, err := os.ReadFile("/in/given.txt")
	check(err)
	must(string(given) == "given", "the given file")

	// a write to a given file is the program's own
	check(os.WriteFile("/in/given.txt", []byte("CHANGED"), 0o600))

	check(os.MkdirAll("/work/a/b", 0o700))
	file, err := os.OpenFile("/work/a/one", os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o600)
	check(err)
	_, err = file.WriteString("hello, files")
	check(err)
	_, err = file.WriteAt([]byte("J"), 0)
	check(err)
	part := make([]byte, 5)
	_, err = file.ReadAt(part, 7)
	check(err)
	must(string(part) == "files", "ReadAt")
	_, err = file.ReadAt(part, 10)
	must(errors.Is(err, io.EOF), "ReadAt at the end")
	at, err := file.Seek(-5, io.SeekEnd)
	check(err)
	must(at == 7, "Seek")
	check(file.Truncate(20))
	check(file.Truncate(9))
	stat, err := file.Stat()
	check(err)
	must(stat.Size() == 9 && stat.Mode().IsRegular(), "Stat")
	// the name goes, the open file stays
	check(os.Remove("/work/a/one"))
	_, err = file.ReadAt(part, 0)
	check(err)
	must(string(part) == "Jello", "a removed file that is open")
	check(file.Close())
	_, err = os.Stat("/work/a/one")
	must(errors.Is(err, fs.ErrNotExist), "a removed file")

	_, err = os.OpenFile("/work/a/b", os.O_WRONLY, 0)
	must(err != nil, "a directory opened for writing")
	_, err = os.OpenFile("/work/none", os.O_RDWR, 0)
	must(errors.Is(err, fs.ErrNotExist), "a file that isn't there")
	_, err = os.OpenFile("/in/given.txt", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0)
	must(errors.Is(err, fs.ErrExist), "O_EXCL")
	readOnly, err := os.Open("/in/given.txt")
	check(err)
	_, err = readOnly.Write([]byte("no"))
	must(err != nil, "a write to a file opened for reading")
	check(readOnly.Close())

	for i := range 300 {
		check(os.WriteFile(fmt.Sprintf("/work/a/b/%03d-%s", i, strings.Repeat("n", i%60)), []byte{byte(i)}, 0o600))
	}
	entries, err := os.ReadDir("/work/a/b")
	check(err)
	must(len(entries) == 300 && strings.HasPrefix(entries[299].Name(), "299-"), "ReadDir")
	check(os.Rename("/work/a/b", "/work/c"))
	_, err = os.Stat("/work/a/b")
	must(errors.Is(err, fs.ErrNotExist), "a renamed directory")
	must(os.Rename("/work", "/work/c/inside") != nil, "a directory moved into itself")
	must(os.Remove("/work/c") != nil, "a full directory removed")
	check(os.RemoveAll("/work/c"))

	log, err := os.OpenFile("/work/log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	check(err)
	for range 3 {
		_, err = log.WriteString("line\n")
		check(err)
	}
	check(log.Close())
	when := time.Unix(1_700_000_000, 0)
	check(os.Chtimes("/work/log", when, when))
	stat, err = os.Stat("/work/log")
	check(err)
	must(stat.Size() == 15 && stat.ModTime().Equal(when), "an appended file")

	temporary, err := os.CreateTemp("", "x")
	check(err)
	check(temporary.Close())

	root, err := os.OpenRoot("/work")
	check(err)
	_, err = root.Open("../in/given.txt")
	must(err != nil, "a way out of a root")
	check(root.Close())

	var names []string
	check(filepath.WalkDir("/", func(path string, entry fs.DirEntry, err error) error {
		names = append(names, path)
		return err
	}))
	must(slices.Contains(names, "/work/log"), "WalkDir")

	input, err := io.ReadAll(os.Stdin)
	check(err)
	must(len(input) == 0, "standard input")

	// 40 MB in the file limit of 32 MB
	full, err := os.Create("/work/full")
	check(err)
	megabyte := make([]byte, 1<<20)
	for range 40 {
		if _, err = full.Write(megabyte); err != nil {
			break
		}
	}
	must(err != nil && strings.Contains(err.Error(), "no space"), "the limit on files")
	check(full.Close())
	check(os.Remove("/work/full"))
	check(os.WriteFile("/work/after", megabyte, 0o600))

	must(len(os.Environ()) == 0, "an environment")
	fmt.Println("args", strings.Join(os.Args, " "))
	fmt.Fprintln(os.Stderr, "to stderr")
	check(os.WriteFile("/out/result", []byte("result"), 0o600))
	os.Exit(7)
}
