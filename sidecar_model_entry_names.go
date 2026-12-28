//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_entry_names.go -- the shown name (sidecar_model_names.go) of a model that the core's catalog lists. The
// browser extension's program has no catalog: it names a model by its name alone.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// The model's name without its provider, its effort and where it runs, which a
// row says beside it. name is one of the model's catalog names, "" for the
// entry's own; entry is nil where only the name is known. A name of an unknown
// form comes back as it is, and only no name gives none.
func sidecarModelShownName(entry *sidecar.InferModelsEntry, name string) string {
	if entry != nil && entry.Attached != nil {
		return sidecarShownText(entry.Attached.Model)
	}
	provider := ""
	if entry != nil {
		provider = entry.Provider
		if name == "" {
			name = entry.Name
		}
		if entry.Alias != "" && (name == entry.Name || slices.Contains(entry.Names, name)) {
			name = entry.Alias
		}
	}
	return sidecarModelNameOf(provider, sidecarShownText(name))
}
