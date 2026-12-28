//go:build !sidecar_page

package sdk

// The single sign-on stack of every app's sign-in screen and its "Add sign-in
// method" sheet: the providers in one order, Google, Apple, Microsoft, X, as
// buttons of one look, each shown when the build can run its flow.
//
// The stack follows the server (owner, 2026-12-25: "Yes, all apps follow the
// server"), so that a provider with a security problem can be switched off for
// everyone at once. The sign-in screens draw SignInMethodsViewController
// (sign_in_methods_view_controller.go), which shows the buttons at once and asks
// in the background, and only while the screen shows: an app that is signed in
// still asks the api nothing (owner, 2026-12-07). Its "Add sign-in method" sheet
// draws SignInStack with no api list, and shows the api's refusal.
//
// The api's list (GetSignInMethods, server GET /auth/sign-in-methods) has a
// provider once its server configuration is complete, and names one that is
// switched off apart (SignInMethodsResult.Off). SignInStack with that list
// keeps a provider the api cannot complete off the stack, as on 2026-12-06,
// when the apps showed Sign in with Microsoft while Main had no Microsoft
// client and every attempt ended in not_configured. An api without the route
// (before 2026-12-06) answers 404: it completes Google and Apple only, so that
// is its list. Without an answer the stack is every provider the build can run
// (DefaultSignInMethods).

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/urnetwork/connect"
)

// The single sign-on providers, as the api names them.
const (
	SignInMethodGoogle    = "google"
	SignInMethodApple     = "apple"
	SignInMethodMicrosoft = "microsoft"
	SignInMethodX         = "x"
)

// the stack's order
var signInMethodOrder = []string{
	SignInMethodGoogle,
	SignInMethodApple,
	SignInMethodMicrosoft,
	SignInMethodX,
}

// The providers without an answer of the api: every one, in the stack's order.
// An app shows those of them its build can run (SignInStack with no api list).
func DefaultSignInMethods() *StringList {
	methods := NewStringList()
	methods.addAll(signInMethodOrder...)
	return methods
}

// The providers an api without the route completes (GetSignInMethods' 404).
func signInMethodsWithoutTheRoute() *StringList {
	methods := NewStringList()
	methods.addAll(SignInMethodGoogle, SignInMethodApple)
	return methods
}

type SignInMethodsResult struct {
	// in the stack's order, only the providers this sdk knows
	Methods *StringList `json:"methods"`
	// the providers the api switched off for now, as Methods; none of them is
	// in Methods
	Off *StringList `json:"off,omitempty"`
}

type GetSignInMethodsCallback connect.ApiCallback[*SignInMethodsResult]

// The providers the api completes, in the stack's order, and those it switched
// off. SignInMethodsViewController asks it for the apps. An api without the
// route answers with Google and Apple; any other failure is the callback's
// error.
func (self *Api) GetSignInMethods(callback GetSignInMethodsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/auth/sign-in-methods", self.apiUrl),
			self.GetByJwt(),
			&SignInMethodsResult{},
			connect.NewApiCallback(func(result *SignInMethodsResult, err error) {
				result, err = signInMethodsAnswer(result, err)
				if callback != nil {
					callback.Result(result, err)
				}
			}),
		)
	})
}

// The api's answer as the apps read it: a 404 is an api that predates the
// route, and the list keeps only known providers, in the stack's order.
func signInMethodsAnswer(result *SignInMethodsResult, err error) (*SignInMethodsResult, error) {
	if err != nil {
		var statusErr *connect.HttpStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
			return &SignInMethodsResult{Methods: signInMethodsWithoutTheRoute()}, nil
		}
		return nil, err
	}
	if result == nil {
		return nil, errors.New("the api answered no sign-in methods")
	}
	var apiMethods []string
	if result.Methods != nil {
		apiMethods = result.Methods.getAll()
	}
	var apiOff []string
	if result.Off != nil {
		apiOff = result.Off.getAll()
	}
	return &SignInMethodsResult{
		Methods: orderedSignInMethods(apiMethods, nil),
		Off:     orderedSignInMethods(apiOff, nil),
	}, nil
}

// The stack an app shows: the providers both the api completes and the build
// can run, in the stack's order. A nil api list is DefaultSignInMethods, every
// provider, so the stack is every provider of the build; a nil build list is
// every provider.
func SignInStack(apiMethods *StringList, buildMethods *StringList) *StringList {
	var api []string
	if apiMethods != nil {
		api = apiMethods.getAll()
	} else {
		api = DefaultSignInMethods().getAll()
	}
	var build []string
	if buildMethods != nil {
		build = buildMethods.getAll()
	}
	return orderedSignInMethods(api, build)
}

// The known providers of methods, in the stack's order, each once; with a
// non-nil build list, only the ones it has too.
func orderedSignInMethods(methods []string, buildMethods []string) *StringList {
	normal := func(values []string) map[string]bool {
		set := map[string]bool{}
		for _, value := range values {
			set[strings.ToLower(strings.TrimSpace(value))] = true
		}
		return set
	}
	listed := normal(methods)
	build := normal(buildMethods)
	ordered := NewStringList()
	for _, method := range signInMethodOrder {
		if !listed[method] {
			continue
		}
		if buildMethods != nil && !build[method] {
			continue
		}
		ordered.addAll(method)
	}
	return ordered
}
