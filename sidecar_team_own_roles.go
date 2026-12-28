//go:build !ios_extension

package sdk

// sidecar_team_own_roles.go -- the roles that a Team makes of its own (DESIGN-UI.md's
// TM5 and TM6; DESIGN §7.5 and §7.9; owner decisions 1286 and 1290).
//
//   - A role has two halves. Its access is a name, a group for people, a tag for
//     devices and a range of addresses, all in the Team's policy, so it is changed in
//     the person's one draft of the policy (sidecar_team_rules_draft.go).
//   - Its rights, what its people manage in the Team, are signed by Owners and Admins
//     on their own (sidecar_team_role_rights.go). Being in the role's group gives
//     nobody a right.
//   - A role keeps its id through every new name. The id is drawn here, so that the
//     change that is shown and the one that is saved are the same.
//   - A role's name is other people's words, and so is the address beside a person:
//     whoever edits the policy could write a colleague's address there. An address
//     counts as the person's once the server's list of the Team says so too.

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A role that the Team made (SidecarTeamAccessRoleRow.KindId).
const SidecarTeamAccessOwn = "own"

// A role has a range of addresses (SidecarTeamAccessRoleRow.RangeId).
const SidecarTeamRangeSet = "range"

// Why a role's name can't be saved (SidecarTeamOwnRole.NameErrorId), "" where it can.
const (
	SidecarTeamRoleNameEmpty = "empty"
	// another role of the Team has it, or a built-in one
	SidecarTeamRoleNameTaken   = "taken"
	SidecarTeamRoleNameTooLong = "too_long"
	// it has a sign that no name may have
	SidecarTeamRoleNameNotAllowed = "not_allowed"
)

// A role in the draft has no name that can be saved
// (SidecarTeamRulesDraftState.ReviewReasonId).
const SidecarTeamRulesRoleName = "role_name"

// What a role's people may manage in the Team (RightId), as the Team's log names them.
const (
	SidecarTeamRightRead    = "read"
	SidecarTeamRightPolicy  = "policy"
	SidecarTeamRightDevices = "devices"
	SidecarTeamRightPeople  = "people"
	SidecarTeamRightKeys    = "keys"
	SidecarTeamRightBilling = "billing"
)

var sidecarTeamRightIds = []string{SidecarTeamRightRead, SidecarTeamRightPolicy, SidecarTeamRightDevices, SidecarTeamRightPeople, SidecarTeamRightKeys, SidecarTeamRightBilling}

// The longest name of a role, in bytes, as DESIGN §8.4 has it.
const sidecarTeamRoleNameByteCount = 256

// The shortest and the longest prefix of a role's range.
const (
	sidecarTeamRangeBitsMin = 18
	sidecarTeamRangeBitsMax = 28
)

// A role of the Team's own as the policy in force has it, or a built-in role's range.
type sidecarTeamOwnRole struct {
	id   string
	name string
	// group:<name> and tag:<name>, "" for a role without people or without devices
	group string
	tag   string
	// within the Team's block, such as 16.0/24; "" for none. /24 alone asks for the
	// next free one of that size
	addressRange string
	// the identity provider's group that it follows, "" for none
	directory string
	// that group as the provider called it
	follows string
	// a SidecarTeamRole* value, with a range and nothing else
	builtIn string
}

// What the log signs for a role: its rights, and who has them.
type sidecarTeamRoleRights struct {
	roleId    string
	rights    []string
	memberIds []string
}

// A role as the person writes it. Immutable.
type sidecarTeamOwnRoleFields struct {
	id         string
	name       string
	forPeople  bool
	forDevices bool
	// how many addresses its range has, 0 for no range
	rangeSize int64
}

func (self *sidecarTeamOwnRole) fields() *sidecarTeamOwnRoleFields {
	return &sidecarTeamOwnRoleFields{
		id: self.id, name: self.name, forPeople: self.group != "", forDevices: self.tag != "", rangeSize: sidecarTeamRangeSizeOf(self.addressRange),
	}
}

