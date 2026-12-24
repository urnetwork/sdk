// A Go app that calls the host through the bridge, in the event form of sidecar DESIGN-COMPUTE.md section 58 (CO-196), built
// with the ordinary Go tool: the runtime we ship brings ur_start, ur_wake and the wait by itself, and the package ur brings
// ur_done. Here they are written out, and nothing in it waits for a timer.
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/metrics"
	"sync"
	"time"
	"unsafe"
)

//go:wasmimport ur.rt idle
func idle(due int64)

//go:wasmimport ur.rt take
//go:noescape
func take(id uint32, content unsafe.Pointer, byteCount uint32) uint32

//go:wasmimport ur.echo echo
//go:noescape
func echo(id uint32, content unsafe.Pointer, byteCount uint32)

type answer struct {
	code    int32
	content []byte
}

var (
	lastId  uint32
	waiting = map[uint32]chan answer{}
)

// Calls the host and waits for its answer. Everything runs on one thread, so nothing here needs a lock.
func call(content []byte) answer {
	lastId++
	id := lastId
	answers := make(chan answer, 1)
	waiting[id] = answers
	echo(id, unsafe.Pointer(unsafe.SliceData(content)), uint32(len(content)))
	return <-answers
}

func settle() {
	runnable := []metrics.Sample{{Name: "/sched/goroutines/runnable:goroutines"}}
	for {
		runtime.Gosched()
		metrics.Read(runnable)
		if runnable[0].Value.Uint64() == 0 {
			break
		}
	}
	idle(-1)
}

//go:wasmexport ur_start
func start() {
	go program()
	settle()
}

//go:wasmexport ur_done
func done(id uint32, code int32, byteCount uint32) {
	content := make([]byte, byteCount)
	if 0 < byteCount {
		take(id, unsafe.Pointer(unsafe.SliceData(content)), byteCount)
	}
	answers := waiting[id]
	delete(waiting, id)
	answers <- answer{code: code, content: content}
	settle()
}

func program() {
	begun := time.Now()
	for i := range 1000 {
		request := fmt.Sprintf("request %d", i)
		if answered := call([]byte(request)); answered.code != 0 || string(answered.content) != request {
			fmt.Printf("the host answered %d %q to %q\n", answered.code, answered.content, request)
			os.Exit(1)
		}
	}
	oneByOne := time.Since(begun)
	begun = time.Now()
	var group sync.WaitGroup
	for range 50 {
		group.Go(func() {
			for range 20 {
				call(make([]byte, 1024))
			}
		})
	}
	group.Wait()
	fmt.Printf("1000 calls one by one\n1000 calls of 1 KB, 50 at a time\n")
	fmt.Fprintf(os.Stderr, "%d ms, %d ms\n", oneByOne.Milliseconds(), time.Since(begun).Milliseconds())
	os.Exit(0)
}

func main() {}
