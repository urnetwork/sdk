//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agents_feed.go -- the rules of the agents' feed (DESIGN-UI.md's T5) and its mentions (T6), as functions of
// what was read and heard: which agents count as active, what a read of them says happened, how threads show, and whom
// a message goes to. Nothing here reads a clock or a source.

import (
	"cmp"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An agent's state as its harness last wrote it. Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarAgentStateWorking = "working"
	SidecarAgentStateWaiting = "waiting"
	SidecarAgentStateIdle    = "idle"
	SidecarAgentStateBlocked = "blocked"
	// it wrote nothing for a quarter of an hour
	SidecarAgentStateOffline = "offline"
	// it wrote none, or one this build does not know
	SidecarAgentStateUnknown = "unknown"
)

// What a row of the feed is (SidecarFeedRow.Kind).
const (
	// an agent's state and what it does, as it wrote them
	SidecarFeedKindStatus = "status"
	// an agent's summary of its work
	SidecarFeedKindSummary = "summary"
	// an agent that another agent started, with its task
	SidecarFeedKindLaunch = "launch"
	// a thread: its first message, and its newest replies
	SidecarFeedKindThread = "thread"
)

// Who is behind a message, as this device verified it (SidecarFeedRow.Trust).
const (
	SidecarAgentTrustPerson = "person"
	// a run of the member's own
	SidecarAgentTrustMember    = "member_run"
	SidecarAgentTrustSupport   = "support"
	SidecarAgentTrustUntrusted = "untrusted"
)

// Whom a message goes to (SidecarFeedRecipients.Kind).
const (
	// no mention, or @all: every agent of the member, in one thread
	SidecarFeedToAll = "all"
	// one message to each agent named, each its own thread
	SidecarFeedToNamed = "named"
	// a mention names no agent the member has: nothing is sent until the words change
	SidecarFeedToUnknown = "unknown"
	// a mention names an agent that is offline: nothing is sent until the words change
	SidecarFeedToOffline = "offline"
)

// The mention that names every agent.
const sidecarFeedMentionAll = "all"

// The kind of the message that closes its thread.
const sidecarFeedMessageClose = "close"

// An agent as it was read. Its texts are its own words, in one line but for the summary's, and never the app's.
type sidecarFeedAgent struct {
	name string
	// the run its status is of, "" for none
	runId           string
	hostName        string
	harness         string
	model           string
	parentName      string
	state           string
	activity        string
	task            string
	summary         string
	startedMillis   int64
	updatedMillis   int64
	summaryAtMillis int64
	retired         bool
	// it was stopped, and starts no turn before its next prompt
	stopped bool
	// every text of it is of a writer this device trusts
	trusted bool
	// it works on the device whose core answers, so its person can end it there
	here bool
	// a connected harness started it here, or the agent that leads it, so it works in that one's session
	subagent bool
}

// Whether it counts as active: not retired, with a state that is not old.
func (self *sidecarFeedAgent) active() bool {
	if self.retired {
		return false
	}
	switch self.state {
	case SidecarAgentStateWorking, SidecarAgentStateWaiting, SidecarAgentStateIdle, SidecarAgentStateBlocked:
		return true
	}
	return false
}

// The member's agents as one read says.
type sidecarFeedAgents struct {
	agents []sidecarFeedAgent
	// the person's own name among them
	personName string
	// those the read counts and does not name
	unlistedCount int

	// where each name is in agents, made at the first look: for one goroutine alone
	places map[string]int
}

// The agent of a name, nil for none.
func (self *sidecarFeedAgents) agent(name string) *sidecarFeedAgent {
	if self == nil {
		return nil
	}
	if self.places == nil {
		self.places = make(map[string]int, len(self.agents))
		for i := range self.agents {
			self.places[self.agents[i].name] = i
		}
	}
	i, ok := self.places[name]
	if !ok {
		return nil
	}
	return &self.agents[i]
}

// Where an agent stands in the strip: those that wait for someone, those at work, and the rest. It does not move as it
// writes the same state again.
func sidecarFeedRank(state string, retired bool) int {
	if retired {
		return 6
	}
	switch state {
	case SidecarAgentStateBlocked:
		return 0
	case SidecarAgentStateWaiting:
		return 1
	case SidecarAgentStateWorking:
		return 2
	case SidecarAgentStateIdle:
		return 3
	case SidecarAgentStateUnknown:
		return 4
	}
	return 5
}

// The agents of the strip, the last one shown first: the active ones, and with all the others and the retired ones too.
func sidecarFeedStrip(agents []sidecarFeedAgent, retired []sidecarFeedAgent, all bool) []sidecarFeedAgent {
	strip := []sidecarFeedAgent{}
	names := map[string]bool{}
	for _, agent := range agents {
		names[agent.name] = true
		if all || agent.active() {
			strip = append(strip, agent)
		}
	}
	if all {
		for _, agent := range retired {
			if !names[agent.name] {
				names[agent.name] = true
				strip = append(strip, agent)
			}
		}
	}
	slices.SortFunc(strip, compareSidecarFeedAgents)
	return strip
}