// How many addresses a range has, 0 for none.
func sidecarTeamRangeSizeOf(addressRange string) int64 {
	_, bitsText, _ := strings.Cut(addressRange, "/")
	bits, err := strconv.Atoi(bitsText)
	if err != nil || bits < sidecarTeamRangeBitsMin || sidecarTeamRangeBitsMax < bits {
		return 0
	}
	return 1 << (32 - bits)
}

// The sizes that a range can have, the smallest first.
func sidecarTeamRangeSizes() *Int64List {
	sizes := NewInt64List()
	for bits := sidecarTeamRangeBitsMax; sidecarTeamRangeBitsMin <= bits; bits -= 1 {
		sizes.Add(1 << (32 - bits))
	}
	return sizes
}

// What the page calls an own role, whether it is saved or only in the draft.
func sidecarTeamOwnRoleKey(id string) string {
	return SidecarTeamAccessOwn + ":" + id
}

// Why no role can have name, as DESIGN §8.4 refuses it, "" where one can.
func sidecarTeamRoleNameError(name string) string {
	switch {
	case strings.Trim(name, " ") == "":
		return SidecarTeamRoleNameEmpty
	case sidecarTeamRoleNameByteCount < len(name):
		return SidecarTeamRoleNameTooLong
	case !utf8.ValidString(name) || strings.ContainsFunc(name, sidecarTeamRoleNameRefuses):
		return SidecarTeamRoleNameNotAllowed
	}
	return ""
}

// The signs that no role's name has: those that end a line, turn text around or show
// nothing. A list of code points and no table of Go's, as every reader of the policy
// has the same one.
func sidecarTeamRoleNameRefuses(sign rune) bool {
	switch sign {
	case 0x061c, 0x180e, 0x200b, 0x200e, 0x200f, 0x3164, 0xfeff, 0xfffd:
		return true
	}
	for _, span := range [][2]rune{{0x0000, 0x001f}, {0x007f, 0x009f}, {0x2028, 0x202e}, {0x2060, 0x2069}, {0xfff9, 0xfffb}} {
		if span[0] <= sign && sign <= span[1] {
			return true
		}
	}
	return false
}

// A role's name in the letters of a group's or a tag's: "" for a name without any.
func sidecarTeamRoleSlug(name string) string {
	slug := strings.Builder{}
	gap := false
	for _, sign := range strings.ToLower(name) {
		if !('a' <= sign && sign <= 'z' || '0' <= sign && sign <= '9') {
			gap = slug.Len() != 0
			continue
		}
		if gap {
			slug.WriteByte('-')
			gap = false
		}
		if slug.WriteRune(sign); 40 <= slug.Len() {
			break
		}
	}
	return slug.String()
}

// One own role as the pages show it.
type sidecarTeamOwnRoleEntry struct {
	// as the policy in force has it, nil for one that the draft adds
	role *sidecarTeamOwnRole
	// what the draft does with it, nil for nothing
	edit   *sidecarTeamRulesEdit
	fields *sidecarTeamOwnRoleFields
	mark   string
}

// The own roles in force with the draft in them, then those that it adds, and how many
// conflicts there are: a role that the draft changes and somebody else took out.
func (self *sidecarTeamRulesDraft) layRoles(roles []*sidecarTeamOwnRole) ([]*sidecarTeamOwnRoleEntry, int) {
	entries, byId := []*sidecarTeamOwnRoleEntry{}, map[string]*sidecarTeamOwnRoleEntry{}
	for _, role := range roles {
		if role.builtIn == "" {
			entry := &sidecarTeamOwnRoleEntry{role: role, fields: role.fields()}
			entries, byId[role.id] = append(entries, entry), entry
		}
	}
	conflictCount := 0
	if self == nil {
		return entries, conflictCount
	}
	for _, edit := range self.edits {
		if edit.role == nil {
			continue
		}
		entry := byId[edit.role.id]
		switch {
		case edit.act == sidecarTeamRulesEditRoleAdd && entry == nil:
			entries = append(entries, &sidecarTeamOwnRoleEntry{edit: edit, fields: edit.role, mark: SidecarTeamRulesMarkAdded})
		case edit.act == sidecarTeamRulesEditRoleSet && entry == nil:
			conflictCount += 1
			entries = append(entries, &sidecarTeamOwnRoleEntry{edit: edit, fields: edit.role, mark: SidecarTeamRulesMarkConflict})
		case edit.act == sidecarTeamRulesEditRoleSet:
			entry.edit, entry.fields, entry.mark = edit, edit.role, SidecarTeamRulesMarkChanged
		case edit.act == sidecarTeamRulesEditRoleRemove && entry != nil:
			entry.edit, entry.mark = edit, SidecarTeamRulesMarkRemoved
		}
	}
	return entries, conflictCount
}

