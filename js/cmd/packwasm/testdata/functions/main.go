// Asks Go's runtime for every function of this program by its address, which reads the table that packwasm makes smaller,
// and prints what it answers, then the stacks of goroutines that wait and of one that panicked. The packed program prints
// the same (main_test.go).
package main

import (
	"bufio"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
)

// On wasm a function has 64 KiB of addresses.
const functionAddressCount = uintptr(64 * 1024)

func main() {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	first := runtime.FuncForPC(reflect.ValueOf(main).Pointer()).Entry()
	for runtime.FuncForPC(first-functionAddressCount) != nil {
		first -= functionAddressCount
	}
	functionCount := 0
	for address := first; ; address += functionAddressCount {
		function := runtime.FuncForPC(address)
		if function == nil {
			break
		}
		file, line := function.FileLine(address)
		// an address inside of the function leads to it too
		inside := runtime.FuncForPC(address + 1)
		fmt.Fprintf(out, "%d %#x %s %s:%d %s\n", functionCount, function.Entry(), function.Name(), file, line, inside.Name())
		functionCount += 1
	}
	fmt.Fprintf(out, "functions %d\n", functionCount)

	waiting := sync.WaitGroup{}
	release := make(chan struct{})
	for range 3 {
		waiting.Add(1)
		go wait(&waiting, release)
	}
	waiting.Wait()
	stacks := make([]byte, 1024*1024)
	stacks = stacks[:runtime.Stack(stacks, true)]
	// the runtime lists the goroutines in the order it holds them in
	goroutines := strings.Split(string(stacks), "\n\n")
	sort.Strings(goroutines)
	fmt.Fprintln(out, strings.Join(goroutines, "\n\n"))
	close(release)

	fmt.Fprintln(out, panicked())
}

func wait(waiting *sync.WaitGroup, release chan struct{}) {
	waiting.Done()
	<-release
}

func panicked() (stack string) {
	defer func() {
		stack = fmt.Sprintf("%v\n%s", recover(), debug.Stack())
	}()
	var names []string
	return names[len(os.Args)]
}
