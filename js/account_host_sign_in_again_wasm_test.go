//go:build wasm && js

package main

import (
	"fmt"
	"syscall/js"
	"testing"
)

// A sign-in that replaces another of the same person, renewed or made again, leaves the open controllers theirs.
// Anybody else's, and the end of the sign-in, does not.
func TestAccountHostKeepsItsControllersThroughTheSamePersonsSignIn(t *testing.T) {
	claims := func(network string, user string, member string, session string) string {
		const id = "00000000-0000-0000-0000-00000000%s"
		named := ""
		if member != "" {
			named = fmt.Sprintf(`,"member_id":"`+id+`"`, member)
		}
		return consentTestJwt(fmt.Sprintf(`{"network_id":"`+id+`","user_id":"`+id+`","session_id":"`+id+`"%s}`, network, user, session, named))
	}
	first := claims("a001", "b001", "", "d001")
	for _, next := range []struct {
		name  string
		byJwt string
		stays bool
	}{
		{"the same one", first, true},
		{"made again", claims("a001", "b001", "", "d002"), true},
		{"made again once the network is a Team", claims("a001", "b001", "b001", "d002"), true},
		{"another member's", claims("a001", "b001", "b002", "d002"), false},
		{"another user's", claims("a001", "b002", "", "d002"), false},
		{"in another network", claims("a002", "b001", "", "d002"), false},
		{"none", "", false},
	} {
		// loopback urls: every request fails there
		host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf(first)}).(js.Value)
		rows := host.Call("openAccountRowsViewController")
		if !rows.Call("isCurrent").Bool() {
			t.Fatalf("%s: the controller opened as nobody's", next.name)
		}
		host.Call("setByJwt", next.byJwt)
		if got := host.Call("getByJwt").String(); got != next.byJwt {
			t.Fatalf("%s: the host signs in with %q", next.name, got)
		}
		if got := rows.Call("isCurrent").Bool(); got != next.stays {
			t.Fatalf("%s: the controller stays = %t", next.name, got)
		}
		rows.Call("close")
		awaitApiPromise(t, host.Call("close"))
	}
}
