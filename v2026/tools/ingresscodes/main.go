// Prints the connection regions the apps offer (connect.IngressCountryCodes),
// one lower case code a line, for tools/regionorder to order. It lives in the
// sdk module, which already links connect; the generator's own module needs
// only golang.org/x/text.
package main

import (
	"fmt"

	"github.com/urnetwork/connect/v2026"
)

func main() {
	for _, code := range connect.IngressCountryCodes() {
		fmt.Println(code)
	}
}
