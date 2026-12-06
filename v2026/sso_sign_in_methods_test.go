// The single sign-on stack (sso_sign_in_methods.go): the providers in one
// order, and a provider shown only when the api completes it. On 2026-12-06
// the apps showed Microsoft while the api had no Microsoft client; with the
// api's list the button stays hidden until the api lists Microsoft.
package sdk

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func signInTestList(values ...string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

func signInTestValues(list *StringList) []string {
	if list == nil {
		return nil
	}
	return list.getAll()
}

// An api that predates the route completes Google and Apple only.
func TestSignInMethodsOfAnApiWithoutTheRouteAreGoogleAndApple(t *testing.T) {
	result, err := signInMethodsAnswer(nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found"})
	if err != nil {
		t.Fatal(err)
	}
	if got := signInTestValues(result.Methods); !slices.Equal(got, []string{"google", "apple"}) {
		t.Fatalf("methods = %v, want [google apple]", got)
	}
	if got := signInTestValues(DefaultSignInMethods()); !slices.Equal(got, []string{"google", "apple"}) {
		t.Fatalf("default = %v, want [google apple]", got)
	}
}

// Any other failure is the caller's to keep what it shows.
func TestSignInMethodsFailureIsAnError(t *testing.T) {
	for _, failure := range []error{
		&connect.HttpStatusError{StatusCode: http.StatusInternalServerError, Status: "500"},
		errors.New("network down"),
	} {
		if result, err := signInMethodsAnswer(nil, failure); err == nil || result != nil {
			t.Fatalf("%v: result %v, err %v; want only the error", failure, result, err)
		}
	}
}

// The api's list is read in the stack's order, each provider once, unknown
// ones dropped.
func TestSignInMethodsAreInTheStackOrder(t *testing.T) {
	result, err := signInMethodsAnswer(&SignInMethodsResult{Methods: signInTestList("x", "Microsoft", "google", "passkey", " apple ", "google")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := signInTestValues(result.Methods); !slices.Equal(got, []string{"google", "apple", "microsoft", "x"}) {
		t.Fatalf("methods = %v, want [google apple microsoft x]", got)
	}
}

// The root cause of 2026-12-06: an api without a Microsoft client does not
// list it, so the stack has no Microsoft button; once it lists it, the stack
// does.
func TestSignInStackShowsMicrosoftOnlyWhenTheApiListsIt(t *testing.T) {
	build := signInTestList("google", "apple", "microsoft", "x")
	if got := signInTestValues(SignInStack(signInTestList("google", "apple"), build)); !slices.Equal(got, []string{"google", "apple"}) {
		t.Fatalf("api without microsoft: stack %v, want [google apple]", got)
	}
	if got := signInTestValues(SignInStack(signInTestList("apple", "microsoft", "google"), build)); !slices.Equal(got, []string{"google", "apple", "microsoft"}) {
		t.Fatalf("api with microsoft: stack %v, want [google apple microsoft]", got)
	}
}

// The stack is what both the api completes and the build can run; a nil api
// list is the default, a nil build list every provider.
func TestSignInStackIsTheApiAndTheBuild(t *testing.T) {
	api := signInTestList("google", "apple", "microsoft", "x")
	// a build without a Google client
	if got := signInTestValues(SignInStack(api, signInTestList("x", "apple", "microsoft"))); !slices.Equal(got, []string{"apple", "microsoft", "x"}) {
		t.Fatalf("stack %v, want [apple microsoft x]", got)
	}
	if got := signInTestValues(SignInStack(nil, signInTestList("google", "apple", "microsoft", "x"))); !slices.Equal(got, []string{"google", "apple"}) {
		t.Fatalf("before the api answered: stack %v, want [google apple]", got)
	}
	if got := signInTestValues(SignInStack(api, nil)); !slices.Equal(got, []string{"google", "apple", "microsoft", "x"}) {
		t.Fatalf("every provider of the build: stack %v", got)
	}
}

// The request goes to the api's route, and a 404 there answers the default.
func TestGetSignInMethodsReadsTheRoute(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategy := newTestClientStrategy(ctx)
	defer strategy.Close()
	api := NewApi(ctx, strategy, "https://api.example.invalid")
	defer api.Close()

	type answer struct {
		result *SignInMethodsResult
		err    error
	}
	ask := func(body []byte, failure error) answer {
		requestUrls := make(chan string, 1)
		api.setHttpGetRaw(func(requestCtx context.Context, requestUrl string, byJwt string) ([]byte, error) {
			requestUrls <- requestUrl
			return body, failure
		})
		answers := make(chan answer, 1)
		api.GetSignInMethods(connect.NewApiCallback(func(result *SignInMethodsResult, err error) {
			answers <- answer{result: result, err: err}
		}))
		select {
		case requestUrl := <-requestUrls:
			if requestUrl != "https://api.example.invalid/auth/sign-in-methods" {
				t.Fatalf("request url %q", requestUrl)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no request")
		}
		select {
		case a := <-answers:
			return a
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
		return answer{}
	}

	a := ask([]byte(`{"methods":["microsoft","apple","google"]}`), nil)
	if a.err != nil || !slices.Equal(signInTestValues(a.result.Methods), []string{"google", "apple", "microsoft"}) {
		t.Fatalf("answer %v, %v", a.result, a.err)
	}
	a = ask(nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found"})
	if a.err != nil || !slices.Equal(signInTestValues(a.result.Methods), []string{"google", "apple"}) {
		t.Fatalf("404 answer %v, %v", a.result, a.err)
	}
}
