//go:build js && wasm && sidecar_page

// Taking a person's stores out of the browser, for a sign-out that removes this browser (§18.8's sign-out row, §5.6;
// owner decision 1187). The core decides whether a store may go, and marks the sign-out first (sidecar's
// storage_logout.go), so a removal that was cut short is finished at the next start: a store's own name goes last.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

// Removes every store that this browser holds for the instance, none of them open.
func removePageStores(instance string) error {
	stores := newOpfsFs(instance, defaultOpfsSettings())
	names, err := stores.StorageRoots()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := stores.RemoveStorageRoot(name); err != nil {
			return err
		}
	}
	return nil
}

// The directory of the instance's stores, fs.ErrNotExist where this browser holds none. Nothing is made.
func (self *opfsFs) stores() (js.Value, error) {
	above, err := opfsTop()
	if err != nil {
		return js.Undefined(), err
	}
	for _, name := range []string{opfsStoreDirectoryName, self.instance} {
		if above, err = awaitBrowser(above, "getDirectoryHandle", name); err != nil {
			return js.Undefined(), opfsError(err)
		}
	}
	return above, nil
}

// Whether err says that this browser can hold no store at all, or not in this window, as in a private one of Firefox's.
// Any other failure to reach its private files says nothing of what is in them.
func opfsHoldsNone(err error) bool {
	var refused *browserCallError
	return errors.Is(err, sidecar.ErrStorageUnsupported) && (!errors.As(err, &refused) || refused.name == "SecurityError")
}

// The names of the stores that this browser holds for the instance, whole or not: none where it can hold none.
func (self *opfsFs) StorageRoots() ([]string, error) {
	stores, err := self.stores()
	if errors.Is(err, fs.ErrNotExist) || opfsHoldsNone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := callBrowser(stores, "entries")
	if err != nil {
		return nil, opfsError(err)
	}
	directory := &opfsDirectory{names: entries}
	names := []string{}
	for {
		found, err := directory.Next(64)
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range found {
			if entry.Kind == sidecar.StorageFileDirectory && !strings.HasSuffix(entry.Name, opfsOpenSuffix) {
				names = append(names, entry.Name)
			}
		}
	}
}

// Removes the closed store in directory with all it holds, nil where there is none. The browser removes no file with an
// open handle, another Worker's neither, and takes those of a Worker that ended back a moment later: that is waited for,
// and ErrStorageHeld is for a store that something still has open after it.
func (self *opfsFs) RemoveStorageRoot(directory string) error {
	if !isOpfsName(directory) || strings.HasSuffix(directory, opfsOpenSuffix) {
		return fmt.Errorf("storage: %q names no store directory", directory)
	}
	stores, err := self.stores()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, name := range []string{directory + opfsOpenSuffix, directory} {
		_, err := self.whileHeld(func() (js.Value, error) {
			return awaitBrowser(stores, "removeEntry", name, map[string]any{"recursive": true})
		})
		if err = opfsError(err); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
