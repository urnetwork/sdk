package main

import (
	"encoding/json"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/urnetwork/sdk"
)

// An answer crosses to a c++ host as the json its go type writes, and the
// generated wrapper decodes it into a struct made from that type's fields. A
// type whose own MarshalJSON writes another shape than its fields show has its
// shape declared (ownJsonShapes), and an answer that does not decode reaches
// its callback as an error, so a host never waits for an answer that has
// arrived. These tests run the wrapper on the json go writes.

// The balance answer reaches its callback with every experiment, and what the
// wrapper writes back is the answer go reads.
func TestAnswerWithExperimentsReachesItsCallback(t *testing.T) {
	run := testingAnswerProgram(t)

	// as the server sends it, through the sdk's type
	result := &sdk.SubscriptionBalanceResult{}
	if err := json.Unmarshal([]byte(`{
		"balance_byte_count": 5,
		"experiments": {
			"offer.in_app": {"experiment_id": "offer_test", "variant": "holdout"},
			"email.sequence": {"experiment_id": "email_test", "variant": "control"}
		}
	}`), result); err != nil {
		t.Fatal(err)
	}
	answer, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, trampoline := range []string{"oneshot", "retained"} {
		calls := run(trampoline, string(answer))
		if len(calls) != 1 {
			t.Fatalf("%s: the callback ran %d times for one answer, want 1", trampoline, len(calls))
		}
		call := calls[0]
		if call.Error != nil {
			t.Fatalf("%s: a good answer arrived as the error %q", trampoline, *call.Error)
		}
		want := []string{"email.sequence email_test control", "offer.in_app offer_test holdout"}
		if !reflect.DeepEqual(call.Experiments, want) {
			t.Errorf("%s: experiments %q, want %q", trampoline, call.Experiments, want)
		}
		back := &sdk.SubscriptionBalanceResult{}
		if err := json.Unmarshal(call.Result, back); err != nil {
			t.Fatalf("%s: go does not read what the wrapper writes: %s", trampoline, err)
		}
		if !reflect.DeepEqual(back, result) {
			t.Errorf("%s: the answer changed on its way back: %s", trampoline, call.Result)
		}
	}
}

// An answer that does not decode runs the callback once, with an error and no
// value; an error of the call itself, and a callback that throws, are not
// reported a second time.
func TestAnswerThatDoesNotDecodeReachesItsCallbackAsAnError(t *testing.T) {
	run := testingAnswerProgram(t)
	for _, trampoline := range []string{"oneshot", "retained"} {
		calls := run(trampoline, `{"balance_byte_count": "not a number"}`)
		if len(calls) != 1 {
			t.Fatalf("%s: the callback ran %d times for an answer that does not decode, want 1", trampoline, len(calls))
		}
		// the error is the library's, which knows its kind (cgo errors.go)
		if calls[0].Error == nil || !strings.HasPrefix(*calls[0].Error, "handed out: urnet: json: ") {
			t.Errorf("%s: an answer that does not decode arrived without its error: %+v", trampoline, calls[0])
		}
		if calls[0].Result != nil {
			t.Errorf("%s: an answer that does not decode arrived with the value %s", trampoline, calls[0].Result)
		}

		calls = run(trampoline, "", "the call failed")
		if len(calls) != 1 || calls[0].Error == nil || *calls[0].Error != "the call failed" || calls[0].Result != nil {
			t.Errorf("%s: a failed call arrived as %+v", trampoline, calls)
		}

		// "throw": the program's callback counts the call, then throws
		if calls = run(trampoline, `{}`, "", "throw"); len(calls) != 1 {
			t.Errorf("%s: a callback that throws ran %d times, want 1", trampoline, len(calls))
		}
	}
}

