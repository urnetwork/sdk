//go:build js && wasm && sidecar_page

// An Owner's or Admin's ur.io takes a role from somebody who left the group that it follows, as their app and ur daemon do
// (sidecar's directory_roles_leave.go; DESIGN.md §7.6): a Team whose admins use ur.io alone has no other device that would.
// The core's component does it all, takes only, and does nothing on a device that may not sign it.

package main

const pageDirectoryRolesPartName = "directory-roles"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageDirectoryRolesPartName, start: startPageDirectoryRoles})
}

// The part's component is the Sidecar's own, which ends it with itself.
type pageDirectoryRoles struct{}

func (pageDirectoryRoles) Close() {}

func startPageDirectoryRoles(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.local == nil {
		return nil, errPageView
	}
	if _, err := network.local.AddComponent(network.local.NewDirectoryRolesComponent(nil)); err != nil {
		return nil, err
	}
	return pageDirectoryRoles{}, nil
}
