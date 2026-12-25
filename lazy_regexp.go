package sdk

import (
	"regexp"
	"sync"
)

// A regular expression that is compiled at its first use. Declared as a composite literal it is laid out by the linker,
// so a process that never uses it, such as the iPhone extension, pays neither heap nor time for it at start. Safe for
// concurrent use. An expression that does not compile panics at its first use, which TestLazyRegexpsCompile moves into a
// test.
type lazyRegexp struct {
	expression string

	once     sync.Once
	compiled *regexp.Regexp
}

func (self *lazyRegexp) get() *regexp.Regexp {
	self.once.Do(func() {
		self.compiled = regexp.MustCompile(self.expression)
	})
	return self.compiled
}

func (self *lazyRegexp) MatchString(s string) bool {
	return self.get().MatchString(s)
}

func (self *lazyRegexp) FindStringIndex(s string) []int {
	return self.get().FindStringIndex(s)
}

func (self *lazyRegexp) FindStringSubmatch(s string) []string {
	return self.get().FindStringSubmatch(s)
}

func (self *lazyRegexp) ReplaceAll(src []byte, repl []byte) []byte {
	return self.get().ReplaceAll(src, repl)
}

func (self *lazyRegexp) ReplaceAllString(src string, repl string) string {
	return self.get().ReplaceAllString(src, repl)
}

func (self *lazyRegexp) ReplaceAllStringFunc(src string, repl func(string) string) string {
	return self.get().ReplaceAllStringFunc(src, repl)
}