// A call made directly throws an answer that does not decode as the library's
// error, as it throws the call's own.
func TestDirectCallWhoseAnswerDoesNotDecodeThrowsItsError(t *testing.T) {
	run := testingAnswerProgram(t)
	calls := run("direct", `{"Challenge":"synthetic","Timestamp":5}`)
	if len(calls) != 1 || calls[0].Error != nil || string(calls[0].Result) != "5" {
		t.Errorf("a good answer arrived as %+v", calls)
	}
	calls = run("direct", `{"Challenge":"synthetic","Timestamp":"not a number"}`)
	if len(calls) != 1 || calls[0].Error == nil || !strings.HasPrefix(*calls[0].Error, "handed out: urnet: json: ") {
		t.Errorf("an answer that does not decode arrived as %+v", calls)
	}
	calls = run("direct", "", "the call failed")
	if len(calls) != 1 || calls[0].Error == nil || *calls[0].Error != "the call failed" {
		t.Errorf("a failed call arrived as %+v", calls)
	}
}

// Every trampoline that has an error to report with reports an answer that
// does not decode: none of them can lose one.
func TestEveryAnswerWithAnErrorParameterReportsWhatDoesNotDecode(t *testing.T) {
	g := testingPreferenceGenerator(t)
	root := t.TempDir()
	t.Chdir(root)
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	wrapper := testingCallbackStringRead(t, root, "include", "urnetwork_sdk.hpp")
	// Declarations and definitions coexist in this header. Index only
	// bodies carrying the generator's definition marker.
	definitions := map[string]string{}
	for segment := range strings.SplitSeq(wrapper, "\n"+hppInline) {
		line, rest, ok := strings.Cut(segment, "\n")
		if !ok || !strings.HasSuffix(line, " {") {
			continue
		}
		body, _, closed := strings.Cut(rest, "\n}")
		if !closed {
			t.Fatalf("unfinished definition %s", line)
		}
		signature := hppInline + strings.TrimSuffix(line, " {")
		if _, duplicate := definitions[signature]; duplicate {
			t.Errorf("duplicate definition %s", signature)
		}
		definitions[signature] = body
	}

	// The parameter type decides which answers require decoding. A
	// string named answer_json is still a string. Require both callback
	// lifetimes where the interface is callable as a one-shot.
	answers := 0
	for _, info := range callbackCache {
		for _, method := range info.methods {
			var errorName string
			for _, param := range method.params {
				if param.info.kind == kindError {
					errorName = cppName(snake(param.name)) + "_v"
				}
			}
			if errorName == "" {
				continue
			}
			for _, param := range method.params {
				if param.info.kind != kindJson {
					continue
				}
				name := cppName(snake(param.name))
				decoder := "parseAnswer<" + g.cppJsonType(param.info.t) + ">(" + name + "_json, " + name + "_v, " + errorName + ");"
				variants := []string{"retained"}
				if len(info.methods) == 1 {
					variants = append(variants, "oneshot")
					if info.ifaceName == "SidecarResultCallback" {
						variants = append(variants, "private_oneshot")
					}
				}
				for _, variant := range variants {
					signature := hppInline + g.cCallbackRet(method) + " " + variant + "_" + trampolineName(method) + "(void* user_data, " + strings.Join(method.cParams, ", ") + ")"
					body, ok := definitions[signature]
					if !ok {
						t.Errorf("missing answer callback %s", signature)
						continue
					}
					answers++
					if strings.Count(body, decoder) != 1 || strings.Contains(body, name+"_v = parseJson<") {
						t.Errorf("callback must report a failed decode through its error parameter %s", signature)
					}
				}
			}
		}
	}
	if answers == 0 {
		t.Fatal("no trampoline with an answer and an error was generated")
	}

	// Require every typed direct answer, even if an emitter change
	// omits its error check or the whole function.
	direct := 0
	for _, entry := range g.exports {
		sig := entry.sig
		if sig == nil || !sig.hasError || sig.result == nil || sig.result.kind != kindJson {
			continue
		}
		signature := g.hppSignature(entry, sig.recvName, true)
		body, ok := definitions[signature]
		if !ok {
			t.Errorf("missing direct answer %s", signature)
			continue
		}
		direct++
		decoder := "return detail::parseResult<" + g.cppJsonType(sig.result.t) + ">(r_s->c_str());"
		if !strings.Contains(body, "&err_c") || !strings.Contains(body, decoder) {
			t.Errorf("direct call must throw its decode error %s", signature)
		}
	}
	if direct == 0 {
		t.Fatal("no direct call with a json answer and an error was generated")
	}
	t.Logf("checked %d callback answers and %d direct calls", answers, direct)
}

