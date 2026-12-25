// Multiplies secp256k1's base point, which a page's program does without its table (point_table.go).
package main

import (
	"fmt"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
)

func main() {
	key := secp256k1.PrivKeyFromBytes([]byte("a key of the test's own, no secret"[:32]))
	fmt.Printf("%x\n", key.PubKey().SerializeCompressed())
}
