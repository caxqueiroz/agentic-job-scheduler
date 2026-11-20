package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// TaskState is where a task is in a run.
type TaskState int

// Task states.
const (
	StatePending TaskState = iota
	StateRunning
	StateSucceeded
	StateFailed
	StateSkipped
	StateCancelled
)

func (s TaskState) String() string {
	switch s {
	case StatePending:
		return "pending"
	case StateRunning:
		return "running"
	case StateSucceeded:
		return "succeeded"
	case StateFailed:
		return "failed"
	case StateSkipped:
		return "skipped"
	case StateCancelled:
		return "cancelled"
	}
	return fmt.Sprintf("TaskState(%d)", int(s))
}

// errBinding marks a task whose inputs cannot be resolved. It is never
// retried: running the task again cannot change its inputs.
var errBinding = errors.New("resolve task inputs")

// Graph is the deterministic state of a run's task graph. It does no I/O
// and holds no Temporal types, so it can be used directly in workflow code.
// Every list it returns is sorted by task id.
type Graph struct {
	tasks    map[string]*ajsv1.TaskSpec
	ids      []string
	incoming map[string][]*ajsv1.Edge
	outgoing map[string][]string
	state    map[string]TaskState
	outputs  map[string]map[string]any
}

// NewGraph builds the graph of spec. Edges implied by task-output bindings
// are added when the spec does not list them. Unknown task references and
// cycles are errors.
func NewGraph(spec *ajsv1.JobSpec) (*Graph, error) {
	g := &Graph{
		tasks:    make(map[string]*ajsv1.TaskSpec),
		incoming: make(map[string][]*ajsv1.Edge),
		outgoing: make(map[string][]string),
		state:    make(map[string]TaskState),
		outputs:  make(map[string]map[string]any),
	}
	for _, t := range spec.GetTasks() {
		if t.GetId() == "" {
			return nil, errors.New("job spec: a task has no id")
		}
		if _, dup := g.tasks[t.GetId()]; dup {
			return nil, fmt.Errorf("job spec: task %q is declared twice", t.GetId())
		}
		g.tasks[t.GetId()] = t
		g.ids = append(g.ids, t.GetId())
	}
	if len(g.ids) == 0 {
		return nil, errors.New("job spec: no tasks")
	}
	sort.Strings(g.ids)

	type pair struct{ from, to string }
	seen := make(map[pair]bool)
	addEdge := func(e *ajsv1.Edge) error {
		if _, ok := g.tasks[e.GetFrom()]; !ok {
			return fmt.Errorf("job spec: edge from unknown task %q", e.GetFrom())
		}
		if _, ok := g.tasks[e.GetTo()]; !ok {
			return fmt.Errorf("job spec: edge to unknown task %q", e.GetTo())
		}
		if e.GetFrom() == e.GetTo() {
			return fmt.Errorf("job spec: task %q depends on itself", e.GetFrom())
		}
		g.incoming[e.GetTo()] = append(g.incoming[e.GetTo()], e)
		p := pair{e.GetFrom(), e.GetTo()}
		if !seen[p] {
			g.outgoing[e.GetFrom()] = append(g.outgoing[e.GetFrom()], e.GetTo())
		}
		seen[p] = true
		return nil
	}
	for _, e := range spec.GetEdges() {
		if err := addEdge(e); err != nil {
			return nil, err
		}
	}
	for _, id := range g.ids {
		for _, src := range bindingSources(g.tasks[id]) {
			if seen[pair{src, id}] {
				continue
			}
			if err := addEdge(&ajsv1.Edge{From: src, To: id}); err != nil {
				return nil, err
			}
		}
	}
	for _, id := range g.ids {
		sort.Strings(g.outgoing[id])
	}
	if cycle := g.findCycle(); cycle != "" {
		return nil, fmt.Errorf("job spec: cycle through task %q", cycle)
	}
	return g, nil
}

// bindingSources lists the tasks whose outputs t reads, sorted.
func bindingSources(t *ajsv1.TaskSpec) []string {
	var out []string
	add := func(b *ajsv1.InputBinding) {
		if ref := b.GetTaskOutput(); ref != nil && !slices.Contains(out, ref.GetTask()) {
			out = append(out, ref.GetTask())
		}
	}
	for _, b := range t.GetInputs() {
		add(b)
	}
	if fo := t.GetFanOut(); fo != nil {
		add(fo.GetItems())
	}
	sort.Strings(out)
	return out
}

