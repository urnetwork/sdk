package sdk

// hosted_proxies_status_test.go -- what is said about hosted proxies once they
// are part of Pro (hosted_proxies_status.go), and the Pro features notice for
// the same answer. Both replay js/test/hosted_proxies_vectors.json, which
// js/test/hosted_proxies.test.ts replays too.

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

type hostedProxiesStatusVector struct {
	Name   string          `json:"name"`
	Result json.RawMessage `json:"result"`
	Want   struct {
		Prompt       string `json:"prompt"`
		EndTime      int64  `json:"end_time"`
		PartOfPro    bool   `json:"part_of_pro"`
		Entry        string `json:"entry"`
		ProxyCount   int    `json:"proxy_count"`
		NoticePrompt string `json:"notice_prompt"`
		EmbedAddress string `json:"embed_address"`
	} `json:"want"`
}

type hostedProxiesRefusalVector struct {
	Name  string                  `json:"name"`
	Error *AuthNetworkClientError `json:"error"`
	Want  struct {
		Prompt            string `json:"prompt"`
		PartOfPro         bool   `json:"part_of_pro"`
		Entry             string `json:"entry"`
		EmbedAddress      string `json:"embed_address"`
		ClientLimitPrompt string `json:"client_limit_prompt"`
	} `json:"want"`
}

type hostedProxiesVectors struct {
	Status  []*hostedProxiesStatusVector  `json:"status"`
	Refusal []*hostedProxiesRefusalVector `json:"refusal"`
}

