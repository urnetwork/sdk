//go:build sidecar_alone

package alone

// link_test.go -- a link to one file, for the people and devices of one's own network (plan/PORTING-SHARE.md, owner decision
// 1433): made, opened and ended as each app does it.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

const (
	usesOnce = 1
	linkDay  = 24 * 60 * 60 * 1000
)

var (
	urLinkPattern  = regexp.MustCompile(`(?m)^\S+$`)
	urTokenPattern = regexp.MustCompile(`ur share rm (\S+) ends it`)
)

// Makes a link that opens the file name once, within a day: the link, which is shown this once, and what it is known by.
func (self *App) MakeLink(name string, content []byte) (link string, id string) {
	self.t.Helper()
	path := self.file(name, content)
	if self.ur != nil {
		shown := self.Ur("share", "add", path, "--count=1", "--expires=24h")
		token := urTokenPattern.FindStringSubmatch(shown)
		if link = urLinkPattern.FindString(shown); link == "" || token == nil {
			self.t.Fatalf("ur makes no link: %s", shown)
		}
		return link, token[1]
	}
	page := self.Open("FileLinks")
	defer page.Close()
	before := page.Await("until when a link works", func(page Snapshot) bool { return page.Text("while_id") != "" })
	page.Act("MakeLink", path, name, usesOnce, linkDay)
	made := page.Await("the link", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("make_step_id"))
	})
	if page.Read("GetMadeLink", &link); link == "" {
		self.t.Fatalf("%s makes no link: %s", self.Name, made)
	}
	page.Act("CloseMade")
	listed := page.Await("the link in the list", func(page Snapshot) bool {
		for _, row := range page.List("links") {
			if before.Row("links", "id", row.Text("id")) == nil {
				id = row.Text("id")
			}
		}
		return id != "" && page.Text("make_step_id") == ""
	})
	if listed.shows(link) {
		self.t.Errorf("%s still shows the link once its sheet is closed", self.Name)
	}
	return link, id
}

// Opens link into a new file: what came, or why nothing did.
func (self *App) OpenLink(link string) (content []byte, refused string) {
	self.t.Helper()
	path := filepath.Join(self.t.TempDir(), "from-the-link")
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), nil, "share", "get", link, path); err != nil {
			return nil, shown
		}
	} else {
		page := self.Open("FileLinks")
		defer page.Close()
		page.Act("OpenLink", link, path)
		end := page.Await("what the link gives", func(page Snapshot) bool {
			return slices.Contains([]string{"done", "failed"}, page.Text("open_step_id"))
		})
		if end.Text("open_step_id") == "failed" {
			return nil, end.Text("open_error_id")
		}
	}
	content, err := os.ReadFile(path)
	if err != nil {
		self.t.Fatal(err)
	}
	return content, ""
}

func (self *App) EndLink(id string) {
	self.t.Helper()
	if self.ur != nil {
		self.Ur("share", "rm", id)
		return
	}
	page := self.Open("FileLinks")
	defer page.Close()
	page.Await("the link", func(page Snapshot) bool { return page.Row("links", "id", id) != nil })
	page.Act("EndLink", id)
	page.Await("that the link is gone", func(page Snapshot) bool {
		return page.Text("read.state") != "loading" && page.Row("links", "id", id) == nil
	})
}
