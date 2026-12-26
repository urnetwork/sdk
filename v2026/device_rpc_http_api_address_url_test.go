package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestIsApiAddress(t *testing.T) {
	const apiUrl = "https://api.space.example/secret"
	for _, requestUrl := range []string{
		"https://api.space.example",
		"https://api.space.example/secret/network/clients?limit=1#top",
		"https://api.space.example:443/hello",
		"HTTPS://API.space.example/hello",
	} {
		if !isApiAddress(apiUrl, requestUrl) {
			t.Fatalf("%s is not at the api address", requestUrl)
		}
	}
	for _, requestUrl := range []string{
		"",
		"/hello",
		"//api.space.example/hello",
		"http://api.space.example/hello",
		"http://api.space.example:443/hello",
		"https://api.space.example:8443/hello",
		"https://space.example/hello",
		"https://api.space.example.other.example/hello",
		"https://api.space.example./hello",
		"https://api.space.example@other.example/hello",
		"https://user@api.space.example/hello",
		"https://user:pass@api.space.example/hello",
		"https://other.example/https://api.space.example/hello",
		"https://other.example#@api.space.example/hello",
		"https:api.space.example/hello",
		"wss://api.space.example/hello",
		"file:///api.space.example/hello",
		"https://127.0.0.1/hello",
		"https://[::1]/hello",
		"https://api.space.example:https/hello",
		"https://api.space.example\\@other.example/hello",
	} {
		if isApiAddress(apiUrl, requestUrl) {
			t.Fatalf("%q is at the api address", requestUrl)
		}
	}
	// a local api, as tests run one
	connect.AssertEqual(t, isApiAddress("http://127.0.0.1:8080", "http://127.0.0.1:8080/hello"), true)
	connect.AssertEqual(t, isApiAddress("http://127.0.0.1:8080", "http://127.0.0.1:8081/hello"), false)
	connect.AssertEqual(t, isApiAddress("http://127.0.0.1", "http://127.0.0.1:80/hello"), true)
	// a space without an api address has none to go to
	connect.AssertEqual(t, isApiAddress("", ""), false)
	connect.AssertEqual(t, isApiAddress("", "https://other.example/hello"), false)
}
