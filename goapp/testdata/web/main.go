// A program that uses net/http, for the design's measurements (sidecar DESIGN-COMPUTE.md section 58): a server and its client
// on the in-process network that Go's own wasip1 port has.
package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /notes/{name}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "note %s", r.PathValue("name"))
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go http.Serve(listener, mux)
	byteCount := 0
	for i := range 1000 {
		response, err := http.Get(fmt.Sprintf("http://%s/notes/%d", listener.Addr(), i))
		if err != nil {
			log.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || !strings.HasPrefix(string(body), "note ") {
			log.Fatal(string(body), err)
		}
		byteCount += len(body)
	}
	fmt.Printf("1000 requests, %d bytes\n", byteCount)
}
