//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The refusal of a call that the attached `ur daemon` does not serve, for each build whose results name it.

import (
	"errors"
)

// The id of a refusal: this build makes the call, and the daemon it is attached to does not serve it. A screen shows
// that the part is unavailable here.
const SidecarErrorUnsupported = "unsupported"

// The id is the whole text, since an app's binding carries nothing else of an error.
var errSidecarRemoteNoMethod = errors.New(SidecarErrorUnsupported)
