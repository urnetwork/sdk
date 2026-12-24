//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_graph.go -- a program's agents drawn (DESIGN-UI T14): a box for
// each agent, and a line for each launch or message between two. Every app draws
// the boxes and the lines where they are here, so a program looks the same on each.
//
//   - Places are in cells. An app says how many fit side by side, and how wide and
//     high its cell is: a cell's box holds the text at the person's own size.
//   - An agent is under the one that launched it, else the one that first sends it
//     messages. The first row is the program's first agent, and those nothing leads
//     to. A row that is full goes on below.
//   - A small program is drawn whole. Of a bigger one the agents at work and the way
//     to them come first, then the rest from the top, and each agent holds those
//     that are not drawn in one box under it, which opens a part at a time.
//   - A line runs only between rows and beside them, so it crosses no box. Those of
//     one agent and kind share their way, and no two others do.

import (
	"cmp"
	"slices"
)

// A box: one agent, or those that are folded under one. Immutable.
type SidecarProgramGraphBox struct {
	// the agent's name, untrusted, as in the page's Nodes. For folded agents the one
	// they are under, "" for the first row's
	Name string `json:"name"`
	// the agents folded here and how many of them run, 0 for an agent's own box
	FoldedCount        int `json:"folded_count"`
	FoldedRunningCount int `json:"folded_running_count"`
	// its corner nearest the start and the top, in cells
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type SidecarProgramGraphBoxList struct {
	exportedList[*SidecarProgramGraphBox]
}

func NewSidecarProgramGraphBoxList() *SidecarProgramGraphBoxList {
	return &SidecarProgramGraphBoxList{
		exportedList: *newExportedList[*SidecarProgramGraphBox](),
	}
}

// A place, in cells from the start and the top. Immutable.
type SidecarProgramGraphPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type SidecarProgramGraphPointList struct {
	exportedList[*SidecarProgramGraphPoint]
}

func NewSidecarProgramGraphPointList() *SidecarProgramGraphPointList {
	return &SidecarProgramGraphPointList{
		exportedList: *newExportedList[*SidecarProgramGraphPoint](),
	}
}

// A line from one box to another, its arrow at the end. Immutable.
type SidecarProgramGraphLine struct {
	// launches, else messages
	Launches bool `json:"launches"`
	// its corners, each straight above, below or beside the one before
	Points *SidecarProgramGraphPointList `json:"points"`
}

type SidecarProgramGraphLineList struct {
	exportedList[*SidecarProgramGraphLine]
}

func NewSidecarProgramGraphLineList() *SidecarProgramGraphLineList {
	return &SidecarProgramGraphLineList{
		exportedList: *newExportedList[*SidecarProgramGraphLine](),
	}
}

// The whole of it. Immutable.
type SidecarProgramGraph struct {
	// goes up as it is laid out again: an app that has read this one keeps it
	Version int64 `json:"version"`
	// its size, and a box's, in cells
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
	BoxWidth  float64 `json:"box_width"`
	BoxHeight float64 `json:"box_height"`
	// in the order they are read: an agent, then what is under it
	Boxes *SidecarProgramGraphBoxList  `json:"boxes"`
	Lines *SidecarProgramGraphLineList `json:"lines"`
}

// The tunables of the drawing.
type sidecarProgramGraphSettings struct {
	// The agents drawn before any fold, and those that an open fold adds: a small
	// program whole (SidecarSizeSmall).
	BoxCount int
	// The most cells side by side: a wider row leads the eye away from its lines.
	ColumnMaxCount int
	// A box's part of its cell. What is left between rows holds the lines.
	BoxWidth  float64
	BoxHeight float64
	// The room beside the rows for each line that passes some of them, and the most
	// for them all.
	SideWidth    float64
	SideMaxWidth float64
	// How far from the middle of a box its messages leave, and on the other side
	// arrive, so that they are not on the line of a launch.
	MessageOffset float64
}

func defaultSidecarProgramGraphSettings() *sidecarProgramGraphSettings {
	return &sidecarProgramGraphSettings{
		BoxCount:       sidecarSizeSmallCount,
		ColumnMaxCount: 6,
		BoxWidth:       0.9,
		BoxHeight:      0.6,
		SideWidth:      0.06,
		SideMaxWidth:   0.3,
		MessageOffset:  0.12,
	}
}

// Lays a page's agents out. Places in nodes stand for them; -1 is no agent, which
// the first row is under.
type sidecarProgramGraphLayout struct {
	settings    *sidecarProgramGraphSettings
	columnCount int
	nodes       []*SidecarProgramNode
	edges       []sidecarProgramGraphEdge

	// every agent, each after the one it is under
	order    []int
	parents  []int
	children map[int][]int
	// it runs, or one below it does
	active []bool
	drawn  []bool

	boxes []*sidecarProgramGraphBox
	// the boxes that agents drawn have, and those of the agents folded under one
	boxOf  map[int]*sidecarProgramGraphBox
	foldOf map[int]*sidecarProgramGraphBox
	rows   int
}

type sidecarProgramGraphEdge struct {
	from     int
	to       int
	launches bool
}

type sidecarProgramGraphBox struct {
	*SidecarProgramGraphBox
	index  int
	depth  int
	row    int
	middle float64
}

// The lines of one box and kind, which share their way.
type sidecarProgramGraphWay struct {
	from     *sidecarProgramGraphBox
	launches bool
}

type sidecarProgramGraphRoute struct {
	sidecarProgramGraphWay
	to *sidecarProgramGraphBox
	// the space below a row that it leaves by, and the one that it arrives by
	leaves  int
	arrives int
}

// The agents of a page as columnCount cells side by side show them. opened is how
// many more of the agents under one, "" for the first row, the person asked for.
func newSidecarProgramGraph(page *SidecarProgramPage, columnCount int, opened map[string]int, settings *sidecarProgramGraphSettings) *SidecarProgramGraph {
	if page == nil || page.Nodes.Len() == 0 || columnCount < 1 {
		return nil
	}
	self := &sidecarProgramGraphLayout{
		settings: settings, columnCount: min(columnCount, settings.ColumnMaxCount), nodes: page.Nodes.getAll(),
		children: map[int][]int{}, boxOf: map[int]*sidecarProgramGraphBox{}, foldOf: map[int]*sidecarProgramGraphBox{},
	}
	places := map[string]int{}
	for i, node := range self.nodes {
		places[node.Name] = i
	}
	seen := map[sidecarProgramGraphEdge]bool{}
	for _, one := range page.Edges.getAll() {
		edge := sidecarProgramGraphEdge{from: places[one.From], to: places[one.To], launches: one.Launches}
		if edge.from != edge.to && !seen[edge] {
			seen[edge] = true
			self.edges = append(self.edges, edge)
		}
	}
	first, ok := places[page.entry]
	if !ok {
		first = 0
	}
	self.setParents(first)
	self.setDrawn(opened)
	self.setBoxes()
	return self.graph()
}

// Puts each agent under the one that leads to it.
func (self *sidecarProgramGraphLayout) setParents(first int) {
	self.parents = make([]int, len(self.nodes))
	for i := range self.parents {
		self.parents[i] = -1
	}
	launches := make([][]int, len(self.nodes))
	messages := make([][]int, len(self.nodes))
	for _, edge := range self.edges {
		if edge.launches {
			launches[edge.from] = append(launches[edge.from], edge.to)
		} else {
			messages[edge.from] = append(messages[edge.from], edge.to)
		}
	}
	reached := make([]bool, len(self.nodes))
	reach := func(i int, parent int) {
		reached[i] = true
		self.parents[i] = parent
		self.order = append(self.order, i)
	}
	launched, messaged := 0, 0
	from := func(first int) {
		reach(first, -1)
		for launched < len(self.order) || messaged < len(self.order) {
			// every launch before the first message
			if launched < len(self.order) {
				i := self.order[launched]
				launched += 1
				for _, to := range launches[i] {
					if !reached[to] {
						reach(to, i)
					}
				}
				continue
			}
			i := self.order[messaged]
			more := false
			for _, to := range messages[i] {
				if !reached[to] {
					reach(to, i)
					more = true
					break
				}
			}
			if !more {
				messaged += 1
			}
		}
	}
	from(first)
	// one that launches others is above them, though it is later in the program
	isLed := make([]bool, len(self.nodes))
	for _, edge := range self.edges {
		isLed[edge.to] = true
	}
	for _, led := range []bool{false, true} {
		for i := range self.nodes {
			if !reached[i] && isLed[i] == led {
				from(i)
			}
		}
	}
	for _, i := range self.order {
		self.children[self.parents[i]] = append(self.children[self.parents[i]], i)
	}
	self.active = make([]bool, len(self.nodes))
	for _, i := range slices.Backward(self.order) {
		if self.nodes[i].Running {
			self.active[i] = true
		}
		if parent := self.parents[i]; self.active[i] && 0 <= parent {
			self.active[parent] = true
		}
	}
}

// Chooses the agents that are drawn.
func (self *sidecarProgramGraphLayout) setDrawn(opened map[string]int) {
	self.drawn = make([]bool, len(self.nodes))
	count := 0
	for _, active := range []bool{true, false} {
		for _, i := range self.order {
			if parent := self.parents[i]; count < self.settings.BoxCount && !self.drawn[i] && (self.active[i] || !active) &&
				(parent < 0 || self.drawn[parent]) {
				self.drawn[i] = true
				count += 1
			}
		}
	}
	// what the person opened, each fold after the one it is in
	open := func(under int, name string) {
		more := opened[name]
		for _, active := range []bool{true, false} {
			for _, i := range self.children[under] {
				if 0 < more && !self.drawn[i] && self.active[i] == active {
					self.drawn[i] = true
					more -= 1
				}
			}
		}
	}
	if 0 < len(opened) {
		open(-1, "")
		for _, i := range self.order {
			if self.drawn[i] {
				open(i, self.nodes[i].Name)
			}
		}
	}
}

// How many agents under one are not drawn, how many of them run, and the first.
func (self *sidecarProgramGraphLayout) folded(under int) (count int, runningCount int, first int) {
	first = -1
	todo := []int{}
	for _, i := range self.children[under] {
		if !self.drawn[i] {
			todo = append(todo, i)
		}
	}
	for 0 < len(todo) {
		i := todo[0]
		todo = append(todo[1:], self.children[i]...)
		count += 1
		if self.nodes[i].Running {
			runningCount += 1
		}
		if first < 0 {
			first = i
		}
	}
	return
}

// Gives each agent that is drawn its box, and each fold its own, row by row.
func (self *sidecarProgramGraphLayout) setBoxes() {
	add := func(box *SidecarProgramGraphBox, index int, depth int) *sidecarProgramGraphBox {
		laid := &sidecarProgramGraphBox{SidecarProgramGraphBox: box, index: index, depth: depth}
		self.boxes = append(self.boxes, laid)
		return laid
	}
	var under func(parent int, depth int)
	under = func(parent int, depth int) {
		count, runningCount, first := self.folded(parent)
		if count == 1 {
			// a box that says "1 more" has room for the agent itself
			self.drawn[first] = true
			count = 0
		}
		for _, i := range self.children[parent] {
			if self.drawn[i] {
				self.boxOf[i] = add(&SidecarProgramGraphBox{Name: self.nodes[i].Name}, i, depth)
				under(i, depth+1)
			}
		}
		if 0 < count {
			fold := &SidecarProgramGraphBox{FoldedCount: count, FoldedRunningCount: runningCount}
			if 0 <= parent {
				fold.Name = self.nodes[parent].Name
			}
			self.foldOf[parent] = add(fold, -1, depth)
		}
	}
	under(-1, 0)

	byDepth := slices.Clone(self.boxes)
	slices.SortStableFunc(byDepth, func(a *sidecarProgramGraphBox, b *sidecarProgramGraphBox) int { return cmp.Compare(a.depth, b.depth) })
	for 0 < len(byDepth) {
		count := 1
		for count < len(byDepth) && count < self.columnCount && byDepth[count].depth == byDepth[0].depth {
			count += 1
		}
		// each row stands in the middle
		start := float64(self.columnCount-count) / 2
		for i, box := range byDepth[:count] {
			box.row = self.rows
			box.middle = start + float64(i) + 0.5
			box.X = box.middle - self.settings.BoxWidth/2
			box.Y = float64(box.row)
		}
		byDepth = byDepth[count:]
		self.rows += 1
	}
}

// The box of an agent, or of the fold it is in.
func (self *sidecarProgramGraphLayout) boxAt(i int) *sidecarProgramGraphBox {
	for 0 <= i {
		if box := self.boxOf[i]; box != nil {
			return box
		}
		parent := self.parents[i]
		if parent < 0 || self.boxOf[parent] != nil {
			return self.foldOf[parent]
		}
		i = parent
	}
	return nil
}

func (self *sidecarProgramGraphLayout) routes() []*sidecarProgramGraphRoute {
	type pair struct {
		sidecarProgramGraphWay
		to *sidecarProgramGraphBox
	}
	seen := map[pair]bool{}
	routes := []*sidecarProgramGraphRoute{}
	// the launches first: they are the shape of it
	for _, launches := range []bool{true, false} {
		for _, edge := range self.edges {
			way := sidecarProgramGraphWay{from: self.boxAt(edge.from), launches: edge.launches}
			to := self.boxAt(edge.to)
			if edge.launches != launches || way.from == nil || to == nil || way.from == to || seen[pair{way, to}] {
				continue
			}
			seen[pair{way, to}] = true
			route := &sidecarProgramGraphRoute{sidecarProgramGraphWay: way, to: to}
			switch {
			case way.from.row < to.row:
				route.leaves, route.arrives = way.from.row, to.row-1
			case to.row < way.from.row:
				route.leaves, route.arrives = way.from.row-1, to.row
			default:
				route.leaves, route.arrives = to.row, to.row
			}
			routes = append(routes, route)
		}
	}
	return routes
}

func (self *sidecarProgramGraphLayout) graph() *SidecarProgramGraph {
	settings := self.settings
	routes := self.routes()
	// the ways through each space below a row, and those beside the rows
	between := make([][]sidecarProgramGraphWay, self.rows)
	beside := []sidecarProgramGraphWay{}
	hold := func(ways *[]sidecarProgramGraphWay, way sidecarProgramGraphWay) {
		if !slices.Contains(*ways, way) {
			*ways = append(*ways, way)
		}
	}
	for _, route := range routes {
		hold(&between[route.leaves], route.sidecarProgramGraphWay)
		if route.leaves != route.arrives {
			hold(&between[route.arrives], route.sidecarProgramGraphWay)
			hold(&beside, route.sidecarProgramGraphWay)
		}
	}
	sideWidth := min(settings.SideWidth*float64(len(beside)), settings.SideMaxWidth)
	graph := &SidecarProgramGraph{
		Width: float64(self.columnCount) + sideWidth, Height: float64(self.rows-1) + settings.BoxHeight,
		BoxWidth: settings.BoxWidth, BoxHeight: settings.BoxHeight,
		Boxes: NewSidecarProgramGraphBoxList(), Lines: NewSidecarProgramGraphLineList(),
	}
	if 0 < len(between[self.rows-1]) {
		graph.Height = float64(self.rows)
	}
	for _, box := range self.boxes {
		graph.Boxes.Add(box.SidecarProgramGraphBox)
	}
	at := func(space int, way sidecarProgramGraphWay) float64 {
		part := float64(slices.Index(between[space], way)+1) / float64(len(between[space])+1)
		return float64(space) + settings.BoxHeight + (1-settings.BoxHeight)*part
	}
	for _, route := range routes {
		way := route.sidecarProgramGraphWay
		start, end := route.from.middle, route.to.middle
		if !route.launches {
			start += settings.MessageOffset
			end -= settings.MessageOffset
		}
		// it leaves and arrives on the side of the box that its space is on
		edgeAt := func(box *sidecarProgramGraphBox, space int) float64 {
			if space < box.row {
				return box.Y
			}
			return box.Y + settings.BoxHeight
		}
		leaves := at(route.leaves, way)
		points := []SidecarProgramGraphPoint{{X: start, Y: edgeAt(route.from, route.leaves)}, {X: start, Y: leaves}}
		if route.leaves != route.arrives {
			side := float64(self.columnCount) + sideWidth*float64(slices.Index(beside, way)+1)/float64(len(beside)+1)
			arrives := at(route.arrives, way)
			points = append(points, SidecarProgramGraphPoint{X: side, Y: leaves}, SidecarProgramGraphPoint{X: side, Y: arrives})
			leaves = arrives
		}
		points = append(points, SidecarProgramGraphPoint{X: end, Y: leaves}, SidecarProgramGraphPoint{X: end, Y: edgeAt(route.to, route.arrives)})
		line := &SidecarProgramGraphLine{Launches: route.launches, Points: NewSidecarProgramGraphPointList()}
		for i, point := range points {
			// a corner that turns nowhere is none
			if 0 < i && i < len(points)-1 && points[i-1].X == point.X && point.X == points[i+1].X {
				continue
			}
			line.Points.Add(&point)
		}
		graph.Lines.Add(line)
	}
	return graph
}