// The draft without what it does to the role with id. A role that it added is gone, and
// its people with it.
func (self *sidecarTeamRulesDraft) undoRole(id string) *sidecarTeamRulesDraft {
	return self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		return slices.DeleteFunc(edits, func(edit *sidecarTeamRulesEdit) bool {
			return edit.role != nil && edit.role.id == id || edit.group == sidecarTeamOwnRoleKey(id)
		})
	})
}

// The draft with a role that is in no policy yet.
func (self *sidecarTeamRulesDraft) addRole(fields *sidecarTeamOwnRoleFields) *sidecarTeamRulesDraft {
	return self.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRoleAdd, role: fields})
}

// The draft with entry's role as fields say: no edit where that is what the policy
// says.
func (self *sidecarTeamRulesDraft) setRole(entry *sidecarTeamOwnRoleEntry, fields *sidecarTeamOwnRoleFields) *sidecarTeamRulesDraft {
	key := sidecarTeamOwnRoleKey(fields.id)
	next := self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		kept := edits[:0]
		for _, edit := range edits {
			switch {
			case !fields.forPeople && edit.group == key:
				// a role without people has nobody to add
				continue
			case edit.role != nil && edit.role.id == fields.id:
				if entry.role != nil && *entry.role.fields() == *fields {
					continue
				}
				changed := *edit
				changed.role = fields
				edit = &changed
			}
			kept = append(kept, edit)
		}
		return kept
	})
	if entry.edit == nil && entry.role != nil && *entry.role.fields() != *fields {
		return next.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRoleSet, role: fields})
	}
	return next
}

// The draft without entry's role: one that is saved goes with the next save.
func (self *sidecarTeamRulesDraft) removeRole(entry *sidecarTeamOwnRoleEntry) *sidecarTeamRulesDraft {
	next := self.undoRole(entry.fields.id)
	if entry.role == nil {
		return next
	}
	return next.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRoleRemove, role: entry.role.fields()})
}

// Why the role's name can't be saved beside the Team's others, "" where it can.
func (self *sidecarTeamRulesLaid) roleNameError(entry *sidecarTeamOwnRoleEntry) string {
	name := strings.Trim(entry.fields.name, " ")
	if entry.role != nil && entry.role.name == name {
		return ""
	}
	if reason := sidecarTeamRoleNameError(name); reason != "" {
		return reason
	}
	for _, role := range sidecarTeamRoles {
		if strings.EqualFold(name, role) || strings.EqualFold(name, strings.ReplaceAll(role, "_", " ")) {
			return SidecarTeamRoleNameTaken
		}
	}
	for _, other := range self.roles {
		if other != entry && other.mark != SidecarTeamRulesMarkRemoved && strings.EqualFold(strings.Trim(other.fields.name, " "), name) {
			return SidecarTeamRoleNameTaken
		}
	}
	return ""
}

// The own role with key, nil for none.
func (self *sidecarTeamRulesLaid) role(key string) *sidecarTeamOwnRoleEntry {
	for _, entry := range self.roles {
		if sidecarTeamOwnRoleKey(entry.fields.id) == key {
			return entry
		}
	}
	return nil
}