func compareSidecarFeedAgents(a sidecarFeedAgent, b sidecarFeedAgent) int {
	return cmp.Or(
		cmp.Compare(sidecarFeedRank(b.state, b.retired), sidecarFeedRank(a.state, a.retired)),
		cmp.Compare(b.name, a.name),
	)
}

// One message, as this device verified it.
type sidecarFeedMessage struct {
	threadId string
	id       string
	sequence int64
	kind     string
	// the agent that wrote it, "" for the person
	fromName string
	person   bool
	trust    string
	// its sender is who it says
	verified bool
	// this device couldn't read yet what verifies its sender, so it is read again once the agents changed
	senderUnread bool
	// "" for every agent
	toName  string
	subject string
	// "" when it is withheld
	body          string
	withheld      bool
	createdMillis int64
}

func compareSidecarFeedMessages(a sidecarFeedMessage, b sidecarFeedMessage) int {
	return cmp.Or(cmp.Compare(a.sequence, b.sequence), cmp.Compare(a.createdMillis, b.createdMillis), cmp.Compare(a.id, b.id))
}

// A thread. Its messages are in order: the first one, and the newest of the rest.
type sidecarFeedThread struct {
	id       string
	closed   bool
	messages []sidecarFeedMessage
	// of a read: the messages that aren't of the sender they name
	refusedIds []string
	// how many after the first one were let go of
	droppedCount int
}

// Whether message was new to the thread, which holds messageCount at the most.
func (self *sidecarFeedThread) add(message sidecarFeedMessage, messageCount int) bool {
	if i := slices.IndexFunc(self.messages, func(held sidecarFeedMessage) bool { return held.id == message.id }); 0 <= i && self.messages[i].senderUnread && !message.senderUnread {
		// its sender is known now
		self.messages[i] = message
		return true
	}
	i, held := slices.BinarySearchFunc(self.messages, message, compareSidecarFeedMessages)
	if held || slices.ContainsFunc(self.messages, func(held sidecarFeedMessage) bool { return held.id == message.id }) {
		return false
	}
	if 0 < self.droppedCount && i == 1 {
		// one that was let go of is read again
		return false
	}
	self.messages = slices.Insert(self.messages, i, message)
	self.closed = self.closed || message.kind == sidecarFeedMessageClose
	if messageCount < len(self.messages) {
		self.messages = slices.Delete(self.messages, 1, 2)
		self.droppedCount += 1
	}
	return true
}

// Takes the message of id away, once what verifies its sender was read and says that it isn't theirs.
func (self *sidecarFeedThread) refuse(id string) {
	self.messages = slices.DeleteFunc(self.messages, func(held sidecarFeedMessage) bool { return held.id == id && held.senderUnread })
}

// Whether a message waits for what verifies its sender.
func (self *sidecarFeedThread) unread() bool {
	return slices.ContainsFunc(self.messages, func(held sidecarFeedMessage) bool { return held.senderUnread })
}

func (self *sidecarFeedThread) atMillis() int64 {
	atMillis := int64(0)
	for i := range self.messages {
		atMillis = max(atMillis, self.messages[i].createdMillis)
	}
	return atMillis
}

// One item of the feed. It is never written once made.
type sidecarFeedItem struct {
	key      string
	atMillis int64
	kind     string
	// whose it is, and where that runs
	agentName string
	hostName  string
	state     string
	// the activity, the summary, the task, or the first message's words
	text string
	// a launch's
	parentName string
	// a thread's
	person   bool
	trust    string
	verified bool
	toNames  []string
	withheld bool
	closed   bool
	// the threads it is, more than one for a message to several agents
	threadIds []string
	// the newest replies, and how many there are
	replies      []sidecarFeedMessage
	repliesCount int
}

// The older one is less, as a list wants it.
func compareSidecarFeedItems(a *sidecarFeedItem, b *sidecarFeedItem) int {
	return cmp.Or(cmp.Compare(a.atMillis, b.atMillis), cmp.Compare(a.key, b.key))
}

