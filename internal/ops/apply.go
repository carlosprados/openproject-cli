package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/carlosprados/openproject-cli/internal/client"
	"github.com/carlosprados/openproject-cli/internal/hal"
)

// apply makes OpenProject match a manifest. Work packages are matched by an
// external key written at the start of their subject, "[KEY] subject": no
// custom field or other setup is needed. A "[KEY]" work package in an
// adopt_from project (a replica made by another tool) is adopted. Everything
// is planned and validated through the server's forms first; with any
// problem nothing is written.

func init() {
	register(applyOp)
}

var applyOp = &Op{
	Cmd:   []string{"apply"},
	Short: "Make OpenProject match a manifest: projects, versions, work packages, relations",
	Long: `Read a YAML manifest and create or update what differs, so running it twice
changes nothing the second time. Each work package carries its external key
at the start of its subject, "[KEY] subject" (apply writes it): that is how
the next run finds it, with no custom field to set up. A "[KEY]" work
package in an adopt_from project (a replica made by another tool) is adopted
and moved instead of creating a duplicate; two candidates are a problem,
never a guess. Keep the prefix when renaming a work package by hand.

On update only the fields in the entry's "owns" list are written (default:
subject, description, type, parent, version, project); the rest belong to
the team, and a difference there is reported as "ignored". A different
project moves the work package; its children move only if they are in the
manifest too, the others stay where they are, still attached.

Every create and update is validated by the server first. --dry-run prints
the whole plan and every problem at once: types not enabled in a project,
required fields without a value,
unknown users or versions, keys that point nowhere. Without --dry-run any
problem stops apply before it writes anything. Work packages of projects
the manifest creates are validated when their project exists.

Comments are append-only: each is posted once, as "*ref*" and its body; a
comment that already contains its ref or one of its aliases counts as
posted. 'opcli manifest from-jira' writes such manifests from Jira issues.

Order: projects, versions, work packages (parents first), relations,
comments, --prune. Notifications are off unless --notify. If a write fails, run it
again: what was written has its key and is matched.

--prune closes only work packages whose key shares a prefix with the
manifest's keys ("ENOGV8-" for ENOGV8-4298), so "[URGENT] …" is never
touched.

Manifest:
  adopt_from: [OLD]                # projects holding "[KEY] …" replicas
  projects:
    - identifier: WEB              # matched by identifier
      name: Website
      parent: CUSTOMER
      status: on_track
      description: …
      versions: [{name: Phase 1, start: 2026-11-16, end: 2027-02-01}]
  work_packages:
    - key: WEB-12                  # the external key: no spaces or "]"
      project: WEB
      type: Task
      subject: Design                # written as "[WEB-12] Design"
      parent: WEB-1                # the key of another entry
      version: Phase 1
      start: 2026-11-16
      due: 2026-12-01              # a milestone: due only (or start = due)
      assignee: jane@example.com   # also responsible: (accountable)
      status: In progress
      priority: High
      estimate: 16h
      percent_done: 40
      description: …
      follows: [WEB-10, {key: API-3, lag: 2}]
      fields: {Customer: ACME}
      comments:                    # added once: ref (or an alias) marks it
        - {ref: "Tracker WEB-12 · comment 77", aliases: ["…"], body: …}
      owns: [subject, description, start, due]   # replaces the default`,
	Example: `  opcli apply -f manifest.yaml --dry-run
  opcli apply -f manifest.yaml
  opcli apply -f manifest.yaml --prune Rejected --dry-run
  opcli apply -f manifest.yaml --dry-run -o json | jq '.problems'`,
	Params: []Param{
		{Name: "file", Short: "f", Kind: String, Required: true, Desc: "Manifest YAML file ('-' for stdin)"},
		{Name: "prune", Kind: String, Desc: "Close the keyed work packages of the manifest's projects that are no longer in it (same key prefix), with this status (e.g. Rejected)"},
		{Name: "notify", Kind: Bool, Default: false, Desc: "Send email notifications for the changes (off by default)"},
	},
	Safety: Write,
	Run:    runApply,
	Text:   renderApply,
}

// --- manifest ---------------------------------------------------------

// scalar keeps the literal text of a YAML scalar: dates stay "2026-11-16",
// not timestamps.
type scalar string

func (s *scalar) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: expected a single value", n.Line)
	}
	*s = scalar(n.Value)
	return nil
}

type applyManifest struct {
	KeyField  scalar         `yaml:"key_field"`
	AdoptFrom []scalar       `yaml:"adopt_from"`
	Projects  []mProject     `yaml:"projects"`
	WPs       []mWorkPack    `yaml:"work_packages"`
	Unknown   map[string]any `yaml:",inline"`
}

type mProject struct {
	Identifier  scalar         `yaml:"identifier"`
	Name        scalar         `yaml:"name"`
	Parent      scalar         `yaml:"parent"`
	Status      scalar         `yaml:"status"`
	Description scalar         `yaml:"description"`
	Public      *bool          `yaml:"public"`
	Versions    []mVersion     `yaml:"versions"`
	Unknown     map[string]any `yaml:",inline"`
}

type mVersion struct {
	Name        scalar         `yaml:"name"`
	Start       scalar         `yaml:"start"`
	End         scalar         `yaml:"end"`
	Status      scalar         `yaml:"status"`
	Description scalar         `yaml:"description"`
	Unknown     map[string]any `yaml:",inline"`
}

type mWorkPack struct {
	Key         scalar            `yaml:"key"`
	Project     scalar            `yaml:"project"`
	Type        scalar            `yaml:"type"`
	Subject     scalar            `yaml:"subject"`
	Parent      scalar            `yaml:"parent"`
	Version     scalar            `yaml:"version"`
	Start       scalar            `yaml:"start"`
	Due         scalar            `yaml:"due"`
	Assignee    scalar            `yaml:"assignee"`
	Responsible scalar            `yaml:"responsible"`
	Status      scalar            `yaml:"status"`
	Priority    scalar            `yaml:"priority"`
	Estimate    scalar            `yaml:"estimate"`
	PercentDone scalar            `yaml:"percent_done"`
	Description scalar            `yaml:"description"`
	Follows     []mFollow         `yaml:"follows"`
	Comments    []mComment        `yaml:"comments"`
	Fields      map[string]fieldV `yaml:"fields"`
	Owns        []string          `yaml:"owns"`
	Unknown     map[string]any    `yaml:",inline"`

	set map[string]bool // which scalar keys the entry gives
}

// fieldV is a custom field value: a scalar, or a list joined with commas.
type fieldV string

func (f *fieldV) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*f = fieldV(n.Value)
	case yaml.SequenceNode:
		var parts []string
		for _, c := range n.Content {
			parts = append(parts, c.Value)
		}
		*f = fieldV(strings.Join(parts, ","))
	default:
		return fmt.Errorf("line %d: a field value is a value or a list", n.Line)
	}
	return nil
}

// mComment is a comment apply adds once: ref identifies it among the work
// package's comments (it is written as the comment's first line); a comment
// that carries one of the aliases (written by another tool) counts too.
type mComment struct {
	Ref     scalar         `yaml:"ref"`
	Aliases []scalar       `yaml:"aliases"`
	Body    scalar         `yaml:"body"`
	Unknown map[string]any `yaml:",inline"`
}

type mFollow struct {
	Key scalar `yaml:"key"`
	Lag int    `yaml:"lag"`
}

func (m *mFollow) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		m.Key = scalar(n.Value)
		return nil
	}
	type plain mFollow
	return n.Decode((*plain)(m))
}

func (w *mWorkPack) UnmarshalYAML(n *yaml.Node) error {
	type plain mWorkPack
	if err := n.Decode((*plain)(w)); err != nil {
		return err
	}
	w.set = map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		w.set[n.Content[i].Value] = true
	}
	return nil
}

