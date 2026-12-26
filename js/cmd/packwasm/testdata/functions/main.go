// What Go's runtime says of this program's functions and stacks, by the first argument. The packed program says the same
// without lines and with shorter names, and packwasm's stack command finds the rest (main_test.go).
//
//	list     every function by its address, which reads the table that packwasm makes smaller, and at some addresses in it
//	         the calls that were inlined there
//	stacks   the stacks of goroutines that wait, and of calls that panicked
//	grow     stacks that grow from their first few KiB to some hundred, with a deferred call in each function: a panic from
//	         the bottom that one in the middle recovers, a collection there, and the calls that runtime.Callers finds
//	wrapper  the panic of a value's method that is called with a nil pointer, whose text comes from the function's name
//	crash    it ends in a panic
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

	"github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions/named"
	other "github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions/other/named"
)

// On wasm a function has 64 KiB of addresses.
const functionAddressCount = uintptr(64 * 1024)

// How far into a function its lines are asked for.
var distances = []uintptr{0, 1, 2, 3, 4, 6, 9, 14, 22, 40, 100}

func main() {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	fmt.Fprintln(out, len(named.Sorted([]string{"b", "a"})), other.Sorted(nil), other.Only(nil))
	switch os.Args[1] {
	case "list":
		list(out)
	case "stacks":
		stacks(out)
	case "grow":
		grow(out)
	case "wrapper":
		var value *named.Value
		fmt.Fprintln(out, panicked(func() { get(value) }))
	case "crash":
		out.Flush()
		named.Run(func() { fmt.Println(named.At([]string{}, len(os.Args))) })
		select {}
	}
}

// Go can't know here whose Get it is.
//
//go:noinline
func get(getter interface{ Get() int }) int {
	return getter.Get()
}

func list(out *bufio.Writer) {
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
		// an address inside of the function leads to it too
		inside := runtime.FuncForPC(address + 1)
		fmt.Fprintf(out, "%d %#x %t\n", functionCount, function.Entry(), inside.Entry() == address)
		for _, distance := range distances {
			// the last function's addresses end with it
			if runtime.FuncForPC(address+distance+1) == nil {
				break
			}
			// CallersFrames takes the address that a call returns to
			frames := runtime.CallersFrames([]uintptr{address + distance + 1})
			fmt.Fprintf(out, "+%d", distance)
			for {
				frame, more := frames.Next()
				fmt.Fprintf(out, "\t%s %s:%d", frame.Function, frame.File, frame.Line)
				if !more {
					break
				}
			}
			fmt.Fprintln(out)
		}
		functionCount += 1
	}
	fmt.Fprintf(out, "functions %d\n", functionCount)
}

func stacks(out *bufio.Writer) {
	waiting := sync.WaitGroup{}
	release := make(chan struct{})
	for range 3 {
		waiting.Add(1)
		go wait(&waiting, release)
	}
	waiting.Wait()
	// one that hasn't begun
	go func() { <-release }()
	text := make([]byte, 1024*1024)
	text = text[:runtime.Stack(text, true)]
	// the runtime lists the goroutines in the order it holds them in
	goroutines := strings.Split(string(text), "\n\n")
	sort.Strings(goroutines)
	fmt.Fprintln(out, strings.Join(goroutines, "\n\n"))
	close(release)

	fmt.Fprintln(out, panicked(func() {
		var names []string
		fmt.Fprintln(out, names[len(os.Args)])
	}))
	fmt.Fprintln(out, panicked(func() { named.At([]int{1, 2}, len(os.Args)) }))
	fmt.Fprintln(out, panicked(func() { named.At([]string{"a", "b"}, len(os.Args)) }))
	fmt.Fprintln(out, panicked(func() {
		var value *named.Value
		fmt.Fprintln(out, value.Number)
	}))
	fmt.Fprintln(out, panicked(func() {
		sort.Slice(goroutines, func(i int, j int) bool { panic("in a comparison") })
	}))
}

const (
	// a browser's own stack holds a frame for each call too
	growDepth    = 3000
	recoverDepth = 1200
)

func grow(out *bufio.Writer) {
	growths := make([]string, 4)
	waiting := sync.WaitGroup{}
	for i := range growths {
		waiting.Add(1)
		go func() {
			defer waiting.Done()
			state := &growth{}
			held := growTo(growDepth+i, state)
			growths[i] = fmt.Sprintf("held %d, deferred %d, recovered %q\n%s", held, state.deferredCount, state.recovered, state.calls)
		}()
	}
	waiting.Wait()
	for _, growth := range growths {
		fmt.Fprintln(out, growth)
	}
}

type growth struct {
	deferredCount int
	recovered     string
	calls         string
}

// How many of the functions from depth on still held their own values as they returned.
func growTo(depth int, state *growth) (held int) {
	values := [8]*int{}
	for i := range values {
		values[i] = new(int)
		*values[i] = depth * i
	}
	defer func() {
		state.deferredCount += 1
		if depth == recoverDepth {
			state.recovered = fmt.Sprint(recover())
		}
		for i, value := range values {
			if *value != depth*i {
				return
			}
		}
		held += 1
	}()
	if depth == 0 {
		runtime.GC()
		state.calls = calls()
		panic("at the bottom")
	}
	return growTo(depth-1, state)
}

// Two calls that Go puts into their caller, which runtime.Callers names nevertheless.
func calls() string { return callsWithin() }

func callsWithin() string {
	addresses := make([]uintptr, 5)
	frames := runtime.CallersFrames(addresses[:runtime.Callers(1, addresses)])
	text := strings.Builder{}
	for {
		frame, more := frames.Next()
		fmt.Fprintf(&text, "called from %s\n", frame.Function)
		if !more {
			return text.String()
		}
	}
}

func wait(waiting *sync.WaitGroup, release chan struct{}) {
	waiting.Done()
	<-release
}

func panicked(call func()) (stack string) {
	defer func() {
		stack = fmt.Sprintf("%v\n%s", recover(), debug.Stack())
	}()
	call()
	return ""
}