// What a read says of an agent, as the feed's items: its state and activity, its summary, and its launch where another
// agent started it. An offline agent's state says how old it is, not what the agent does, so it is no item.
func sidecarFeedHeard(agent *sidecarFeedAgent, personName string) []*sidecarFeedItem {
	items := []*sidecarFeedItem{}
	if 0 < agent.updatedMillis && agent.active() {
		items = append(items, &sidecarFeedItem{
			key:       "status:" + agent.name + ":" + strconv.FormatInt(agent.updatedMillis, 10),
			atMillis:  agent.updatedMillis,
			kind:      SidecarFeedKindStatus,
			agentName: agent.name,
			hostName:  agent.hostName,
			state:     agent.state,
			text:      agent.activity,
			verified:  agent.trusted,
		})
	}
	if agent.summary != "" && 0 < agent.summaryAtMillis {
		items = append(items, &sidecarFeedItem{
			key:       "summary:" + agent.name + ":" + sidecarFeedHash(agent.summary),
			atMillis:  agent.summaryAtMillis,
			kind:      SidecarFeedKindSummary,
			agentName: agent.name,
			hostName:  agent.hostName,
			text:      agent.summary,
			verified:  agent.trusted,
		})
	}
	if agent.parentName != "" && agent.parentName != personName && 0 < agent.startedMillis {
		items = append(items, &sidecarFeedItem{
			key:        "launch:" + agent.name,
			atMillis:   agent.startedMillis,
			kind:       SidecarFeedKindLaunch,
			agentName:  agent.name,
			hostName:   agent.hostName,
			parentName: agent.parentName,
			text:       agent.task,
			verified:   agent.trusted,
		})
	}
	return items
}

// A text as a short key.
func sidecarFeedHash(text string) string {
	hash := fnv.New64a()
	hash.Write([]byte(text))
	return strconv.FormatUint(hash.Sum64(), 16)
}

// The rows a request asks for, of count in order, the older one first: from first up to end. index is where the row it
// reads from is or would be, and held whether it is there.
func sidecarFeedSpan[R any](count int, index int, held bool, request *sidecarPageRequest[R]) (first int, end int, more bool) {
	older, newer := count, 0
	if request.from != nil {
		older, newer = index, index
		if held && request.inclusive {
			older = index + 1
		} else if held {
			newer = index + 1
		}
	}
	if request.older {
		first = max(0, older-request.rowCount)
		return first, older, 0 < first
	}
	end = min(count, newer+request.rowCount)
	return newer, end, end < count
}

// Text no longer than byteCount, whole characters, and whether some of it was left out.
func sidecarFeedCut(text string, byteCount int) (string, bool) {
	if len(text) <= byteCount {
		return text, false
	}
	end := byteCount
	for 0 < end && !utf8.RuneStart(text[end]) {
		end -= 1
	}
	return text[:end], true
}

// The threads as items. The person's message to several agents is a thread with each, and one item: the first messages
// with the same words, each to another agent, no further apart than togetherMillis.
func sidecarFeedThreads(threads map[string]*sidecarFeedThread, settings *sidecarAgentsFeedSettings) []*sidecarFeedItem {
	opened := make([]*sidecarFeedThread, 0, len(threads))
	for _, thread := range threads {
		if 0 < len(thread.messages) {
			opened = append(opened, thread)
		}
	}
	slices.SortFunc(opened, func(a *sidecarFeedThread, b *sidecarFeedThread) int {
		return cmp.Or(cmp.Compare(a.messages[0].createdMillis, b.messages[0].createdMillis), cmp.Compare(a.id, b.id))
	})
	type words struct {
		subject string
		body    string
	}
	groups := [][]*sidecarFeedThread{}
	// the newest group of the person's threads with the same words
	together := map[words]int{}
	for _, thread := range opened {
		first := &thread.messages[0]
		if !first.person || first.toName == "" || first.withheld {
			groups = append(groups, []*sidecarFeedThread{thread})
			continue
		}
		said := words{subject: first.subject, body: first.body}
		if i, ok := together[said]; ok {
			isNear := first.createdMillis-groups[i][0].messages[0].createdMillis <= settings.TogetherInterval.Milliseconds()
			isNamed := slices.ContainsFunc(groups[i], func(held *sidecarFeedThread) bool { return held.messages[0].toName == first.toName })
			if isNear && !isNamed {
				groups[i] = append(groups[i], thread)
				continue
			}
		}
		together[said] = len(groups)
		groups = append(groups, []*sidecarFeedThread{thread})
	}
	items := make([]*sidecarFeedItem, 0, len(groups))
	for _, group := range groups {
		items = append(items, sidecarFeedThreadItem(group, settings.ReplyCount))
	}
	return items
}