// The caller's own leaderboard row crosses with its flags beside the row's
// fields, both ways.
func TestOwnLeaderboardRowCrossesWithItsFlags(t *testing.T) {
	run := testingAnswerProgram(t)
	me := &sdk.PointsLeaderboardMe{
		Row:                     &sdk.PointsLeaderboardRow{NetworkName: "synthetic", TotalPoints: 2.5, RankPoints: 7, Position: 7},
		PointsLeaderboardPublic: true,
		Ranked:                  true,
	}
	answer, err := json.Marshal(me)
	if err != nil {
		t.Fatal(err)
	}
	calls := run("leaderboard", string(answer))
	if len(calls) != 1 || calls[0].Error != nil {
		t.Fatalf("the row did not decode: %+v", calls)
	}
	if want := []string{"synthetic 7 public ranked"}; !reflect.DeepEqual(calls[0].Experiments, want) {
		t.Errorf("the wrapper reads the row as %q, want %q", calls[0].Experiments, want)
	}
	back := &sdk.PointsLeaderboardMe{}
	if err := json.Unmarshal(calls[0].Result, back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, me) {
		t.Errorf("the row changed on its way back: %s", calls[0].Result)
	}
}

// The generator refuses a data type whose own MarshalJSON it has no shape for,
// so a new one can't reach the c++ wrapper undecodable.
func TestOwnJsonShapeMustBeDeclared(t *testing.T) {
	g := testingPreferenceGenerator(t)
	pkg := testingPreferenceType(t, g, "ExperimentAssignmentList").Pkg()
	undeclared := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "TestingUndeclaredAnswer", nil), types.NewStruct(nil, nil), nil)
	receiver := types.NewVar(token.NoPos, pkg, "self", types.NewPointer(undeclared))
	results := types.NewTuple(
		types.NewVar(token.NoPos, pkg, "", types.NewSlice(types.Typ[types.Byte])),
		types.NewVar(token.NoPos, pkg, "", types.Universe.Lookup("error").Type()),
	)
	undeclared.AddMethod(types.NewFunc(token.NoPos, pkg, "MarshalJSON", types.NewSignatureType(receiver, nil, nil, nil, results, false)))

	g.dataTypes = map[string]*types.Named{"TestingUndeclaredAnswer": undeclared}
	var output strings.Builder
	if err := g.hppDataTypes(&output); err == nil || !strings.Contains(err.Error(), "TestingUndeclaredAnswer") {
		t.Fatalf("a type with a json shape the wrapper can't know was accepted: %v", err)
	}
}

// What one run of the program's callback got.
type testingAnswerCall struct {
	Result json.RawMessage `json:"result"`
	Error  *string         `json:"error"`
	// one line per decoded element, in the order the host sees them
	Experiments []string `json:"experiments"`
}