func readManifest(path string) (*applyManifest, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	var m applyManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifest %s: %w", path, err)
	}
	return &m, nil
}

// --- result -------------------------------------------------------------

// ApplyResult is the plan, or what was done.
type ApplyResult struct {
	DryRun       bool           `json:"dryRun,omitempty"`
	Problems     []ApplyProblem `json:"problems"`
	Warnings     []ApplyProblem `json:"warnings"`
	Projects     []PlanItem     `json:"projects"`
	Versions     []PlanItem     `json:"versions"`
	WorkPackages []PlanItem     `json:"workPackages"`
	Relations    []PlanItem     `json:"relations"`
	Comments     []PlanItem     `json:"comments"`
	Summary      map[string]int `json:"summary"`
}

// ApplyProblem is something that stops apply. Kind: "web" (to fix in the
// web UI, e.g. a type not enabled), "manifest" or "server" (a value the
// server rejects).
type ApplyProblem struct {
	Entry   string `json:"entry"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// PlanItem is one thing apply creates, updates, adopts, closes or leaves.
type PlanItem struct {
	Key     string            `json:"key"`
	Action  string            `json:"action"` // create, update, adopt, prune, unchanged
	ID      int               `json:"id,omitempty"`
	Subject string            `json:"subject,omitempty"`
	Changes map[string]Change `json:"changes,omitempty"`
	Ignored map[string]Change `json:"ignored,omitempty"`
	Note    string            `json:"note,omitempty"`
}

// Change is one field: what the server has, what the manifest wants.
type Change struct {
	From any `json:"from"`
	To   any `json:"to"`
}

// --- planning state -------------------------------------------------------

var defaultOwns = []string{"subject", "description", "type", "parent", "version", "project"}

// ownOf names, in "owns" terms, the payload keys wpPayload writes.
var ownOf = map[string]string{
	"subject": "subject", "description": "description", "startDate": "start", "dueDate": "due",
	"estimatedTime": "estimate", "percentageDone": "percent_done", "date": "due",
	"type": "type", "status": "status", "priority": "priority", "assignee": "assignee",
	"responsible": "responsible", "targetVersions": "version", "parent": "parent", "project": "project",
}

type wpPlan struct {
	entry   *mWorkPack
	item    *PlanItem
	pid     int    // target project; 0 while it is to be created
	ident   string // target project identifier
	id      int    // existing work package
	lock    any
	body    map[string]any // what to send (create: all; update: owned changes)
	parent  string         // parent key whose id is known only after it is created
	version string         // version to be created before this is written
}

type applyState struct {
	e         *Env
	m         *applyManifest
	res       *ApplyResult
	notify    bool
	projects  map[string]int             // identifier → id (0: to be created)
	newVers   map[string]map[string]bool // identifier → versions to be created
	types     map[int]map[int]bool       // project → enabled type ids
	defaults  map[int]bool               // types active in new projects
	typeName  map[int]string
	forms     map[[2]int]map[string]fieldDef // (project, type) → form fields
	byKey     map[string][]map[string]any    // "[KEY] …" work packages
	replica   map[int]bool                   // read from an adopt_from project
	plans     []*wpPlan
	planOf    map[string]*wpPlan
	milestone map[int]bool // milestone types: one date, "date"

	projBodies []map[string]any // payload of each Projects item
	verWrites  []versionWrite   // one per Versions item
	relWrites  []relWrite
	comWrites  []comWrite
	prunes     []pruneWrite
	pruneSID   int
}

func (s *applyState) problem(entry, kind, format string, args ...any) {
	s.res.Problems = append(s.res.Problems, ApplyProblem{Entry: entry, Kind: kind, Message: fmt.Sprintf(format, args...)})
}

func (s *applyState) warn(entry, format string, args ...any) {
	s.res.Warnings = append(s.res.Warnings, ApplyProblem{Entry: entry, Kind: "warning", Message: fmt.Sprintf(format, args...)})
}

func runApply(ctx context.Context, e *Env, a Args) (any, error) {
	m, err := readManifest(a.String("file"))
	if err != nil {
		return nil, err
	}
	s := &applyState{
		e: e, m: m, notify: a.Bool("notify"),
		res: &ApplyResult{DryRun: e.DryRun, Problems: []ApplyProblem{}, Warnings: []ApplyProblem{},
			Projects: []PlanItem{}, Versions: []PlanItem{}, WorkPackages: []PlanItem{}, Relations: []PlanItem{}, Comments: []PlanItem{}},
		projects: map[string]int{}, newVers: map[string]map[string]bool{}, types: map[int]map[int]bool{},
		forms: map[[2]int]map[string]fieldDef{}, byKey: map[string][]map[string]any{},
		replica: map[int]bool{}, planOf: map[string]*wpPlan{},
	}
	if s.checkManifest() {
		if err := s.plan(ctx, a.String("prune")); err != nil {
			return nil, err
		}
	}
	if e.DryRun {
		return s.finish(), nil
	}
	if n := len(s.res.Problems); n > 0 {
		var lines []string
		for _, p := range s.res.Problems {
			lines = append(lines, fmt.Sprintf("%s (%s): %s", p.Entry, p.Kind, p.Message))
		}
		return nil, fmt.Errorf("%d problem(s), nothing was written (run with --dry-run for the plan):\n  %s", n, strings.Join(lines, "\n  "))
	}
	if err := s.execute(ctx); err != nil {
		return nil, fmt.Errorf("%w (what was written before keeps its key: run apply again to continue)", err)
	}
	return s.finish(), nil
}

func (s *applyState) plan(ctx context.Context, prune string) error {
	for _, step := range []func(context.Context) error{s.planProjects, s.planVersions, s.index, s.planWorkPackages, s.planRelations, s.planComments} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	if prune != "" {
		return s.planPrune(ctx, prune)
	}
	return nil
}

func (s *applyState) finish() *ApplyResult {
	sum := map[string]int{"problems": len(s.res.Problems)}
	for _, list := range [][]PlanItem{s.res.Projects, s.res.Versions, s.res.WorkPackages, s.res.Relations, s.res.Comments} {
		for _, it := range list {
			sum[it.Action]++
		}
	}
	s.res.Summary = sum
	return s.res
}

// checkManifest checks what needs no server: required keys, duplicates,
// references between entries.
func (s *applyState) checkManifest() bool {
	m := s.m
	for k := range m.Unknown {
		s.problem("manifest", "manifest", "unknown key %q", k)
	}
	if m.KeyField != "" {
		s.warn("manifest", "key_field is ignored: the key goes at the start of the subject, \"[KEY] subject\"")
	}
	seen := map[string]bool{}
	for i, p := range m.Projects {
		entry := fmt.Sprintf("projects[%d]", i)
		if p.Identifier == "" {
			s.problem(entry, "manifest", "identifier is required")
			continue
		}
		entry = "project " + string(p.Identifier)
		for k := range p.Unknown {
			s.problem(entry, "manifest", "unknown key %q", k)
		}
		if seen[string(p.Identifier)] {
			s.problem(entry, "manifest", "listed twice")
		}
		seen[string(p.Identifier)] = true
		for _, v := range p.Versions {
			for k := range v.Unknown {
				s.problem(entry, "manifest", "version %q: unknown key %q", v.Name, k)
			}
			if v.Name == "" {
				s.problem(entry, "manifest", "a version without name")
			}
		}
	}
	keys := map[string]bool{}
	for i := range m.WPs {
		w := &m.WPs[i]
		entry := fmt.Sprintf("work_packages[%d]", i)
		if w.Key == "" {
			s.problem(entry, "manifest", "key is required")
			continue
		}
		entry = string(w.Key)
		if strings.ContainsAny(entry, "] \t") {
			s.problem(entry, "manifest", "a key cannot contain spaces or \"]\": it goes in the subject as [KEY]")
		}
		for k := range w.Unknown {
			s.problem(entry, "manifest", "unknown key %q", k)
		}
		if keys[entry] {
			s.problem(entry, "manifest", "key listed twice")
		}
		keys[entry] = true
		if w.Project == "" {
			s.problem(entry, "manifest", "project is required")
		}
		refs := map[string]bool{}
		for j, c := range w.Comments {
			for k := range c.Unknown {
				s.problem(entry, "manifest", "comments[%d]: unknown key %q", j, k)
			}
			switch {
			case strings.TrimSpace(string(c.Ref)) == "" || strings.Contains(string(c.Ref), "\n"):
				s.problem(entry, "manifest", "comments[%d]: ref is required, one line that identifies the comment", j)
			case refs[string(c.Ref)]:
				s.problem(entry, "manifest", "comments[%d]: ref %q listed twice", j, c.Ref)
			}
			refs[string(c.Ref)] = true
		}
		for _, o := range w.Owns {
			if !validOwn(o) && w.Fields[o] == "" && !hasField(w.Fields, o) {
				s.problem(entry, "manifest", "owns %q: not a field of the entry (subject, description, type, parent, version, project, start, due, assignee, responsible, status, priority, estimate, percent_done, or a name under fields)", o)
			}
		}
	}
	return len(s.res.Problems) == 0
}

func validOwn(o string) bool {
	for _, v := range ownOf {
		if v == o {
			return true
		}
	}
	return false
}

func hasField(fields map[string]fieldV, name string) bool {
	for k := range fields {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// --- projects and versions ---------------------------------------------

// projectByIdentifier finds a project by its exact identifier; 0 if none.
func (s *applyState) projectByIdentifier(ctx context.Context, ident string) (int, map[string]any, error) {
	if id, ok := s.projects[ident]; ok && id == 0 {
		return 0, nil, nil
	}
	res, err := s.e.C.Get(ctx, "/projects/"+url.PathEscape(ident), nil)
	if client.IsNotFound(err) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	if !strings.EqualFold(hal.String(res["identifier"]), ident) {
		return 0, nil, nil
	}
	return intOf(res["id"]), res, nil
}

// projectRef resolves a project of the manifest or of the server. ok is
// false when it is unknown; id is 0 when the manifest creates it.
func (s *applyState) projectRef(ctx context.Context, ident string) (int, bool, error) {
	if id, ok := s.projects[ident]; ok {
		return id, true, nil
	}
	id, _, err := s.projectByIdentifier(ctx, ident)
	if err != nil || id == 0 {
		return 0, false, err
	}
	s.projects[ident] = id
	return id, true, nil
}

func (s *applyState) planProjects(ctx context.Context) error {
	// Every project of the manifest first: a parent may be listed later.
	curs := make([]map[string]any, len(s.m.Projects))
	for i, p := range s.m.Projects {
		id, cur, err := s.projectByIdentifier(ctx, string(p.Identifier))
		if err != nil {
			return err
		}
		s.projects[string(p.Identifier)] = id
		curs[i] = cur
	}
	for i, p := range s.m.Projects {
		ident := string(p.Identifier)
		id, cur := s.projects[ident], curs[i]
		item := PlanItem{Key: ident, ID: id, Changes: map[string]Change{}}
		body := map[string]any{}
		links := map[string]any{}
		want := func(field string, from, to any, set func()) {
			if cur == nil || norm(from) != norm(to) {
				item.Changes[field] = Change{From: from, To: to}
				set()
			}
		}
		if p.Name != "" {
			want("name", curStr(cur, "name"), string(p.Name), func() { body["name"] = string(p.Name) })
		}
		if p.Description != "" {
			want("description", curRaw(cur, "description"), string(p.Description), func() { body["description"] = hal.Text(string(p.Description)) })
		}
		if p.Public != nil {
			want("public", cur["public"], *p.Public, func() { body["public"] = *p.Public })
		}
		if p.Status != "" {
			st := strings.ToLower(string(p.Status))
			want("status", lastSeg(hal.Link(cur, "status")), st, func() { links["status"] = hal.Ref("/api/v3/project_statuses/" + st) })
		}
		if p.Parent != "" {
			par := string(p.Parent)
			pid, ok, err := s.projectRef(ctx, par)
			if err != nil {
				return err
			}
			switch {
			case !ok:
				s.problem("project "+ident, "manifest", "parent %q: no such project, here or on the server", par)
			case pid == 0:
				if cur != nil {
					item.Changes["parent"] = Change{From: linkLabel(cur, "parent"), To: par}
				}
			default:
				want("parent", hal.Link(cur, "parent"), href("projects", pid), func() { links["parent"] = hal.Ref(href("projects", pid)) })
				if c, ok := item.Changes["parent"]; ok {
					item.Changes["parent"] = Change{From: firstNonEmpty(linkLabel(cur, "parent"), hal.String(c.From)), To: par}
				}
			}
		}
		if len(links) > 0 {
			body["_links"] = links
		}
		switch {
		case cur == nil:
			item.Action = "create"
			if p.Name == "" {
				s.problem("project "+ident, "manifest", "name is required to create it")
			}
			body["identifier"] = ident
			if p.Parent == "" || s.projects[string(p.Parent)] != 0 {
				if err := s.e.validate(ctx, "/projects/form", body); err != nil {
					s.serverProblem("project "+ident, err)
				}
			}
		case len(item.Changes) == 0:
			item.Action = "unchanged"
		default:
			item.Action = "update"
		}
		if len(item.Changes) == 0 || item.Action == "create" {
			item.Changes = nil
		}
		s.res.Projects = append(s.res.Projects, item)
		s.projBodies = append(s.projBodies, body)
	}
	return nil
}

func (s *applyState) planVersions(ctx context.Context) error {
	for _, p := range s.m.Projects {
		ident := string(p.Identifier)
		pid := s.projects[ident]
		existing := map[string]map[string]any{}
		if pid != 0 && len(p.Versions) > 0 {
			items, _, err := s.e.C.Collect(ctx, fmt.Sprintf("/projects/%d/versions", pid), nil, 0)
			if err != nil {
				return err
			}
			for _, v := range items {
				if intOf(hal.IDFromHref(hal.Link(v, "definingProject"))) == pid {
					existing[strings.ToLower(hal.String(v["name"]))] = v
				}
			}
		}
		for _, v := range p.Versions {
			key := ident + " / " + string(v.Name)
			cur := existing[strings.ToLower(string(v.Name))]
			item := PlanItem{Key: key, ID: intOf(cur["id"]), Changes: map[string]Change{}}
			body := map[string]any{}
			for _, f := range []struct {
				field string
				val   scalar
			}{{"startDate", v.Start}, {"endDate", v.End}} {
				if f.val == "" {
					continue
				}
				d, err := ParseDate(string(f.val))
				if err != nil {
					s.problem(key, "manifest", "%s: %v", f.field, err)
					continue
				}
				if cur == nil || hal.String(cur[f.field]) != d {
					item.Changes[f.field] = Change{From: cur[f.field], To: d}
					body[f.field] = d
				}
			}
			if v.Status != "" && (cur == nil || hal.String(cur["status"]) != strings.ToLower(string(v.Status))) {
				item.Changes["status"] = Change{From: cur["status"], To: strings.ToLower(string(v.Status))}
				body["status"] = strings.ToLower(string(v.Status))
			}
			if v.Description != "" && (cur == nil || norm(curRaw(cur, "description")) != norm(string(v.Description))) {
				item.Changes["description"] = Change{From: curRaw(cur, "description"), To: string(v.Description)}
				body["description"] = hal.Text(string(v.Description))
			}
			switch {
			case cur == nil:
				item.Action = "create"
				item.Changes = nil
				if s.newVers[ident] == nil {
					s.newVers[ident] = map[string]bool{}
				}
				s.newVers[ident][strings.ToLower(string(v.Name))] = true
			case len(item.Changes) == 0:
				item.Action = "unchanged"
				item.Changes = nil
			default:
				item.Action = "update"
			}
			body["name"] = string(v.Name)
			s.verWrites = append(s.verWrites, versionWrite{ident: ident, id: item.ID, body: body})
			s.res.Versions = append(s.res.Versions, item)
		}
	}
	return nil
}

type versionWrite struct {
	ident string
	id    int
	body  map[string]any
}

// --- index of existing work packages ------------------------------------

var keyPrefix = regexp.MustCompile(`^\s*\[([^\]\s]+)\]\s*`)

// index reads the work packages of every project involved (the manifest's
// and adopt_from) and indexes them by the "[KEY]" prefix of their subject.
func (s *applyState) index(ctx context.Context) error {
	// The manifest's projects are read in full: that is where keyed work
	// packages live. adopt_from projects, typically large replicas, get a light read
	// (select: ~0.2 s per 1000 instead of ~8 s), and only the replicas to
	// adopt are read in full afterwards (hydrate).
	full := map[int]bool{} // project → read in full (else light)
	add := func(ident string, whole bool) error {
		pid, ok, err := s.projectRef(ctx, ident)
		if err != nil {
			return err
		}
		if !ok {
			s.problem("adopt_from", "manifest", "no project %q", ident)
		} else if pid != 0 {
			full[pid] = full[pid] || whole
		}
		return nil
	}
	for _, p := range s.m.Projects {
		if err := add(string(p.Identifier), true); err != nil {
			return err
		}
	}
	for _, w := range s.m.WPs {
		// an unknown project is reported by the entry itself
		if id, ok, err := s.projectRef(ctx, string(w.Project)); err != nil {
			return err
		} else if ok && id != 0 {
			full[id] = true
		}
	}
	for _, a := range s.m.AdoptFrom {
		if err := add(string(a), false); err != nil {
			return err
		}
	}
	// Full reads first: a project's collection includes its subprojects, so
	// the same work package may come in a light read too.
	ids := make([]int, 0, len(full))
	for id := range full {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if full[ids[i]] != full[ids[j]] {
			return full[ids[i]]
		}
		return ids[i] < ids[j]
	})
	seen := map[int]bool{}
	for _, pid := range ids {
		path := fmt.Sprintf("/projects/%d/work_packages", pid)
		q := url.Values{"filters": {NewFilters().Add("status", "*").JSON()}, "sortBy": {stableSort}}
		var items []map[string]any
		var err error
		if full[pid] {
			items, _, err = s.e.C.CollectWith(ctx, path, q, 0, s.e.wpPageFallback(path))
		} else {
			q.Set("select", "total,elements/id,elements/subject,elements/project,elements/status,elements/type")
			items, _, err = s.e.C.Collect(ctx, path, q, 0)
		}
		if err != nil {
			return err
		}
		for _, wp := range items {
			id := intOf(wp["id"])
			if seen[id] {
				continue
			}
			seen[id] = true
			if m := keyPrefix.FindStringSubmatch(hal.String(wp["subject"])); m != nil {
				s.byKey[m[1]] = append(s.byKey[m[1]], wp)
				s.replica[id] = !full[pid] // seen first in a light read
			}
		}
	}
	return s.hydrate(ctx)
}

// hydrate reads in full the replicas the manifest's entries will adopt
// (the light read lacks lockVersion, description and custom fields).
func (s *applyState) hydrate(ctx context.Context) error {
	var ids []string
	for _, w := range s.m.WPs {
		if wp, adopted, _ := s.match(string(w.Key)); adopted && wp["lockVersion"] == nil {
			ids = append(ids, strconv.Itoa(intOf(wp["id"])))
		}
	}
	full := map[int]map[string]any{}
	for len(ids) > 0 {
		batch := ids[:min(100, len(ids))]
		ids = ids[len(batch):]
		vals := make([]any, len(batch))
		for i, id := range batch {
			vals[i] = id
		}
		q := url.Values{"filters": {NewFilters().Add("status", "*").Add("id", "=", vals...).JSON()}}
		items, _, err := s.e.C.CollectWith(ctx, "/work_packages", q, 0, s.e.wpPageFallback("/work_packages"))
		if err != nil {
			return err
		}
		for _, wp := range items {
			full[intOf(wp["id"])] = wp
		}
	}
	for k, wps := range s.byKey {
		for i, wp := range wps {
			if f := full[intOf(wp["id"])]; f != nil {
				s.byKey[k][i] = f
			}
		}
	}
	return nil
}

// formFor returns the fields of a new work package of that type in pid.
func (s *applyState) formFor(ctx context.Context, pid int, typ string) (map[string]fieldDef, error) {
	tid := 0
	if typ != "" {
		var err error
		if tid, err = s.e.TypeID(ctx, typ); err != nil {
			return nil, nil
		}
	}
	k := [2]int{pid, tid}
	if defs, ok := s.forms[k]; ok {
		return defs, nil
	}
	body := map[string]any{"_links": map[string]any{}}
	if tid != 0 {
		body["_links"].(map[string]any)["type"] = hal.Ref(href("types", tid))
	}
	defs, _, err := s.e.form(ctx, fmt.Sprintf("/projects/%d/work_packages/form", pid), body)
	if err != nil {
		return nil, err
	}
	s.forms[k] = defs
	return defs, nil
}

// enabledTypes lists the types enabled in a project.
func (s *applyState) enabledTypes(ctx context.Context, pid int) (map[int]bool, error) {
	if t, ok := s.types[pid]; ok {
		return t, nil
	}
	items, _, err := s.e.C.Collect(ctx, fmt.Sprintf("/projects/%d/types", pid), nil, 0)
	if err != nil {
		return nil, err
	}
	t := map[int]bool{}
	for _, it := range items {
		t[intOf(it["id"])] = true
	}
	s.types[pid] = t
	return t, nil
}

// newProjectTypes are the types a new project gets.
func (s *applyState) newProjectTypes(ctx context.Context) (map[int]bool, error) {
	if s.defaults != nil {
		return s.defaults, nil
	}
	items, _, err := s.e.C.Collect(ctx, "/types", nil, 0)
	if err != nil {
		return nil, err
	}
	s.defaults = map[int]bool{}
	s.typeName = map[int]string{}
	s.milestone = map[int]bool{}
	for _, it := range items {
		s.typeName[intOf(it["id"])] = hal.String(it["name"])
		s.milestone[intOf(it["id"])] = it["isMilestone"] == true
		if it["isDefault"] == true {
			s.defaults[intOf(it["id"])] = true
		}
	}
	return s.defaults, nil
}

func (s *applyState) isMilestone(ctx context.Context, tid int) (bool, error) {
	if tid == 0 {
		return false, nil
	}
	if _, err := s.newProjectTypes(ctx); err != nil {
		return false, err
	}
	return s.milestone[tid], nil
}

// --- work packages ---------------------------------------------------------

func (s *applyState) planWorkPackages(ctx context.Context) error {
	for i := range s.m.WPs {
		w := &s.m.WPs[i]
		p := &wpPlan{entry: w, item: &PlanItem{Key: string(w.Key)}}
		s.plans = append(s.plans, p)
		s.planOf[string(w.Key)] = p
	}
	for _, p := range s.plans {
		if err := s.planWP(ctx, p); err != nil {
			return err
		}
		s.res.WorkPackages = append(s.res.WorkPackages, *p.item)
	}
	return nil
}

// match finds the work package of a key: the one whose subject starts with
// "[KEY]" in the manifest's projects, else a replica in an adopt_from
// project (adopted: true). More than one is a problem, never a guess.
func (s *applyState) match(key string) (map[string]any, bool, string) {
	var own, replicas []map[string]any
	for _, wp := range s.byKey[key] {
		if s.replica[intOf(wp["id"])] {
			replicas = append(replicas, wp)
		} else {
			own = append(own, wp)
		}
	}
	switch {
	case len(own) == 1:
		return own[0], false, ""
	case len(own) > 1:
		return nil, false, fmt.Sprintf("%d work packages start with [%s]: %s; fix the duplicates", len(own), key, wpIDs(own))
	case len(replicas) == 1:
		return replicas[0], true, ""
	case len(replicas) > 1:
		return nil, false, fmt.Sprintf("%d replicas start with [%s]: %s; fix the duplicates", len(replicas), key, wpIDs(replicas))
	}
	return nil, false, ""
}

// keyedSubject is the subject apply writes: "[KEY] subject".
func keyedSubject(key, subject string) string {
	subject = strings.TrimSpace(subject)
	if m := keyPrefix.FindStringSubmatch(subject); m != nil && m[1] == key {
		subject = subject[len(m[0]):]
	}
	return "[" + key + "] " + subject
}

func wpIDs(wps []map[string]any) string {
	var out []string
	for _, wp := range wps {
		out = append(out, fmt.Sprintf("#%v %q", wp["id"], hal.String(wp["subject"])))
	}
	return strings.Join(out, ", ")
}

func (s *applyState) planWP(ctx context.Context, p *wpPlan) error {
	w := p.entry
	key := string(w.Key)
	p.item.Action = "invalid" // until the plan below gets through
	p.ident = string(w.Project)
	pid, ok, err := s.projectRef(ctx, p.ident)
	if err != nil {
		return err
	}
	if !ok {
		s.problem(key, "manifest", "project %q: no such project, here or on the server", p.ident)
		return nil
	}
	p.pid = pid

	cur, adopted, why := s.match(key)
	if why != "" {
		s.problem(key, "server", "%s", why)
		return nil
	}
	if cur != nil {
		p.id = intOf(cur["id"])
		p.lock = cur["lockVersion"]
		p.item.ID = p.id
		p.item.Subject = hal.String(cur["subject"])
	}

	// The type must be enabled where the work package goes.
	tid := 0
	if w.Type != "" {
		if tid, err = s.e.TypeID(ctx, string(w.Type)); err != nil {
			s.problem(key, "manifest", "type: %v", err)
			return nil
		}
	} else if cur != nil {
		tid = intOf(hal.IDFromHref(hal.Link(cur, "type")))
	}
	if tid != 0 {
		if pid == 0 {
			def, err := s.newProjectTypes(ctx)
			if err != nil {
				return err
			}
			if !def[tid] {
				s.warn(key, "type %s is not active in new projects: enable it in project %s (Project settings → Work package types) once apply creates it, then run apply again", s.typeName[tid], p.ident)
			}
		} else {
			en, err := s.enabledTypes(ctx, pid)
			if err != nil {
				return err
			}
			if !en[tid] {
				s.problem(key, "web", "type %s is not enabled in project %s (Project settings → Work package types)", w.Type, p.ident)
				return nil
			}
		}
	}
	var defs map[string]fieldDef
	if pid != 0 {
		if defs, err = s.formFor(ctx, pid, typeRef(w.Type, tid)); err != nil {
			return err
		}
	}

	// The whole desired state, as wp create would send it.
	args := Args{}
	put := func(name string, v scalar) {
		if w.set[yamlName(name)] {
			args[name] = string(v)
		}
	}
	put("type", w.Type)
	put("status", w.Status)
	put("priority", w.Priority)
	put("assignee", w.Assignee)
	put("responsible", w.Responsible)
	put("description", w.Description)
	put("start_date", w.Start)
	put("due_date", w.Due)
	put("estimate", w.Estimate)
	if w.set["percent_done"] {
		n, err := strconv.Atoi(string(w.PercentDone))
		if err != nil {
			s.problem(key, "manifest", "percent_done: %q is not a number", w.PercentDone)
			return nil
		}
		args["percent_done"] = n
	}
	if w.set["version"] && w.Version != "" && !strings.EqualFold(string(w.Version), "none") &&
		s.newVers[p.ident][strings.ToLower(string(w.Version))] {
		p.version = string(w.Version) // linked once it exists
	} else {
		put("version", w.Version)
	}
	if pid == 0 {
		delete(args, "version")
	}
	body, err := s.e.wpPayload(ctx, args, pid)
	if err != nil {
		s.problem(key, "manifest", "%v", err)
		return nil
	}
	if ms, err := s.isMilestone(ctx, tid); err != nil {
		return err
	} else if ms {
		// A milestone has one date, "date"; start and due name the same day.
		d, okDue := body["dueDate"]
		if !okDue {
			d, okDue = body["startDate"]
		}
		delete(body, "startDate")
		delete(body, "dueDate")
		if okDue {
			body["date"] = d
		}
	}
	links := body["_links"].(map[string]any)
	if w.Subject != "" {
		body["subject"] = keyedSubject(key, string(w.Subject))
	} else if cur == nil {
		s.problem(key, "manifest", "subject is required to create it")
	}
	if pid != 0 {
		links["project"] = hal.Ref(href("projects", pid))
	}
	if w.set["parent"] {
		switch par := string(w.Parent); {
		case par == "" || strings.EqualFold(par, "none"):
			links["parent"] = hal.Ref("")
		case s.planOf[par] != nil:
			pp := s.planOf[par]
			if pp.id == 0 {
				if pc, _, _ := s.match(par); pc != nil {
					links["parent"] = hal.Ref(href("work_packages", intOf(pc["id"])))
				} else {
					p.parent = par
				}
			} else {
				links["parent"] = hal.Ref(href("work_packages", pp.id))
			}
		default:
			if pc, _, _ := s.match(par); pc != nil {
				links["parent"] = hal.Ref(href("work_packages", intOf(pc["id"])))
			} else {
				s.problem(key, "manifest", "parent %q: no entry and no work package has this key", par)
			}
		}
	}
	if defs != nil {
		var specs []string
		names := make([]string, 0, len(w.Fields))
		for name := range w.Fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			specs = append(specs, name+"="+string(w.Fields[name]))
		}
		if err := s.e.applyFields(ctx, body, defs, specs, pid); err != nil {
			s.problem(key, "manifest", "%v", err)
			return nil
		}
	} else {
		p.item.Note = "validated when project " + p.ident + " exists"
	}

	if cur == nil {
		p.item.Action = "create"
		p.item.Subject = hal.String(body["subject"])
		p.body = body
		if pid != 0 {
			s.validateWP(ctx, p, fmt.Sprintf("/projects/%d/work_packages/form", pid), body)
		}
		if p.parent != "" {
			p.item.Note = joinNote(p.item.Note, "parent "+p.parent+" is created first")
		}
		return nil
	}

	owns := w.Owns
	if owns == nil {
		owns = defaultOwns
	}
	owned := map[string]bool{}
	for _, o := range owns {
		owned[strings.ToLower(o)] = true
	}
	changes, ignored := map[string]Change{}, map[string]Change{}
	patch := map[string]any{"_links": map[string]any{}}
	plinks := patch["_links"].(map[string]any)
	consider := func(own string, from, to any, show Change, set func()) {
		if norm(from) == norm(to) {
			return
		}
		if owned[strings.ToLower(own)] {
			changes[own] = show
			set()
		} else {
			ignored[own] = show
		}
	}
	for k, v := range body {
		if k == "_links" {
			continue
		}
		own := ownOf[k]
		label := own
		if own == "" {
			label = fieldLabel(defs, k)
			own = label
		}
		from, to := curValue(cur[k]), v
		if k == "estimatedTime" {
			from, to = hoursOf(cur[k]), hoursOf(v)
		}
		kk, vv := k, v
		consider(own, from, to, Change{From: display(cur[k]), To: display(v)}, func() { patch[kk] = vv })
		if label != own {
			if c, ok := changes[own]; ok {
				delete(changes, own)
				changes[label] = c
			}
		}
	}
	for k, v := range links {
		own := ownOf[k]
		if own == "" {
			own = fieldLabel(defs, k)
		}
		from := curLinks(cur, k)
		to := linkHrefs(v)
		show := Change{From: curLinkTitles(cur, k), To: manifestText(w, own)}
		kk, vv := k, v
		consider(own, strings.Join(from, ","), strings.Join(to, ","), show, func() { plinks[kk] = vv })
	}
	// A parent or version that exists only once this run creates it.
	for _, pend := range []struct {
		own, link string
		val       *string
	}{{"parent", "parent", &p.parent}, {"version", "targetVersions", &p.version}} {
		if *pend.val == "" {
			continue
		}
		show := Change{From: curLinkTitles(cur, pend.link), To: *pend.val}
		if owned[pend.own] {
			changes[pend.own] = show
		} else {
			ignored[pend.own] = show
			*pend.val = ""
		}
	}
	if adopted {
		p.item.Action = "adopt"
		p.item.Note = joinNote(p.item.Note, fmt.Sprintf("takes over replica #%d %q", p.id, p.item.Subject))
	}
	if len(changes) > 0 {
		p.item.Changes = changes
	}
	if len(ignored) > 0 {
		p.item.Ignored = ignored
	}
	if len(changes) == 0 && p.parent == "" && p.version == "" {
		p.item.Action = "unchanged"
		return nil
	}
	if !adopted {
		p.item.Action = "update"
	}
	if len(plinks) == 0 {
		delete(patch, "_links")
	}
	patch["lockVersion"] = p.lock
	p.body = patch
	s.validateWP(ctx, p, fmt.Sprintf("/work_packages/%d/form", p.id), patch)
	return nil
}

func (s *applyState) validateWP(ctx context.Context, p *wpPlan, path string, body map[string]any) {
	err := s.e.validate(ctx, path, body)
	if err == nil {
		return
	}
	links, _ := body["_links"].(map[string]any)
	_, moving := links["project"]
	var apiErr *client.APIError
	if moving && p.id != 0 && errors.As(err, &apiErr) {
		for i, d := range apiErr.Details {
			if strings.Contains(d, "not allowed to be") {
				apiErr.Details[i] = d + " Moving it to " + p.ident + ": its assignee and accountable must be members there (or own and change them in the manifest)."
			}
		}
	}
	s.serverProblem(string(p.entry.Key), err)
}

func (s *applyState) serverProblem(entry string, err error) {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && len(apiErr.Details) > 0 {
		for _, d := range apiErr.Details {
			s.problem(entry, "server", "%s", d)
		}
		return
	}
	s.problem(entry, "server", "%v", err)
}

// --- relations and prune ---------------------------------------------------

type relWrite struct {
	from, to string // keys
	lag      int
	update   int // relation id whose lag changes
}

func (s *applyState) idOf(key string) int {
	if p := s.planOf[key]; p != nil && p.id != 0 {
		return p.id
	}
	if wp, _, _ := s.match(key); wp != nil {
		return intOf(wp["id"])
	}
	return 0
}

func (s *applyState) known(key string) bool {
	if s.planOf[key] != nil {
		return true
	}
	wp, _, _ := s.match(key)
	return wp != nil
}

func (s *applyState) planRelations(ctx context.Context) error {
	for _, p := range s.plans {
		if len(p.entry.Follows) == 0 {
			continue
		}
		key := string(p.entry.Key)
		var existing []map[string]any
		if p.id != 0 {
			f := NewFilters().Add("involved", "=", p.id)
			items, _, err := s.e.C.Collect(ctx, "/relations", url.Values{"filters": {f.JSON()}}, 0)
			if err != nil {
				return err
			}
			existing = items
		}
		for _, f := range p.entry.Follows {
			to := string(f.Key)
			label := key + " follows " + to
			if f.Lag != 0 {
				label += fmt.Sprintf(" (lag %d)", f.Lag)
			}
			if !s.known(to) {
				s.problem(key, "manifest", "follows %q: no entry and no work package has this key", to)
				continue
			}
			item := PlanItem{Key: label, Action: "create"}
			if toID := s.idOf(to); p.id != 0 && toID != 0 {
				for _, r := range existing {
					from, dst := intOf(hal.IDFromHref(hal.Link(r, "from"))), intOf(hal.IDFromHref(hal.Link(r, "to")))
					typ := hal.String(r["type"])
					if (typ == "follows" && from == p.id && dst == toID) || (typ == "precedes" && from == toID && dst == p.id) {
						item.ID = intOf(r["id"])
						item.Action = "unchanged"
						if intOf(r["lag"]) != f.Lag {
							item.Action = "update"
							item.Changes = map[string]Change{"lag": {From: intOf(r["lag"]), To: f.Lag}}
						}
					}
				}
			}
			switch item.Action {
			case "create":
				s.relWrites = append(s.relWrites, relWrite{from: key, to: to, lag: f.Lag})
			case "update":
				s.relWrites = append(s.relWrites, relWrite{from: key, to: to, lag: f.Lag, update: item.ID})
			}
			s.res.Relations = append(s.res.Relations, item)
		}
	}
	return nil
}

type comWrite struct {
	key, ref, body string
}

// planComments adds the entries' comments whose ref no comment of the work
// package carries yet.
func (s *applyState) planComments(ctx context.Context) error {
	for _, p := range s.plans {
		if len(p.entry.Comments) == 0 {
			continue
		}
		key := string(p.entry.Key)
		var existing []string
		if p.id != 0 {
			acts, err := s.e.activities(ctx, p.id)
			if err != nil {
				return err
			}
			for _, a := range acts {
				if c := hal.String(a["comment"]); c != "" {
					existing = append(existing, c)
				}
			}
		}
		for _, c := range p.entry.Comments {
			ref := strings.TrimSpace(string(c.Ref))
			marks := []string{ref}
			for _, al := range c.Aliases {
				if a := strings.TrimSpace(string(al)); a != "" {
					marks = append(marks, a)
				}
			}
			found := false
			for _, e := range existing {
				for _, m := range marks {
					found = found || strings.Contains(e, m)
				}
			}
			if found {
				continue
			}
			s.res.Comments = append(s.res.Comments, PlanItem{Key: key, Action: "comment", ID: p.id, Note: ref})
			s.comWrites = append(s.comWrites, comWrite{key: key, ref: ref, body: string(c.Body)})
		}
	}
	return nil
}

type pruneWrite struct {
	id   int
	lock any
}

// planPrune closes the keyed work packages of the manifest's projects that
// are no longer in it.
func (s *applyState) planPrune(ctx context.Context, status string) error {
	sid, err := s.e.StatusID(ctx, status)
	if err != nil {
		return err
	}
	s.pruneSID = sid
	statuses, _, err := s.e.C.Collect(ctx, "/statuses", nil, 0)
	if err != nil {
		return err
	}
	closed := map[int]bool{}
	for _, st := range statuses {
		closed[intOf(st["id"])] = st["isClosed"] == true
	}
	own := map[int]bool{}
	for _, p := range s.m.Projects {
		if id := s.projects[string(p.Identifier)]; id != 0 {
			own[id] = true
		}
	}
	for _, w := range s.m.WPs {
		if id := s.projects[string(w.Project)]; id != 0 {
			own[id] = true
		}
	}
	// Only keys of the manifest's kind: "ENOGV8-" for ENOGV8-4298, so a
	// "[URGENT] …" subject is never taken for a key.
	spaces := map[string]bool{}
	for _, w := range s.m.WPs {
		if ns := keySpace(string(w.Key)); ns != "" {
			spaces[ns] = true
		}
	}
	keys := make([]string, 0, len(s.byKey))
	for k := range s.byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s.planOf[k] != nil || !spaces[keySpace(k)] {
			continue
		}
		for _, wp := range s.byKey[k] {
			if !own[intOf(hal.IDFromHref(hal.Link(wp, "project")))] || closed[intOf(hal.IDFromHref(hal.Link(wp, "status")))] {
				continue
			}
			id := intOf(wp["id"])
			item := PlanItem{Key: k, Action: "prune", ID: id, Subject: hal.String(wp["subject"]),
				Changes: map[string]Change{"status": {From: linkLabel(wp, "status"), To: status}}}
			body := map[string]any{"lockVersion": wp["lockVersion"], "_links": map[string]any{"status": hal.Ref(href("statuses", sid))}}
			if err := s.e.validate(ctx, fmt.Sprintf("/work_packages/%d/form", id), body); err != nil {
				s.serverProblem(k, err)
			}
			s.prunes = append(s.prunes, pruneWrite{id: id, lock: wp["lockVersion"]})
			s.res.WorkPackages = append(s.res.WorkPackages, item)
		}
	}
	return nil
}

// keySpace is the part of a key before its trailing number ("ENOGV8-" of
// "ENOGV8-4298"); "" when it does not end in one.
func keySpace(key string) string {
	i := len(key)
	for i > 0 && key[i-1] >= '0' && key[i-1] <= '9' {
		i--
	}
	if i == len(key) || i == 0 {
		return ""
	}
	return key[:i]
}

// --- execution -------------------------------------------------------------

func (s *applyState) wpQuery() url.Values {
	q := url.Values{}
	if !s.notify {
		q.Set("notify", "false")
	}
	return q
}

func (s *applyState) execute(ctx context.Context) error {
	// Projects, parents first: one listed later may be the parent.
	bodies := s.projBodies
	done := map[int]bool{}
	for len(done) < len(s.res.Projects) {
		progress := false
		for i := range s.res.Projects {
			it := &s.res.Projects[i]
			if done[i] {
				continue
			}
			mp := s.m.Projects[i]
			if par := string(mp.Parent); par != "" && s.projects[par] == 0 {
				continue
			}
			body := bodies[i]
			if par := string(mp.Parent); par != "" && (it.Action == "create" || hasChange(it, "parent")) {
				links, _ := body["_links"].(map[string]any)
				if links == nil {
					links = map[string]any{}
					body["_links"] = links
				}
				links["parent"] = hal.Ref(href("projects", s.projects[par]))
			}
			switch it.Action {
			case "create":
				res, err := s.e.C.Post(ctx, "/projects", body)
				if err != nil {
					return fmt.Errorf("project %s: %w", it.Key, err)
				}
				it.ID = intOf(res["id"])
				s.projects[it.Key] = it.ID
			case "update":
				if _, err := s.e.C.Patch(ctx, fmt.Sprintf("/projects/%d", it.ID), body); err != nil {
					return fmt.Errorf("project %s: %w", it.Key, err)
				}
			}
			done[i] = true
			progress = true
		}
		if !progress {
			return fmt.Errorf("projects: a parent cycle")
		}
	}
	for i, vw := range s.verWrites {
		it := &s.res.Versions[i]
		switch it.Action {
		case "create":
			vw.body["_links"] = map[string]any{"definingProject": hal.Ref(href("projects", s.projects[vw.ident]))}
			res, err := s.e.C.Post(ctx, "/versions", vw.body)
			if err != nil {
				return fmt.Errorf("version %s: %w", it.Key, err)
			}
			it.ID = intOf(res["id"])
		case "update":
			delete(vw.body, "name")
			if _, err := s.e.C.Patch(ctx, fmt.Sprintf("/versions/%d", vw.id), vw.body); err != nil {
				return fmt.Errorf("version %s: %w", it.Key, err)
			}
		}
	}
	// Work packages, parents first.
	written := map[string]bool{}
	for len(written) < len(s.plans) {
		progress := false
		for i, p := range s.plans {
			key := string(p.entry.Key)
			if written[key] {
				continue
			}
			if p.parent != "" && s.planOf[p.parent] != nil && !written[p.parent] {
				continue
			}
			if err := s.writeWP(ctx, p); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			p.item.ID = p.id
			s.res.WorkPackages[i] = *p.item
			written[key] = true
			progress = true
		}
		if !progress {
			return fmt.Errorf("work packages: a parent cycle")
		}
	}
	for _, r := range s.relWrites {
		from, to := s.idOf(r.from), s.idOf(r.to)
		if r.update != 0 {
			if _, err := s.e.C.Patch(ctx, fmt.Sprintf("/relations/%d", r.update), map[string]any{"lag": r.lag}); err != nil {
				return fmt.Errorf("%s follows %s: %w", r.from, r.to, err)
			}
			continue
		}
		body := map[string]any{"type": "follows", "_links": map[string]any{"to": hal.Ref(href("work_packages", to))}}
		if r.lag != 0 {
			body["lag"] = r.lag
		}
		if _, err := s.e.C.Post(ctx, fmt.Sprintf("/work_packages/%d/relations", from), body); err != nil {
			return fmt.Errorf("%s follows %s: %w", r.from, r.to, err)
		}
	}
	for _, cw := range s.comWrites {
		id := s.idOf(cw.key)
		text := "*" + cw.ref + "*"
		if b := strings.TrimSpace(cw.body); b != "" {
			text += "\n\n" + b
		}
		if _, err := s.e.C.JSON(ctx, "POST", fmt.Sprintf("/work_packages/%d/activities", id), s.wpQuery(), map[string]any{"comment": hal.Text(text)}); err != nil {
			return fmt.Errorf("%s: comment %q: %w", cw.key, cw.ref, err)
		}
	}
	for _, pw := range s.prunes {
		body := map[string]any{"lockVersion": pw.lock, "_links": map[string]any{"status": hal.Ref(href("statuses", s.pruneSID))}}
		if _, err := s.e.C.JSON(ctx, "PATCH", fmt.Sprintf("/work_packages/%d", pw.id), s.wpQuery(), body); err != nil {
			return fmt.Errorf("closing #%d: %w", pw.id, err)
		}
	}
	return nil
}

// writeWP creates or updates one work package, filling in what only exists
// now: its project, version and parent.
func (s *applyState) writeWP(ctx context.Context, p *wpPlan) error {
	if p.body == nil {
		return nil
	}
	if p.pid == 0 {
		// Its project was created by this run: plan it again, now that
		// the server can validate it.
		p.pid = s.projects[p.ident]
		p.item.Note = ""
		if err := s.planWP(ctx, p); err != nil {
			return err
		}
		if n := len(s.res.Problems); n > 0 {
			return fmt.Errorf("%s", s.res.Problems[n-1].Message)
		}
	}
	setLink := func(name string, v any) {
		links, _ := p.body["_links"].(map[string]any)
		if links == nil {
			links = map[string]any{}
			p.body["_links"] = links
		}
		links[name] = v
	}
	if p.parent != "" {
		setLink("parent", hal.Ref(href("work_packages", s.idOf(p.parent))))
	}
	if p.version != "" {
		vid, err := s.e.VersionID(ctx, p.pid, p.version)
		if err != nil {
			return err
		}
		setLink("targetVersions", []any{hal.Ref(href("versions", vid))})
	}
	if p.id == 0 {
		res, err := s.e.C.JSON(ctx, "POST", "/work_packages", s.wpQuery(), p.body)
		if err != nil {
			return err
		}
		p.id = intOf(res["id"])
		return nil
	}
	if links, _ := p.body["_links"].(map[string]any); links["project"] != nil {
		// OpenProject drags every descendant along: keep the children in
		// place; those in the manifest move through their own entries.
		levels, err := s.e.descendants(ctx, p.id)
		if err != nil {
			return err
		}
		var children []map[string]any
		if len(levels) > 0 {
			children = levels[0]
		}
		_, err = s.e.moveKeeping(ctx, p.id, p.body, s.wpQuery(), children)
		return err
	}
	path := fmt.Sprintf("/work_packages/%d", p.id)
	_, err := s.e.C.JSON(ctx, "PATCH", path, s.wpQuery(), p.body)
	if client.IsConflict(err) {
		fresh, gerr := s.e.C.Get(ctx, path, nil)
		if gerr != nil {
			return gerr
		}
		p.body["lockVersion"] = fresh["lockVersion"]
		_, err = s.e.C.JSON(ctx, "PATCH", path, s.wpQuery(), p.body)
	}
	return err
}

func hasChange(it *PlanItem, field string) bool {
	_, ok := it.Changes[field]
	return ok
}

// --- value helpers -----------------------------------------------------------

func yamlName(param string) string {
	switch param {
	case "start_date":
		return "start"
	case "due_date":
		return "due"
	}
	return param
}

func typeRef(typ scalar, tid int) string {
	if typ != "" {
		return string(typ)
	}
	if tid != 0 {
		return strconv.Itoa(tid)
	}
	return ""
}

func fieldLabel(defs map[string]fieldDef, key string) string {
	if d, ok := defs[key]; ok && d.Name != "" {
		return d.Name
	}
	return key
}

func manifestText(w *mWorkPack, own string) any {
	switch own {
	case "type":
		return string(w.Type)
	case "status":
		return string(w.Status)
	case "priority":
		return string(w.Priority)
	case "assignee":
		return string(w.Assignee)
	case "responsible":
		return string(w.Responsible)
	case "version":
		return string(w.Version)
	case "parent":
		return string(w.Parent)
	case "project":
		return string(w.Project)
	}
	for k, v := range w.Fields {
		if strings.EqualFold(k, own) {
			return string(v)
		}
	}
	return nil
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

func curStr(cur map[string]any, k string) any {
	if cur == nil {
		return nil
	}
	return cur[k]
}

func curRaw(cur map[string]any, k string) any {
	if cur == nil {
		return nil
	}
	if m, ok := cur[k].(map[string]any); ok {
		return m["raw"]
	}
	return cur[k]
}

func lastSeg(h string) string {
	if h == "" {
		return ""
	}
	return h[strings.LastIndex(h, "/")+1:]
}

func linkLabel(res map[string]any, name string) string {
	links, _ := res["_links"].(map[string]any)
	l, _ := links[name].(map[string]any)
	return firstNonEmpty(hal.String(l["title"]), hal.String(l["href"]))
}

// curLinks gives the hrefs of a link (one, or an array) of a work package.
func curLinks(cur map[string]any, name string) []string {
	links, _ := cur["_links"].(map[string]any)
	return linkHrefs(links[name])
}

func curLinkTitles(cur map[string]any, name string) any {
	links, _ := cur["_links"].(map[string]any)
	switch l := links[name].(type) {
	case map[string]any:
		return firstNonEmpty(hal.String(l["title"]), hal.String(l["href"]))
	case []any:
		var out []string
		for _, x := range l {
			if m, ok := x.(map[string]any); ok {
				out = append(out, firstNonEmpty(hal.String(m["title"]), hal.String(m["href"])))
			}
		}
		return strings.Join(out, ", ")
	}
	return nil
}

func linkHrefs(v any) []string {
	switch l := v.(type) {
	case map[string]any:
		if h := hal.String(l["href"]); h != "" {
			return []string{h}
		}
	case []any:
		var out []string
		for _, x := range l {
			out = append(out, linkHrefs(x)...)
		}
		sort.Strings(out)
		return out
	}
	return nil
}

// curValue reads a body field of a work package as the payload would carry it.
func curValue(v any) any {
	if m, ok := v.(map[string]any); ok {
		if raw, ok := m["raw"]; ok {
			return raw
		}
	}
	return v
}

func hoursOf(v any) any {
	h, err := hal.ParseHours(hal.String(v))
	if err != nil {
		return v
	}
	return h
}

// display is a value as the plan shows it.
func display(v any) any {
	if m, ok := v.(map[string]any); ok {
		if raw, ok := m["raw"]; ok {
			return raw
		}
	}
	return v
}

// norm makes two values comparable: Formattables by their raw text, numbers
// by their value, absent and empty alike.
func norm(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case map[string]any:
		if raw, ok := x["raw"]; ok {
			return strings.TrimRight(hal.String(raw), " \n")
		}
		if h, ok := x["href"]; ok {
			return hal.String(h)
		}
	case string:
		return strings.TrimRight(x, " \n")
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, norm(e))
		}
		return strings.Join(out, ",")
	}
	return fmt.Sprint(v)
}

// --- text output ---------------------------------------------------------------

func renderApply(w io.Writer, v any) error {
	r := v.(*ApplyResult)
	if r.DryRun {
		fmt.Fprintln(w, "Dry run, nothing written.")
	}
	if len(r.Problems) > 0 {
		fmt.Fprintf(w, "\n%d problem(s): apply would not write anything\n", len(r.Problems))
		for _, p := range r.Problems {
			fmt.Fprintf(w, "  %-20s %-8s %s\n", p.Entry, p.Kind, p.Message)
		}
	}
	for _, p := range r.Warnings {
		fmt.Fprintf(w, "  warning: %s: %s\n", p.Entry, p.Message)
	}
	section := func(title string, items []PlanItem) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(w, "\n%s\n", title)
		for _, it := range items {
			id := ""
			if it.ID != 0 {
				id = fmt.Sprintf(" #%d", it.ID)
			}
			fmt.Fprintf(w, "  %-9s %s%s", it.Action, it.Key, id)
			if it.Note != "" {
				fmt.Fprintf(w, "  (%s)", it.Note)
			}
			fmt.Fprintln(w)
			for _, k := range planKeys(it.Changes) {
				c := it.Changes[k]
				fmt.Fprintf(w, "            %s: %s → %s\n", k, planValue(c.From), planValue(c.To))
			}
			for _, k := range planKeys(it.Ignored) {
				c := it.Ignored[k]
				fmt.Fprintf(w, "            ignored, not owned: %s: %s → %s\n", k, planValue(c.From), planValue(c.To))
			}
		}
	}
	section("Projects", r.Projects)
	section("Versions", r.Versions)
	section("Work packages", r.WorkPackages)
	section("Relations", r.Relations)
	section("Comments", r.Comments)
	var parts []string
	for _, k := range planKeys(r.Summary) {
		parts = append(parts, fmt.Sprintf("%s %d", k, r.Summary[k]))
	}
	fmt.Fprintf(w, "\n%s\n", strings.Join(parts, ", "))
	return nil
}

func planKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func planValue(v any) string {
	s := hal.String(v)
	if s == "" {
		return "∅"
	}
	s = strings.ReplaceAll(s, "\n", "⏎")
	if len([]rune(s)) > 60 {
		s = string([]rune(s)[:57]) + "…"
	}
	return strconv.Quote(s)
}