// The group whose people a page changes, by its own key or an own role's, and the key
// under which the draft has its people: a role that has no group yet is in the draft
// under its own. nil for none.
func (self *sidecarTeamRulesLaid) group(key string) (*sidecarTeamAccessRole, string) {
	if self.book == nil {
		return nil, ""
	}
	if entry := self.role(key); entry != nil {
		switch {
		case !entry.fields.forPeople || entry.mark == SidecarTeamRulesMarkRemoved || entry.mark == SidecarTeamRulesMarkConflict:
			return nil, ""
		case entry.role != nil && entry.role.group != "":
			key = entry.role.group
		default:
			return &sidecarTeamAccessRole{key: key, kind: SidecarTeamAccessGroup, name: entry.fields.name}, key
		}
	}
	if role := self.book.roles[key]; role != nil && role.kind == SidecarTeamAccessGroup {
		return role, key
	}
	return nil, ""
}

// The edits with each own role as the policy will have it, and a new role's people in
// the group that it gets. A role's group and tag are named after it, by a name that
// the policy doesn't have.
func (self *sidecarTeamAccessBook) sentRoles(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
	inForce, groups, taken := map[string]*sidecarTeamOwnRole{}, map[string]string{}, map[string]bool{}
	for _, role := range self.ownRoles {
		if role.builtIn == "" {
			inForce[role.id] = role
			groups[sidecarTeamOwnRoleKey(role.id)] = role.group
		}
	}
	named := func(fields *sidecarTeamOwnRoleFields) string {
		slug := sidecarTeamRoleSlug(fields.name)
		if slug == "" || slug == "mail" || slug == "enclave" || strings.HasPrefix(slug, "enclave-") {
			// a name without such letters, or one that the policy keeps for itself
			slug = strings.TrimSuffix("role-"+slug, "-")
		}
		for i := 1; ; i += 1 {
			name := slug
			if 1 < i {
				name = fmt.Sprintf("%s-%d", slug, i)
			}
			if !taken[name] && self.roles["group:"+name] == nil && self.roles["tag:"+name] == nil {
				taken[name] = true
				return name
			}
		}
	}
	sent := make([]*sidecarTeamRulesEdit, 0, len(edits))
	for _, edit := range edits {
		if edit.role != nil {
			role := &sidecarTeamOwnRole{id: edit.role.id, name: strings.Trim(edit.role.name, " ")}
			was := inForce[role.id]
			if was == nil && edit.act == sidecarTeamRulesEditRoleRemove {
				// somebody else took it out already
				continue
			}
			if was == nil {
				was = &sidecarTeamOwnRole{}
			}
			if edit.act != sidecarTeamRulesEditRoleRemove {
				name := ""
				if edit.role.forPeople && was.group == "" || edit.role.forDevices && was.tag == "" {
					name = named(edit.role)
				}
				if edit.role.forPeople {
					if role.group, role.directory = was.group, was.directory; role.group == "" {
						role.group = "group:" + name
					}
				}
				if edit.role.forDevices {
					if role.tag = was.tag; role.tag == "" {
						role.tag = "tag:" + name
					}
				}
				switch size := edit.role.rangeSize; {
				case size == sidecarTeamRangeSizeOf(was.addressRange):
					role.addressRange = was.addressRange
				case size != 0:
					bits := 32
					for ; 1 < size; size >>= 1 {
						bits -= 1
					}
					role.addressRange = fmt.Sprintf("/%d", bits)
				}
				groups[sidecarTeamOwnRoleKey(role.id)] = role.group
			}
			made := *edit
			made.own = role
			edit = &made
		} else if strings.HasPrefix(edit.group, SidecarTeamAccessOwn+":") {
			group := groups[edit.group]
			if group == "" {
				continue
			}
			made := *edit
			made.group = group
			edit = &made
		}
		sent = append(sent, edit)
	}
	return sent
}

// The range as addresses of the Team's block, "" for none and where the block isn't
// known.
func (self *sidecarTeamAccessBook) rangeOf(addressRange string) netip.Prefix {
	if addressRange == "" || self.addresses == nil {
		return netip.Prefix{}
	}
	block, err := netip.ParsePrefix(self.addresses.Block)
	if err != nil || !block.Addr().Is4() {
		return netip.Prefix{}
	}
	first := block.Addr().As4()
	prefix, err := netip.ParsePrefix(fmt.Sprintf("%d.%d.%s", first[0], first[1], addressRange))
	if err != nil {
		return netip.Prefix{}
	}
	return prefix
}

