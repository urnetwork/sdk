// A Go app that never yields (sidecar DESIGN-COMPUTE.md section 58, WASM-11).
package main

func main() {
	count := 0
	for {
		count++
	}
}