func sidecarFeedThreadItem(group []*sidecarFeedThread, replyCount int) *sidecarFeedItem {
	first := &group[0].messages[0]
	item := &sidecarFeedItem{
		key:       "thread:" + group[0].id,
		kind:      SidecarFeedKindThread,
		agentName: first.fromName,
		text:      first.body,
		person:    first.person,
		trust:     first.trust,
		verified:  first.verified,
		withheld:  first.withheld,
		closed:    true,
	}
	for _, thread := range group {
		item.atMillis = max(item.atMillis, thread.atMillis())
		item.repliesCount += thread.droppedCount
		item.threadIds = append(item.threadIds, thread.id)
		item.closed = item.closed && thread.closed
		if toName := thread.messages[0].toName; toName != "" {
			item.toNames = append(item.toNames, toName)
		}
		for _, message := range thread.messages[1:] {
			if message.kind != sidecarFeedMessageClose {
				item.replies = append(item.replies, message)
			}
		}
	}
	if 1 < len(group) {
		slices.SortStableFunc(item.replies, func(a sidecarFeedMessage, b sidecarFeedMessage) int {
			return cmp.Compare(a.createdMillis, b.createdMillis)
		})
	}
	item.repliesCount += len(item.replies)
	item.replies = item.replies[max(0, len(item.replies)-replyCount):]
	return item
}

// Whether the item has words in it, folded to lower case.
func (self *sidecarFeedItem) matches(words string) bool {
	if words == "" {
		return true
	}
	has := func(text string) bool { return strings.Contains(strings.ToLower(text), words) }
	return has(self.agentName) || has(self.text) || slices.ContainsFunc(self.toNames, has) ||
		slices.ContainsFunc(self.replies, func(reply sidecarFeedMessage) bool { return has(reply.fromName) || has(reply.body) })
}

// The word a cursor is in, when it is a mention being typed.
type sidecarFeedMention struct {
	// where its @ is and where it ends, in bytes
	start int
	end   int
	// what of the name is typed before the cursor
	prefix string
}

func sidecarFeedNameByte(b byte) bool {
	return 'a' <= b && b <= 'z' || '0' <= b && b <= '9' || b == '-'
}

// Whether a mention may begin at i: at the start, or after a space.
func sidecarFeedMentionAt(text string, i int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:i])
	return i == 0 || unicode.IsSpace(before)
}

// The mention the cursor, in bytes, is in; nil for none.
func sidecarFeedMentionOf(text string, cursor int) *sidecarFeedMention {
	if cursor < 0 || len(text) < cursor {
		return nil
	}
	start := cursor
	for 0 < start && sidecarFeedNameByte(text[start-1]) {
		start -= 1
	}
	if start == 0 || text[start-1] != '@' || !sidecarFeedMentionAt(text, start-1) {
		return nil
	}
	end := cursor
	for end < len(text) && sidecarFeedNameByte(text[end]) {
		end += 1
	}
	return &sidecarFeedMention{start: start - 1, end: end, prefix: text[start:cursor]}
}

// The names the text mentions, each once and in order.
func sidecarFeedMentions(text string) []string {
	names := []string{}
	for i := 0; i < len(text); i += 1 {
		if text[i] != '@' || !sidecarFeedMentionAt(text, i) {
			continue
		}
		end := i + 1
		for end < len(text) && sidecarFeedNameByte(text[end]) {
			end += 1
		}
		// a name begins with a letter or a digit
		if name := text[i+1 : end]; name != "" && name[0] != '-' && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// Whom text goes to among agents: a SidecarFeedTo* value and the names it is about.
func sidecarFeedRecipientsOf(text string, agents *sidecarFeedAgents) (kind string, names []string) {
	names = sidecarFeedMentions(text)
	if len(names) == 0 || slices.Contains(names, sidecarFeedMentionAll) {
		return SidecarFeedToAll, nil
	}
	unknown := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return agents.agent(name) != nil })
	if 0 < len(unknown) {
		return SidecarFeedToUnknown, unknown
	}
	offline := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return agents.agent(name).state != SidecarAgentStateOffline
	})
	if 0 < len(offline) {
		return SidecarFeedToOffline, offline
	}
	return SidecarFeedToNamed, names
}

// The agents a mention may mean: those whose names begin with prefix before those whose host or task has it, the active
// ones first in each.
func sidecarFeedMentionMatches(agents *sidecarFeedAgents, prefix string) []sidecarFeedAgent {
	if agents == nil {
		return nil
	}
	type match struct {
		agent sidecarFeedAgent
		rank  int
	}
	matches := []match{}
	for _, agent := range agents.agents {
		rank := 0
		switch {
		case agent.retired:
			continue
		case strings.HasPrefix(agent.name, prefix):
		case prefix != "" && (strings.Contains(agent.name, prefix) || strings.Contains(strings.ToLower(agent.hostName), prefix) ||
			strings.Contains(strings.ToLower(agent.task), prefix)):
			rank = 2
		default:
			continue
		}
		if !agent.active() {
			rank += 1
		}
		matches = append(matches, match{agent: agent, rank: rank})
	}
	slices.SortFunc(matches, func(a match, b match) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.agent.name, b.agent.name))
	})
	found := make([]sidecarFeedAgent, 0, len(matches))
	for _, match := range matches {
		found = append(found, match.agent)
	}
	return found
}