// Puts a range into row, with how many of its addresses devices have.
func (self *sidecarTeamAccessBook) setRange(row *SidecarTeamAccessRoleRow, addressRange string) {
	if row.RangeSize = sidecarTeamRangeSizeOf(addressRange); row.RangeSize == 0 {
		return
	}
	row.RangeId = SidecarTeamRangeSet
	prefix := self.rangeOf(addressRange)
	if !prefix.IsValid() {
		return
	}
	row.Range = prefix.String()
	for _, device := range self.sidecarTeamAccess.devices {
		if address, err := netip.ParseAddr(device.address); err == nil && prefix.Contains(address) {
			row.RangeTaken += 1
		}
	}
}

// The Team's own roles as roles of the policy, each with its group's people, its tag's
// devices and the rules of both. They go beside the policy's in roles, and what they are
// made of is no role of its own in the list.
func (self *sidecarTeamAccessBook) addOwnRoles() {
	self.made = map[string]bool{}
	for _, own := range self.ownRoles {
		if own.builtIn != "" {
			continue
		}
		role := &sidecarTeamAccessRole{key: sidecarTeamOwnRoleKey(own.id), kind: SidecarTeamAccessOwn, name: own.name, addressRange: own.addressRange, ofPeople: own.group != ""}
		for _, key := range []string{own.group, own.tag} {
			if part := self.roles[key]; part != nil {
				self.made[key] = true
				role.people, role.deviceIds = append(role.people, part.people...), append(role.deviceIds, part.deviceIds...)
				role.owners, role.reach = append(role.owners, part.owners...), append(role.reach, part.reach...)
				role.directory = role.directory || part.directory
			}
		}
		slices.Sort(role.reach)
		role.reach = slices.Compact(role.reach)
		self.own = append(self.own, role)
		self.roles[role.key] = role
	}
}

// Whether the server's list of the Team says that email is the member's.
func (self *sidecarTeamAccessBook) addressId(memberId string, email string) string {
	if listed := self.sidecarTeamAccess.emails[memberId]; memberId != "" && email != "" && strings.EqualFold(listed, email) {
		return ""
	}
	return SidecarTeamAddressUnconfirmed
}

// What the log signs for the role with id, never nil.
func (self *sidecarTeamAccessBook) rightsOf(id string) *sidecarTeamRoleRights {
	for _, rights := range self.rights {
		if rights.roleId == id {
			return rights
		}
	}
	return &sidecarTeamRoleRights{roleId: id}
}

// The rows of the roles' list: the Team's own with the draft in them, the seven that are
// built in, then the groups and tags that no role is made of.
func (self *sidecarTeamRulesLaid) roleRows() []*SidecarTeamAccessRoleRow {
	rows := []*SidecarTeamAccessRoleRow{}
	for _, entry := range self.roles {
		role := self.book.roles[sidecarTeamOwnRoleKey(entry.fields.id)]
		if role == nil {
			role = &sidecarTeamAccessRole{key: sidecarTeamOwnRoleKey(entry.fields.id), kind: SidecarTeamAccessOwn}
		}
		row := role.row()
		row.Name, row.MarkId = sidecarViewLine(entry.fields.name), entry.mark
		self.book.setRange(row, role.addressRange)
		rows = append(rows, row)
	}
	ranges := map[string]string{}
	for _, own := range self.book.ownRoles {
		if own.builtIn != "" {
			ranges[own.builtIn] = own.addressRange
		}
	}
	for _, builtIn := range []bool{true, false} {
		for _, role := range self.book.sidecarTeamAccess.roles {
			if (role.kind == SidecarTeamAccessBuiltIn) != builtIn || self.book.made[role.key] {
				continue
			}
			row := role.row()
			if builtIn {
				self.book.setRange(row, ranges[role.name])
			}
			rows = append(rows, row)
		}
	}
	return rows
}
