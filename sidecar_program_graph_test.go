//go:build !ios_extension && !js

package sdk

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/urnetwork/connect"
)

// A page of agents, each edge "from>to" for a launch and "from-to" for a message.
func testProgramGraphPage(entry string, names []string, running []string, edges ...string) *SidecarProgramPage {
	page := &SidecarProgramPage{entry: entry, Nodes: NewSidecarProgramNodeList(), Edges: NewSidecarProgramEdgeList()}
	runs := map[string]bool{}
	for _, name := range running {
		runs[name] = true
	}
	for _, name := range names {
		page.Nodes.Add(&SidecarProgramNode{Name: name, Running: runs[name]})
	}
	for _, edge := range edges {
		for i, c := range edge {
			if c == '>' || c == '-' {
				page.Edges.Add(&SidecarProgramEdge{From: edge[:i], To: edge[i+1:], Launches: c == '>'})
			}
		}
	}
	return page
}

// The boxes as "name x y", a fold as "name+count/running x y"; then the lines, each
// with its corners.
func testProgramGraphWords(graph *SidecarProgramGraph) (boxes []string, lines []string) {
	for _, box := range graph.Boxes.getAll() {
		name := box.Name
		if 0 < box.FoldedCount {
			name += fmt.Sprintf("+%d/%d", box.FoldedCount, box.FoldedRunningCount)
		}
		boxes = append(boxes, fmt.Sprintf("%s %.2f %.2f", name, box.X, box.Y))
	}
	for _, line := range graph.Lines.getAll() {
		words := "messages"
		if line.Launches {
			words = "launches"
		}
		for _, point := range line.Points.getAll() {
			words += fmt.Sprintf(" %.2f,%.2f", point.X, point.Y)
		}
		lines = append(lines, words)
	}
	return
}

// DESIGN-UI's own three agents (ui-app.html#programs-graph): the editor above the two
// it launches, and the message that one sends back.
func TestProgramGraphDrawsWhoLaunchesWhom(t *testing.T) {
	page := testProgramGraphPage("brief", []string{"brief", "scan", "format"}, []string{"brief"}, "brief>scan", "brief>format", "scan-brief")
	graph := newSidecarProgramGraph(page, 2, nil, defaultSidecarProgramGraphSettings())
	boxes, lines := testProgramGraphWords(graph)
	connect.AssertEqual(t, []string{"brief 0.55 0.00", "scan 0.05 1.00", "format 1.05 1.00"}, boxes)
	connect.AssertEqual(t, []string{
		"launches 1.00,0.60 1.00,0.73 0.50,0.73 0.50,1.00",
		"launches 1.00,0.60 1.00,0.73 1.50,0.73 1.50,1.00",
		"messages 0.62,1.00 0.62,0.87 0.88,0.87 0.88,0.60",
	}, lines)
	connect.AssertEqual(t, []float64{2, 1.6, 0.9, 0.6}, []float64{graph.Width, graph.Height, graph.BoxWidth, graph.BoxHeight})

	// one cell wide: the second goes on below, and its line passes the first beside
	// the rows
	graph = newSidecarProgramGraph(page, 1, nil, defaultSidecarProgramGraphSettings())
	boxes, lines = testProgramGraphWords(graph)
	connect.AssertEqual(t, []string{"brief 0.05 0.00", "scan 0.05 1.00", "format 0.05 2.00"}, boxes)
	connect.AssertEqual(t, "launches 0.50,0.60 0.50,0.73 1.03,0.73 1.03,1.80 0.50,1.80 0.50,2.00", lines[1])
	connect.AssertEqual(t, 1.06, graph.Width)

	if newSidecarProgramGraph(page, 0, nil, defaultSidecarProgramGraphSettings()) != nil {
		t.Fatal("a drawing with no room")
	}
	if newSidecarProgramGraph(testProgramGraphPage("", nil, nil), 2, nil, defaultSidecarProgramGraphSettings()) != nil {
		t.Fatal("a drawing of no agents")
	}
}

