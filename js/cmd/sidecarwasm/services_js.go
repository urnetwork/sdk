//go:build js && wasm && sidecar_page

// Existing services use the member Worker's own sidecar and carrier.
// No access token, callback or client secret crosses the frame boundary.
package main

// The lifetime of the connected-services host in the member Worker.
type pageServiceConnections struct {
	detach func()
}

// Release the scoped page connection host on network close.
func (self *pageServiceConnections) Close() {
	self.detach()
}

// Register the Worker before use. Each operation checks live admission.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name: "services",
		start: func(network *pageNetwork) (pageComponent, error) {
			detach, err := network.local.InstallPageServices()
			if err != nil {
				return nil, err
			}
			return &pageServiceConnections{detach: detach}, nil
		},
	})
}