func (g *Graph) findCycle() string {
	indeg := make(map[string]int, len(g.ids))
	for _, id := range g.ids {
		for _, to := range g.outgoing[id] {
			indeg[to]++
		}
	}
	queue := []string{}
	for _, id := range g.ids {
		if indeg[id] == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited++
		for _, to := range g.outgoing[id] {
			indeg[to]--
			if indeg[to] == 0 {
				queue = append(queue, to)
			}
		}
	}
	if visited == len(g.ids) {
		return ""
	}
	for _, id := range g.ids {
		if indeg[id] > 0 {
			return id
		}
	}
	return ""
}

// Task returns the spec of task id.
func (g *Graph) Task(id string) *ajsv1.TaskSpec { return g.tasks[id] }

// IDs returns every task id.
func (g *Graph) IDs() []string { return slices.Clone(g.ids) }

// Upstream returns the tasks with an edge (declared or implied by a
// binding) into task id, sorted and without duplicates.
func (g *Graph) Upstream(id string) []string {
	var out []string
	for _, e := range g.incoming[id] {
		if !slices.Contains(out, e.GetFrom()) {
			out = append(out, e.GetFrom())
		}
	}
	sort.Strings(out)
	return out
}

// UpstreamAll returns Upstream for every task.
func (g *Graph) UpstreamAll() map[string][]string {
	out := make(map[string][]string, len(g.ids))
	for _, id := range g.ids {
		out[id] = g.Upstream(id)
	}
	return out
}

