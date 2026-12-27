//go:build !ios_extension && js && sidecar_page

package sdk

// ur.io's page Worker knows no sign-in beside its core's enrollment, which names the person.
type sidecarSupportPerson struct{}

func sidecarSupportPersonOf(api *Api) sidecarSupportPerson {
	return sidecarSupportPerson{}
}

func (self sidecarSupportPerson) id() string {
	return ""
}