func loadHostedProxiesVectors(t *testing.T) *hostedProxiesVectors {
	t.Helper()
	data, err := os.ReadFile("js/test/hosted_proxies_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := &hostedProxiesVectors{}
	if err := json.Unmarshal(data, vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Status) == 0 || len(vectors.Refusal) == 0 {
		t.Fatal("the vectors are empty")
	}
	return vectors
}

// The wire strings are the server's, and the others the platforms'.
func TestHostedProxiesConstants(t *testing.T) {
	for name, pin := range map[string][2]string{
		"HostedProxiesIncluded":                     {HostedProxiesIncluded, "included"},
		"HostedProxiesGrace":                        {HostedProxiesGrace, "grace"},
		"HostedProxiesProRequired":                  {HostedProxiesProRequired, "pro_required"},
		"HostedProxiesPromptNone":                   {HostedProxiesPromptNone, ""},
		"HostedProxiesPromptGrace":                  {HostedProxiesPromptGrace, "grace"},
		"HostedProxiesPromptProRequired":            {HostedProxiesPromptProRequired, "pro_required"},
		"HostedProxiesEntryUnchanged":               {HostedProxiesEntryUnchanged, ""},
		"HostedProxiesEntrySite":                    {HostedProxiesEntrySite, "site"},
		"HostedProxiesEntryUpgrade":                 {HostedProxiesEntryUpgrade, "upgrade"},
		"HostedProxiesEmbedAddress":                 {HostedProxiesEmbedAddress, "support@ur.io"},
		"AuthNetworkClientReasonProxyProRequired":   {AuthNetworkClientReasonProxyProRequired, "proxy_pro_required"},
		"ProFeaturesPromptStoppedGrace":             {ProFeaturesPromptStoppedGrace, "stopped_grace"},
		"ProFeaturesPromptHostedProxiesGrace":       {ProFeaturesPromptHostedProxiesGrace, "hosted_proxies_grace"},
		"ProFeaturesPromptHostedProxiesProRequired": {ProFeaturesPromptHostedProxiesProRequired, "hosted_proxies_pro_required"},
	} {
		if pin[0] != pin[1] {
			t.Errorf("%s = %q, want %q", name, pin[0], pin[1])
		}
	}
}

// What a proxies list says: nothing before the rule is in force or from an
// older server, the date only as the server sent it, and never an upgrade to a
// network with Pro. The notice says it only to a network that holds a proxy.
func TestHostedProxiesStatusVectors(t *testing.T) {
	for _, vector := range loadHostedProxiesVectors(t).Status {
		var result *NetworkClientsResult
		if !bytes.Equal(bytes.TrimSpace(vector.Result), []byte("null")) {
			result = &NetworkClientsResult{}
			if err := json.Unmarshal(vector.Result, result); err != nil {
				t.Fatalf("%s: %v", vector.Name, err)
			}
		}
		want := HostedProxiesStatus{
			Prompt:       vector.Want.Prompt,
			EndTime:      vector.Want.EndTime,
			PartOfPro:    vector.Want.PartOfPro,
			Entry:        vector.Want.Entry,
			EmbedAddress: vector.Want.EmbedAddress,
		}
		if status := HostedProxiesStatusFor(result); *status != want {
			t.Errorf("%s: %+v, want %+v", vector.Name, *status, want)
		}
		features := ProFeaturesStatusFor(result)
		if *features.HostedProxies != want {
			t.Errorf("%s: the notice carries %+v, want %+v", vector.Name, *features.HostedProxies, want)
		}
		if features.ProxyCount != vector.Want.ProxyCount {
			t.Errorf("%s: %d proxies, want %d", vector.Name, features.ProxyCount, vector.Want.ProxyCount)
		}
		if features.Prompt != vector.Want.NoticePrompt {
			t.Errorf("%s: the notice prompts %q, want %q", vector.Name, features.Prompt, vector.Want.NoticePrompt)
		}
	}
}

func TestHostedProxiesRefusalVectors(t *testing.T) {
	for _, vector := range loadHostedProxiesVectors(t).Refusal {
		status := HostedProxiesStatusForRefusal(vector.Error)
		want := HostedProxiesStatus{
			Prompt:       vector.Want.Prompt,
			PartOfPro:    vector.Want.PartOfPro,
			Entry:        vector.Want.Entry,
			EmbedAddress: vector.Want.EmbedAddress,
		}
		if *status != want {
			t.Errorf("%s: %+v, want %+v", vector.Name, *status, want)
		}
		if prompt := clientLimitPromptForRefusal(vector.Error); prompt != vector.Want.ClientLimitPrompt {
			t.Errorf("%s: the app offers %q, want %q", vector.Name, prompt, vector.Want.ClientLimitPrompt)
		}
	}
}

// A clone shares nothing with its source: a snapshot an app holds does not
// change under it.
func TestProFeaturesStatusCloneCopiesHostedProxies(t *testing.T) {
	status := &ProFeaturesStatus{HostedProxies: &HostedProxiesStatus{Prompt: HostedProxiesPromptGrace, EndTime: 1}}
	copied := cloneProFeaturesStatus(status)
	status.HostedProxies.EndTime = 2
	connect.AssertEqual(t, copied.HostedProxies.EndTime, int64(1))
	connect.AssertEqual(t, cloneProFeaturesStatus(&ProFeaturesStatus{}).HostedProxies != nil, true)
}

// The refusal reaches an auth-client caller with its reason, and still opens the
// upgrade flow as every plan refusal does.
func TestAuthNetworkClientProxyProRequiredRefusal(t *testing.T) {
	api := newClientLimitPromptApi(t, func() ([]byte, error) {
		return []byte(`{"proxy_config_result":null,"error":{"client_limit_exceeded":false,"upgrade_required":true,"reason":"proxy_pro_required","message":"Hosted proxies are part of Pro."}}`), nil
	})
	result, err := authNetworkClientNow(t, api)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, result.Error.Reason, AuthNetworkClientReasonProxyProRequired)
	connect.AssertEqual(t, result.Error.ClientLimitPrompt, ClientLimitPromptUpgrade)
	connect.AssertEqual(t, HostedProxiesStatusForRefusal(result.Error).Prompt, HostedProxiesPromptProRequired)
}
