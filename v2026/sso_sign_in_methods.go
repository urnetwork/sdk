package sdk

// The single sign-on stack of every app's sign-in screen and its "Add sign-in
// method" sheet: the providers in one order, Google, Apple, Microsoft, X, as
// buttons of one look, and a provider shown only when the api completes its
// sign-in (server GET /auth/sign-in-methods) and the build can run its flow.
//
// The api lists a provider once its server configuration is complete. On
// 2026-12-06 the apps showed Sign in with Microsoft while Main had no
// Microsoft client, and every attempt ended in not_configured; listing keeps
// a provider's button hidden until it can work, so a new provider's button
// can ship before its server part is live.
//
// An api without the route (before 2026-12-06) answers 404: it completes
// Google and Apple only, so that is the list. Until the answer arrives, and
// when the request fails, an app shows DefaultSignInMethods.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/urnetwork/connect/v2026"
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

// The providers every api completes: what an app shows before the api's
// answer, or when it cannot be read.
func DefaultSignInMethods() *StringList {
	methods := NewStringList()
	methods.addAll(SignInMethodGoogle, SignInMethodApple)
	return methods
}

type SignInMethodsResult struct {
	// in the stack's order, only the providers this sdk knows
	Methods *StringList `json:"methods"`
}

type GetSignInMethodsCallback connect.ApiCallback[*SignInMethodsResult]

// The providers the api completes, in the stack's order. An api without the
// route answers with DefaultSignInMethods; any other failure is the
// callback's error, and the app keeps what it shows.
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
			return &SignInMethodsResult{Methods: DefaultSignInMethods()}, nil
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
	return &SignInMethodsResult{
		Methods: orderedSignInMethods(apiMethods, nil),
	}, nil
}

// The stack an app shows: the providers both the api completes and the build
// can run, in the stack's order. A nil list for either is DefaultSignInMethods
// for the api and every provider for the build.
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