// Compiles the generated wrapper into a program that hands an answer to a
// trampoline as the library does, and returns the runs of its callback. The
// arguments: the trampoline ("oneshot", "retained", "leaderboard" for the row's
// decoder alone, or "direct" for a call that returns its answer), the answer's
// json, the call's error, "throw". The program stands in for the library.
func testingAnswerProgram(t *testing.T) func(arguments ...string) []testingAnswerCall {
	t.Helper()
	compiler, err := exec.LookPath("clang++")
	if err != nil {
		t.Skip("clang++ is not installed")
	}
	jsonInclude := os.Getenv("NLOHMANN_INCLUDE")
	if jsonInclude == "" {
		jsonInclude = "/opt/homebrew/include"
	}
	if _, err := os.Stat(filepath.Join(jsonInclude, "nlohmann", "json.hpp")); err != nil {
		t.Skipf("nlohmann/json.hpp is not under %s (set NLOHMANN_INCLUDE)", jsonInclude)
	}
	outputDirectory := testingCallbackStringGenerate(t)
	program := filepath.Join(outputDirectory, "answer_shape.cpp")
	if err := os.WriteFile(program, []byte(answerShapeProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(outputDirectory, "answer_shape")
	build := exec.Command(compiler, "-std=c++17",
		"-I"+filepath.Join(outputDirectory, "include"), "-I"+jsonInclude,
		"-o", binary, program)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile the generated wrapper: %v\n%s", err, output)
	}
	return func(arguments ...string) []testingAnswerCall {
		t.Helper()
		output, err := exec.Command(binary, arguments...).Output()
		if err != nil {
			t.Fatalf("%q: %v", arguments, err)
		}
		calls := []testingAnswerCall{}
		if err := json.Unmarshal(output, &calls); err != nil {
			t.Fatalf("%q: %s: %s", arguments, err, output)
		}
		return calls
	}
}

const answerShapeProgram = `#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <stdexcept>
#include <string>

#include "urnetwork_sdk.hpp"

static const char* directAnswer = nullptr;
static const char* directError = nullptr;

static char* copied(const std::string& s) {
	char* p = static_cast<char*>(std::malloc(s.size() + 1));
	std::memcpy(p, s.c_str(), s.size() + 1);
	return p;
}

extern "C" {
void urnet_free_string(char* s) {
	std::free(s);
}
char* urnet_unreadable_answer_error(const char* detail) {
	return copied(std::string("handed out: ") + detail);
}
char* urnet_parse_bittensor_challenge_message(const char*, char** out_error) {
	if (directError) {
		*out_error = copied(directError);
		return nullptr;
	}
	return copied(directAnswer);
}
}

int main(int argc, char** argv) {
	const std::string mode = 1 < argc ? argv[1] : "";
	const char* answer = 2 < argc && *argv[2] ? argv[2] : nullptr;
	const char* error = 3 < argc && *argv[3] ? argv[3] : nullptr;
	const bool throws = 4 < argc;
	nlohmann::json calls = nlohmann::json::array();

	if (mode == "leaderboard") {
		nlohmann::json call;
		try {
			const auto me = urnet::detail::parseJson<urnet::PointsLeaderboardMe>(answer);
			std::string line = "no row";
			if (me.Row) {
				line = me.Row->network_name.value_or("") + " " + std::to_string(me.Row->rank_points);
			}
			line += me.PointsLeaderboardPublic ? " public" : " private";
			line += me.Ranked ? " ranked" : " unranked";
			call["experiments"].push_back(line);
			call["result"] = me;
		} catch (const std::exception& e) {
			call["error"] = e.what();
		}
		calls.push_back(call);
		std::printf("%s\n", calls.dump().c_str());
		return 0;
	}

	if (mode == "direct") {
		directAnswer = answer;
		directError = error;
		nlohmann::json call = nlohmann::json::object();
		try {
			call["result"] = urnet::parseBittensorChallengeMessage("synthetic")->Timestamp;
		} catch (const urnet::Error& e) {
			call["error"] = e.what();
		}
		calls.push_back(call);
		std::printf("%s\n", calls.dump().c_str());
		return 0;
	}

	const urnet::SubscriptionBalanceCallback callback =
		[&calls, throws](std::optional<urnet::SubscriptionBalanceResult> result, std::optional<std::string> err) {
			nlohmann::json call = nlohmann::json::object();
			if (result) {
				call["result"] = *result;
				if (result->experiments) {
					for (const auto& experiment : *result->experiments) {
						call["experiments"].push_back(experiment.surface + " " + experiment.experiment_id + " " + experiment.variant);
					}
				}
			}
			if (err) {
				call["error"] = *err;
			}
			calls.push_back(call);
			if (throws) {
				throw std::runtime_error("the host's own");
			}
		};
	if (mode == "oneshot") {
		// frees its callback
		urnet::detail::oneshot_subscription_balance(new urnet::SubscriptionBalanceCallback(callback), answer, error);
	} else {
		urnet::SubscriptionBalanceCallback retained = callback;
		urnet::detail::retained_subscription_balance(&retained, answer, error);
	}
	std::printf("%s\n", calls.dump().c_str());
	return 0;
}
`
