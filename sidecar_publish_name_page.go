//go:build js && sidecar_page

package sdk

// The public names on ur.io. A page's script holds no secret, and the address of
// a name for whoever has it is one: the snapshot leaves it out, and the key
// origin's own frame copies it at the person's tap (js/page_views.json, "frame").

const sidecarPublishNameLinkApart = true

// The address of an open name, for the key origin's frame alone.
func (self *SidecarPublishNameViewController) GetNameLink(key string) string {
	return self.nameLink(key)
}
