//go:build !sidecar_page

package sdk

// ech.go — the space's encrypted client hello (ECH) state (connect
// net_ech.go, connect/ECH.md).
//
// Each space owns one connect.EchConfigStore for the names the platform's
// edge serves for it, and its strategy dials those names with ECH while the
// store holds a config list and ECH works on the network. The list comes
// from the edge: the config list header of the space's own api responses,
// and a rejection's retry configs. A space starts from the state it stored
// last (`.ech_config`), else from the list built into the app for its host
// (bundledEchConfigLists). With neither, the store holds nothing and every
// dial is what it was before ECH: nothing changes until the edge has keys
// and says so.

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
)

// The ECH config lists built into the app, by the space host the platform's
// edge serves: the edge's current ECHConfigList in standard base64, as the
// server's `echctl bundle` prints it (connect/ECH.md "Distribution"). A list
// here only starts a space that has stored none; the edge's own list and its
// word that it has none outrank it. Empty while the edge holds no keys.
var bundledEchConfigLists = map[string]string{}

// The local state file of a space's ECH state (connect.EchConfigState). It
// is a cache of the edge's public config, removed with the rest at a
// sign-out.
const echConfigStateFileName = ".ech_config"

// The names a space's ECH config list is for: the hosts of its api and
// platform urls, their family names (familyServiceUrl), and its gossip host,
// the names the edge serves for the space. Only names under the space host
// count: an api, platform or gossip url a space overrides to another domain
// may be served by something other than the edge, and an ECH dial there
// would fail, which counts against ECH on the network for every edge name. A
// url that names no host adds nothing.
func spaceEchEdgeHosts(key *NetworkSpaceKey, values *NetworkSpaceValues, apiUrl string, platformUrl string) []string {
	spaceHost := connect.NormalizeExtenderNetworkHost(spaceHostName(key, values))
	edgeHosts := []string{}
	add := func(serviceUrl string) {
		parsedUrl, err := url.Parse(serviceUrl)
		if err != nil {
			return
		}
		hostName := connect.NormalizeExtenderNetworkHost(parsedUrl.Hostname())
		if spaceHost == "" || !strings.HasSuffix(hostName, "."+spaceHost) {
			return
		}
		if !slices.Contains(edgeHosts, hostName) {
			edgeHosts = append(edgeHosts, hostName)
		}
	}
	for _, serviceUrl := range []string{apiUrl, platformUrl} {
		add(serviceUrl)
		add(familyServiceUrl(serviceUrl, 4))
		add(familyServiceUrl(serviceUrl, 6))
	}
	add(GossipUrl(key, values))
	return edgeHosts
}

// The space's ECH store, started from its stored state or its host's
// bundled list, and persisting each change to asyncLocalState. A space
// without storage keeps its state in memory. The store follows network
// changes until ctx is done.
func newSpaceEchConfigStore(
	ctx context.Context,
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	apiUrl string,
	platformUrl string,
	asyncLocalState *AsyncLocalState,
	log connect.Logger,
) *connect.EchConfigStore {
	echSettings := connect.DefaultEchSettings()
	echSettings.Log = log
	store := connect.NewEchConfigStore(ctx, spaceEchEdgeHosts(key, values, apiUrl, platformUrl), echSettings)
	if asyncLocalState != nil {
		if state, ok := asyncLocalState.GetLocalState().getEchConfigState(); ok {
			store.RestoreState(state)
		}
	}
	if encodedConfigList, ok := bundledEchConfigLists[spaceHostName(key, values)]; ok {
		configList, err := connect.DecodeEchConfigList(encodedConfigList)
		if err == nil {
			_, err = store.SetConfigList(configList, connect.EchConfigSourceBundle)
		}
		if err != nil && log != nil {
			log.Infof("[ech]bundled config list unusable: %s\n", err)
		}
	}
	if asyncLocalState != nil {
		localState := asyncLocalState.GetLocalState()
		store.AddChangeListener(func() {
			// queued on the local state's writer, in change order; the list
			// changes a few times in a process's life, so the queue has room.
			// Each write takes the store's state when it runs, so the last
			// write is the newest.
			asyncLocalState.serialAsync(func() error {
				return localState.setEchConfigState(store.State())
			})
		})
	}
	return store
}

// The space's stored ECH state, or false for none or an unreadable file.
func (self *LocalState) getEchConfigState() (connect.EchConfigState, bool) {
	stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, echConfigStateFileName))
	if err != nil {
		return connect.EchConfigState{}, false
	}
	var state connect.EchConfigState
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		return connect.EchConfigState{}, false
	}
	return state, true
}

// Stores the space's ECH state.
func (self *LocalState) setEchConfigState(state connect.EchConfigState) error {
	stateBytes, err := json.Marshal(&state)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(self.localStorageDir, echConfigStateFileName), stateBytes, LocalStorageFilePermissions)
}
