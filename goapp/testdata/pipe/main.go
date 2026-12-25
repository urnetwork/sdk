// A Go app on the pipe of sidecar DESIGN-COMPUTE.md section 58, with one reader that takes nothing for a while, and a visitor.
// Built with the ordinary Go tool: the runtime we ship brings ur_start, ur_wake and the wait by itself, and the package ur
// brings streams and ur_data. Here a few lines stand for them, and nothing in it waits for a timer.
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"runtime/metrics"
	"unsafe"
)

//go:wasmimport ur.rt idle
func idle(due int64)

//go:wasmimport ur.pipe write
//go:noescape
func pipeWrite(frames unsafe.Pointer, byteCount uint32)

//go:wasmimport ur.pipe read
//go:noescape
func pipeRead(frames unsafe.Pointer, byteCount uint32) uint32

//go:wasmimport ur.echo open
func openEcho(number uint32)

const (
	startAllowance = 64 * 1024
	controlGive    = 1
	controlEnd     = 2
	controlBegin   = 3
)

// One end of a stream. Everything runs on one thread, so nothing here needs a lock.
type stream struct {
	number    uint32
	allowance int
	given     chan struct{}
	// what came, nil once the other side has ended
	arrived  chan []byte
	visitors chan *stream
}

var streams = map[uint32]*stream{}

func newStream(number uint32) *stream {
	opened := &stream{
		number: number, allowance: startAllowance, given: make(chan struct{}, 1), arrived: make(chan []byte, 1024), visitors: make(chan *stream, 16),
	}
	streams[number] = opened
	return opened
}

func send(number uint32, content []byte) {
	frame := binary.LittleEndian.AppendUint32(nil, number)
	frame = binary.LittleEndian.AppendUint32(frame, uint32(len(content)))
	frame = append(frame, content...)
	pipeWrite(unsafe.Pointer(unsafe.SliceData(frame)), uint32(len(frame)))
}

func control(kind uint32, number uint32, value uint32) {
	content := []byte{}
	for _, field := range []uint32{kind, number, value} {
		content = binary.LittleEndian.AppendUint32(content, field)
	}
	send(0, content)
}

// Waits until the reader has room for all of it.
func (self *stream) write(content []byte) {
	for self.allowance < len(content) {
		<-self.given
	}
	self.allowance -= len(content)
	send(self.number, content)
}

func (self *stream) read() []byte {
	content := <-self.arrived
	if 0 < len(content) {
		control(controlGive, self.number, uint32(len(content)))
	}
	return content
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

//go:wasmexport ur_data
func data(byteCount uint32) {
	frames := make([]byte, byteCount)
	pipeRead(unsafe.Pointer(unsafe.SliceData(frames)), byteCount)
	for 0 < len(frames) {
		number, end := binary.LittleEndian.Uint32(frames), 8+binary.LittleEndian.Uint32(frames[4:])
		content := frames[8:end]
		frames = frames[end:]
		if number != 0 {
			streams[number].arrived <- content
			continue
		}
		about, value := binary.LittleEndian.Uint32(content[4:]), binary.LittleEndian.Uint32(content[8:])
		switch binary.LittleEndian.Uint32(content) {
		case controlGive:
			streams[about].allowance += int(value)
			select {
			case streams[about].given <- struct{}{}:
			default:
			}
		case controlEnd:
			streams[about].arrived <- nil
		case controlBegin:
			streams[value].visitors <- newStream(about)
		}
	}
	settle()
}

func program() {
	openEcho(1)
	slow := newStream(1)
	wrote := make(chan struct{})
	go func() {
		for range 64 {
			slow.write(make([]byte, 16*1024))
		}
		close(wrote)
	}()

	openEcho(3)
	quick := newStream(3)
	for i := range 200 {
		request := fmt.Sprintf("request %d", i)
		quick.write([]byte(request))
		if answer := string(quick.read()); answer != request {
			fmt.Printf("the app answered %q to %q\n", answer, request)
			os.Exit(1)
		}
	}
	select {
	case <-wrote:
		fmt.Println("the slow reader took everything")
	default:
		fmt.Println("200 answers while a slow reader took nothing")
	}
	// the app starts to read now
	control(controlEnd, quick.number, 0)
	<-wrote
	fmt.Println("the slow reader took 1 MB")

	openEcho(5)
	listener := newStream(5)
	visitor := <-listener.visitors
	fmt.Printf("a visitor said %q\n", visitor.read())
	visitor.write([]byte("welcome"))
	send(visitor.number, nil)
	os.Exit(0)
}

func main() {}
