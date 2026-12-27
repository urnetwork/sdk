//go:build sidecar_alone

package alone

// takeout_test.go -- steps of the journeys in journey_takeout_test.go that need more than a journey may import.

import (
	"archive/zip"
	"encoding/csv"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The paid month is over and nobody paid again, and others in the network spent the credit. What it stores with us is more than
// a network without a plan has room for here: our servers take no more of it, and give all of it.
func (self *App) EndPlan() {
	self.t.Helper()
	bar := self.OpenBalance()
	defer bar.Close()
	idle := bar.Await("the balance while nothing runs", func(now Snapshot) bool {
		return now.Number("set_aside_nano_usd") == 0 && 0 < now.Number("available_nano_usd")
	})
	self.othersSpend(int64(idle.Number("available_nano_usd")))
	self.world.ask(self.t, "/plan/end", url.Values{"network_id": {self.NetworkId}})
	self.world.includeStorage(self.t, self.NetworkId, 1)
	self.Until("read-only for our servers", func() bool { return !self.storesMore() })
}

// Whether our servers take more files of the network's.
func (self *App) storesMore() bool {
	self.t.Helper()
	return self.world.ask(self.t, "/plan/takes-files", url.Values{"network_id": {self.NetworkId}}) != "no"
}

// The files of the copies in dir by their paths, those in ZIP files among them.
func takenOut(t *testing.T, dir string) map[string]string {
	t.Helper()
	taken := map[string]string{}
	read := func(name string, file io.ReadCloser, err error) error {
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		taken[name] = string(content)
		return err
	}
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".zip" {
			file, err := os.Open(path)
			return read(filepath.ToSlash(name), file, err)
		}
		archive, err := zip.OpenReader(path)
		if err != nil {
			return err
		}
		defer archive.Close()
		for _, each := range archive.File {
			if !strings.HasSuffix(each.Name, "/") {
				file, err := each.Open()
				if err := read(filepath.ToSlash(name)+"/"+each.Name, file, err); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return taken
}

// The copy in dir has one file called name, with content alone in it, and says what it is and that nothing is missing.
func requireTaken(t *testing.T, app *App, dir string, name string, content string) {
	t.Helper()
	taken := takenOut(t, dir)
	found, names := []string{}, []string{}
	hasReadme := false
	for path, text := range taken {
		names = append(names, path)
		if strings.HasSuffix(path, "/"+name) {
			found = append(found, text)
		}
		if strings.HasSuffix(path, "/README.txt") {
			hasReadme = true
			if strings.Contains(text, "THIS COPY ISN'T COMPLETE") {
				t.Errorf("%s's copy lacks something: %s", app.Name, text)
			}
		}
		if strings.HasSuffix(path, "/index.csv") {
			if rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff"))).ReadAll(); err != nil || len(rows) < 2 {
				t.Errorf("%s's %s is no table of what is there: %d rows, %v", app.Name, path, len(rows), err)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(found, []string{content}) {
		t.Fatalf("%s's copy has %q as %s, not %q, among %s", app.Name, found, name, content, strings.Join(names, " "))
	}
	if !hasReadme {
		t.Errorf("%s's copy says nowhere what it is: %s", app.Name, strings.Join(names, " "))
	}
}

// The copy in dir has the letter once, as any mail program reads it, with the file that came with it.
func requireTakenMail(t *testing.T, app *App, dir string, letter *letter) {
	t.Helper()
	count := 0
	for path, text := range takenOut(t, dir) {
		if !strings.HasSuffix(path, ".eml") {
			continue
		}
		message, err := mail.ReadMessage(strings.NewReader(text))
		if err != nil {
			t.Errorf("%s's %s is no message: %v", app.Name, path, err)
			continue
		}
		if message.Header.Get("Subject") != letter.Subject {
			continue
		}
		count++
		_, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		for parts := multipart.NewReader(message.Body, params["boundary"]); ; {
			part, err := parts.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s's %s breaks off: %v", app.Name, path, err)
			}
			content, err := io.ReadAll(part)
			if err != nil {
				t.Fatal(err)
			}
			files[part.FileName()] = string(content)
		}
		if _, ok := files[letter.FileName]; !ok || !strings.Contains(files[""], letter.Text) {
			t.Errorf("%s's %s has %q", app.Name, path, files)
		}
	}
	if count != 1 {
		t.Errorf("%s's copy has the message %q %d times", app.Name, letter.Subject, count)
	}
}
