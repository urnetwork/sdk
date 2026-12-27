// The test program of the design's measurements (sidecar DESIGN-COMPUTE.md section 58): it sorts, hashes, and writes and reads
// JSON. Its output is the same on every engine.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
)

type record struct {
	Id    int    `json:"id"`
	Name  string `json:"name"`
	Score uint32 `json:"score"`
}

func main() {
	const count = 100_000
	state := uint32(1)
	records := make([]record, count)
	for i := range records {
		state = state*1664525 + 1013904223
		records[i] = record{Id: i, Name: "record " + strconv.Itoa(int(state%1000)), Score: state}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Score < records[j].Score })
	encoded, err := json.Marshal(records)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(encoded)
	for range 200 {
		digest = sha256.Sum256(append(digest[:], encoded[:4096]...))
	}
	var decoded []record
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		panic(err)
	}
	fmt.Printf("%d records, %d bytes, %x\n", len(decoded), len(encoded), digest)
}