// An agent that is only sent messages is under the one that sends them, and one that
// nothing leads to is beside the first. A launch decides before a message.
func TestProgramGraphHoldsEveryAgentOnce(t *testing.T) {
	page := testProgramGraphPage("a", []string{"lone", "a", "b", "c", "d"}, nil, "a-c", "a>b", "b>c", "c-d", "d-a")
	boxes, lines := testProgramGraphWords(newSidecarProgramGraph(page, 2, nil, defaultSidecarProgramGraphSettings()))
	connect.AssertEqual(t, []string{"a 0.05 0.00", "b 0.55 1.00", "c 0.55 2.00", "d 0.55 3.00", "lone 1.05 0.00"}, boxes)
	connect.AssertEqual(t, 5, len(lines))

	// two that launch each other, and no agent known as the first
	page = testProgramGraphPage("gone", []string{"x", "y"}, nil, "y>x", "x>y")
	boxes, _ = testProgramGraphWords(newSidecarProgramGraph(page, 2, nil, defaultSidecarProgramGraphSettings()))
	connect.AssertEqual(t, []string{"x 0.55 0.00", "y 0.55 1.00"}, boxes)
}

// A bigger program shows the agents at work and the way to them, and holds the rest
// in a box under the one that launched them, which opens a part at a time.
func TestProgramGraphFoldsABigProgram(t *testing.T) {
	names := []string{"lead"}
	edges := []string{}
	for i := range 20 {
		name := fmt.Sprintf("w%d", i)
		names = append(names, name)
		edges = append(edges, "lead>"+name)
		for j := range 2 {
			below := fmt.Sprintf("%s.%d", name, j)
			names = append(names, below)
			edges = append(edges, name+">"+below)
		}
	}
	page := testProgramGraphPage("lead", names, []string{"w17.1", "lead"}, edges...)
	settings := defaultSidecarProgramGraphSettings()
	draw := func(opened map[string]int) (own map[string]bool, folds map[string]int, count int) {
		own, folds = map[string]bool{}, map[string]int{}
		for _, box := range newSidecarProgramGraph(page, 4, opened, settings).Boxes.getAll() {
			if 0 < box.FoldedCount {
				folds[box.Name] = box.FoldedCount
				count += box.FoldedCount
			} else {
				own[box.Name] = true
				count += 1
			}
		}
		return
	}
	own, folds, count := draw(nil)
	connect.AssertEqual(t, len(names), count)
	for _, name := range []string{"lead", "w17", "w17.1", "w17.0", "w0", "w8"} {
		if !own[name] {
			t.Fatalf("%s is not drawn", name)
		}
	}
	// 12, and the one that a fold alone would have held
	connect.AssertEqual(t, settings.BoxCount+1, len(own))
	// those of the ten left, with what is under them
	connect.AssertEqual(t, 30, folds["lead"])
	connect.AssertEqual(t, 2, folds["w0"])

	own, folds, count = draw(map[string]int{"lead": 6, "w0": 12})
	connect.AssertEqual(t, len(names), count)
	connect.AssertEqual(t, 12, folds["lead"])
	if !own["w0.0"] || !own["w0.1"] || folds["w0"] != 0 {
		t.Fatal("an opened fold still holds its agents")
	}
}