// Descendants returns id and every task reachable from it, sorted.
func (g *Graph) Descendants(id string) []string {
	seen := map[string]bool{id: true}
	stack := []string{id}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, to := range g.outgoing[cur] {
			if !seen[to] {
				seen[to] = true
				stack = append(stack, to)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// TopoOrder returns every task in dependency order: Kahn's algorithm, ties
// broken by task id, so the order is the same on every replay.
func (g *Graph) TopoOrder() []string {
	indeg := make(map[string]int, len(g.ids))
	for _, id := range g.ids {
		indeg[id] = len(g.Upstream(id))
	}
	var ready []string
	for _, id := range g.ids {
		if indeg[id] == 0 {
			ready = append(ready, id)
		}
	}
	out := make([]string, 0, len(g.ids))
	for len(ready) > 0 {
		sort.Strings(ready)
		id := ready[0]
		ready = ready[1:]
		out = append(out, id)
		for _, to := range g.outgoing[id] {
			indeg[to]--
			if indeg[to] == 0 {
				ready = append(ready, to)
			}
		}
	}
	return out
}

// Outputs returns the outputs recorded for succeeded task id (nil
// otherwise). The map is the graph's own: callers must not change it.
func (g *Graph) Outputs(id string) map[string]any { return g.outputs[id] }

// State returns the state of task id.
func (g *Graph) State(id string) TaskState { return g.state[id] }

// Ready returns the pending tasks whose incoming edges are all satisfied.
func (g *Graph) Ready() []string {
	var out []string
	for _, id := range g.ids {
		if g.state[id] != StatePending {
			continue
		}
		ready := true
		for _, e := range g.incoming[id] {
			if sat, _ := g.edge(e); !sat {
				ready = false
				break
			}
		}
		if ready {
			out = append(out, id)
		}
	}
	return out
}

// Pending returns the tasks that have not started.
func (g *Graph) Pending() []string {
	var out []string
	for _, id := range g.ids {
		if g.state[id] == StatePending {
			out = append(out, id)
		}
	}
	return out
}

// Start marks task id running.
func (g *Graph) Start(id string) { g.state[id] = StateRunning }

// Succeed records the outputs of task id and returns the tasks skipped
// because a condition on them is false.
func (g *Graph) Succeed(id string, outputs map[string]any) []string {
	g.state[id] = StateSucceeded
	g.outputs[id] = outputs
	return g.propagate(id)
}

// Fail marks task id failed and returns its skipped downstream tasks.
func (g *Graph) Fail(id string) []string {
	g.state[id] = StateFailed
	return g.propagate(id)
}

// Cancel marks task id cancelled.
func (g *Graph) Cancel(id string) { g.state[id] = StateCancelled }

// Skip marks pending task id skipped (on shutdown).
func (g *Graph) Skip(id string) { g.state[id] = StateSkipped }

// edge reports whether e is satisfied, or dead (it can never be satisfied).
func (g *Graph) edge(e *ajsv1.Edge) (satisfied, dead bool) {
	switch g.state[e.GetFrom()] {
	case StateSucceeded:
		c := e.GetCondition()
		if c == nil {
			return true, false
		}
		holds := evalCondition(c, g.outputs[e.GetFrom()][c.GetOutput()])
		return holds, !holds
	case StateFailed, StateSkipped, StateCancelled:
		return false, true
	}
	return false, false
}

// propagate skips every pending task downstream of id that has a dead
// incoming edge, transitively.
func (g *Graph) propagate(id string) []string {
	var skipped []string
	for _, to := range g.outgoing[id] {
		if g.state[to] != StatePending {
			continue
		}
		for _, e := range g.incoming[to] {
			if _, dead := g.edge(e); dead {
				g.state[to] = StateSkipped
				skipped = append(skipped, to)
				skipped = append(skipped, g.propagate(to)...)
				break
			}
		}
	}
	sort.Strings(skipped)
	return skipped
}

func evalCondition(c *ajsv1.Condition, got any) bool {
	got = normalizeJSON(got)
	switch c.GetOp() {
	case ajsv1.ConditionOp_CONDITION_OP_EQUALS:
		return reflect.DeepEqual(got, normalizeJSON(c.GetValue().AsInterface()))
	case ajsv1.ConditionOp_CONDITION_OP_NOT_EQUALS:
		return !reflect.DeepEqual(got, normalizeJSON(c.GetValue().AsInterface()))
	case ajsv1.ConditionOp_CONDITION_OP_IN:
		list, ok := normalizeJSON(c.GetValue().AsInterface()).([]any)
		if !ok {
			return false
		}
		for _, v := range list {
			if reflect.DeepEqual(got, v) {
				return true
			}
		}
		return false
	case ajsv1.ConditionOp_CONDITION_OP_IS_TRUE:
		return got == true
	case ajsv1.ConditionOp_CONDITION_OP_IS_FALSE:
		return got == false
	}
	return false
}

// normalizeJSON gives v the shape encoding/json decodes to (float64
// numbers, map[string]any, []any), so values from different sources compare
// equal.
func normalizeJSON(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return v
	}
	return out
}

// Args resolves the arguments of task id. item is the fan-out item when
// hasItem is set. A job input missing from the run input is left out, so
// the function's default applies.
func (g *Graph) Args(id string, inputs map[string]any, item any, hasItem bool) (map[string]any, error) {
	t := g.tasks[id]
	names := make([]string, 0, len(t.GetInputs()))
	for name := range t.GetInputs() {
		names = append(names, name)
	}
	sort.Strings(names)
	args := make(map[string]any, len(names))
	for _, name := range names {
		v, ok, err := g.binding(t.GetInputs()[name], inputs, item, hasItem)
		if err != nil {
			return nil, fmt.Errorf("%w: input %q: %w", errBinding, name, err)
		}
		if ok {
			args[name] = v
		}
	}
	return args, nil
}

// FanOutItems resolves the list a fan-out task runs over.
func (g *Graph) FanOutItems(id string, inputs map[string]any) ([]any, error) {
	fo := g.tasks[id].GetFanOut()
	v, ok, err := g.binding(fo.GetItems(), inputs, nil, false)
	if err != nil {
		return nil, fmt.Errorf("%w: fan-out items: %w", errBinding, err)
	}
	if !ok || v == nil {
		return nil, fmt.Errorf("%w: fan-out items are missing", errBinding)
	}
	list, isList := normalizeJSON(v).([]any)
	if !isList {
		return nil, fmt.Errorf("%w: fan-out items are not a list", errBinding)
	}
	return list, nil
}

func (g *Graph) binding(b *ajsv1.InputBinding, inputs map[string]any, item any, hasItem bool) (any, bool, error) {
	switch src := b.GetSource().(type) {
	case *ajsv1.InputBinding_JobInput:
		v, ok := inputs[src.JobInput.GetField()]
		return v, ok, nil
	case *ajsv1.InputBinding_Literal:
		return src.Literal.AsInterface(), true, nil
	case *ajsv1.InputBinding_TaskOutput:
		from := src.TaskOutput.GetTask()
		if g.state[from] != StateSucceeded {
			return nil, false, fmt.Errorf("task %q has not succeeded", from)
		}
		return g.outputs[from][src.TaskOutput.GetOutput()], true, nil
	case *ajsv1.InputBinding_Item:
		if !hasItem {
			return nil, false, errors.New("item binding outside a fan-out")
		}
		return item, true, nil
	}
	return nil, false, errors.New("binding has no source")
}

// MergeItemOutputs turns per-item outputs into one output map whose values
// are lists ordered by item index. An item that lacks an output has null.
// Every declared output is present, so an empty fan-out gives empty lists.
func MergeItemOutputs(declared []*ajsv1.TaskOutput, items []map[string]any) map[string]any {
	names := map[string]bool{}
	for _, o := range declared {
		names[o.GetName()] = true
	}
	for _, o := range items {
		for k := range o {
			names[k] = true
		}
	}
	out := make(map[string]any, len(names))
	for name := range names {
		list := make([]any, len(items))
		for i, o := range items {
			list[i] = o[name]
		}
		out[name] = list
	}
	return out
}