// Whatever the program: every agent is drawn or counted once, no box is on another or
// outside, no line crosses a box, and no two agents' lines are on one another.
func TestProgramGraphLinesAreApart(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	settings := defaultSidecarProgramGraphSettings()
	const near = 1e-9
	for round := range 400 {
		names := []string{}
		for i := range 1 + random.Intn(70) {
			names = append(names, fmt.Sprintf("n%d", i))
		}
		running, edges := []string{}, []string{}
		for i, name := range names {
			if random.Intn(6) == 0 {
				running = append(running, name)
			}
			for range random.Intn(3) {
				kind := []string{">", "-"}[random.Intn(2)]
				edges = append(edges, name+kind+names[random.Intn(len(names))])
			}
			if 0 < i && random.Intn(3) != 0 {
				edges = append(edges, names[random.Intn(i)]+">"+name)
			}
		}
		columnCount := 1 + random.Intn(settings.ColumnMaxCount)
		graph := newSidecarProgramGraph(testProgramGraphPage("n0", names, running, edges...), columnCount, map[string]int{"n0": random.Intn(20)}, settings)
		boxes := graph.Boxes.getAll()
		count := 0
		for i, box := range boxes {
			count += max(1, box.FoldedCount)
			if box.X < -near || graph.Width+near < box.X+graph.BoxWidth || box.Y < -near || graph.Height+near < box.Y+graph.BoxHeight {
				t.Fatalf("round %d: a box is outside: %+v", round, box)
			}
			for _, other := range boxes[:i] {
				if math.Abs(box.X-other.X) < graph.BoxWidth && math.Abs(box.Y-other.Y) < graph.BoxHeight {
					t.Fatalf("round %d: %+v is on %+v", round, box, other)
				}
			}
		}
		connect.AssertEqual(t, len(names), count)
		type stretch struct {
			way     string
			across  bool
			at      float64
			start   float64
			end     float64
			between bool
		}
		stretches := []stretch{}
		for _, line := range graph.Lines.getAll() {
			points := line.Points.getAll()
			way := ""
			for i, box := range boxes {
				if first := points[0]; box.X < first.X && first.X < box.X+graph.BoxWidth && (first.Y == box.Y || first.Y == box.Y+graph.BoxHeight) {
					way = fmt.Sprintf("%d %t", i, line.Launches)
				}
			}
			if way == "" {
				t.Fatalf("round %d: a line leaves no box", round)
			}
			for i, to := range points[1:] {
				from := points[i]
				if from.X != to.X && from.Y != to.Y {
					t.Fatalf("round %d: a line goes aslant", round)
				}
				one := stretch{way: way, across: from.Y == to.Y, at: from.X, start: min(from.Y, to.Y), end: max(from.Y, to.Y), between: true}
				if one.across {
					one.at, one.start, one.end = from.Y, min(from.X, to.X), max(from.X, to.X)
				} else if from.X < float64(columnCount) {
					one.between = false
				}
				stretches = append(stretches, one)
				for _, box := range boxes {
					left, right, top, bottom := box.X, box.X+graph.BoxWidth, box.Y, box.Y+graph.BoxHeight
					if left+near < max(from.X, to.X) && min(from.X, to.X) < right-near && top+near < max(from.Y, to.Y) && min(from.Y, to.Y) < bottom-near {
						t.Fatalf("round %d: a line crosses %+v", round, box)
					}
				}
			}
		}
		for i, one := range stretches {
			for _, other := range stretches[:i] {
				if one.between && other.between && one.way != other.way && one.across == other.across && math.Abs(one.at-other.at) < near &&
					one.start+near < other.end && other.start+near < one.end {
					t.Fatalf("round %d: %+v is on %+v", round, one, other)
				}
			}
		}
	}
}

// The page has the drawing for the app that has room for it. A status, many a second,
// lays nothing out again.
func TestProgramPageDrawsItsGraphOnRequest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		nodes, edges := source.pageNow["nodes"].([]any), source.pageNow["edges"].([]any)
		for i := range 30 {
			name := fmt.Sprintf("helper %d", i)
			nodes = append(nodes, map[string]any{"name": name})
			edges = append(edges, map[string]any{"from": "writer", "to": name, "kind": "launches"})
		}
		source.pageNow["nodes"], source.pageNow["edges"] = nodes, edges
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		if app.settle().Graph != nil {
			t.Fatal("a drawing that no app asked for")
		}
		app.vc.SetGraphColumns(3)
		graph := app.settle().Graph
		// 12, and the fold of the rest
		connect.AssertEqual(t, 13, graph.Boxes.Len())
		connect.AssertEqual(t, "writer", graph.Boxes.Get(0).Name)

		source.tell(testProgramRunStatus(5))
		snapshot := app.settle()
		connect.AssertEqual(t, int64(5), snapshot.Page.Row.Status.NeedsYou)
		if snapshot.Graph != graph {
			t.Fatal("a status laid the agents out again")
		}
		// a name that is no fold's opens nothing
		app.vc.OpenGraphFold("reader")
		if app.settle().Graph != graph {
			t.Fatal("no fold opened")
		}
		app.vc.OpenGraphFold("writer")
		opened := app.settle().Graph
		connect.AssertEqual(t, 25, opened.Boxes.Len())
		if opened.Version <= graph.Version {
			t.Fatal("another drawing has the version of the one before")
		}
		app.vc.SetGraphColumns(0)
		if app.settle().Graph != nil {
			t.Fatal("the drawing stays with no room for it")
		}
	})
}
