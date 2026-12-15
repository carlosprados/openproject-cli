package ops

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/carlosprados/openproject-cli/internal/client"
	"github.com/carlosprados/openproject-cli/internal/hal"
)

func init() { register(wpMoveOp) }

var wpMoveOp = &Op{
	Cmd:   []string{"wp", "move"},
	Short: "Move work packages to another project, with or without their children",
	Long: `Move a work package to another project. OpenProject moves all of its
descendants with it (children, grandchildren, even those that live in a
third project), so when it has any you must choose:

  --with-children   they all move too (what the server does)
  --keep-children   they stay where they are: the direct children are
                    detached, the work package moves, and they are attached
                    back, so the hierarchy survives across projects

The move itself goes through the server's form first, like 'wp update': a
type not enabled in the target, a version it cannot see or an assignee who
is not a member there fails before anything is written. Fix them in the
same call with --type, --version, --category, --assignee or --responsible.

The server checks none of that for the descendants that move along: it
silently clears versions the target cannot see and categories (they belong
to the old project), and keeps types not enabled there and assignees who
are not members. Each of those is reported as a warning; --dry-run lists
the descendants that would move and every warning without writing.

Notifications follow --notify for the moved work package; detaching and
attaching children back never notifies.`,
	Example: `  opcli wp move 42 --to OPS --dry-run
  opcli wp move 42 --to OPS --with-children
  opcli wp move 42 43 --to OPS --keep-children --version none
  opcli wp move 42 --to OPS --type Task --assignee none --notify=false`,
	Params: []Param{
		{Name: "id", Kind: String, Required: true, Positional: true, Rest: true, Desc: "Work package id, or several (42 43) to move each"},
		{Name: "to", Kind: String, Required: true, Desc: "Target project (id, identifier or name)"},
		{Name: "with_children", Kind: Bool, Desc: "Move its descendants too (required when it has any, unless --keep-children)"},
		{Name: "keep_children", Kind: Bool, Desc: "Leave its children where they are, still attached to it"},
		{Name: "type", Kind: String, Short: "t", Desc: "Also set the type (one enabled in the target)"},
		{Name: "version", Kind: String, Desc: "Also set the version: a version of the target, or 'none'"},
		{Name: "category", Kind: String, Desc: "Also set the category: one of the target, or 'none'"},
		{Name: "assignee", Kind: String, Short: "a", Desc: "Also set the assignee: me, none, or login/email/name/id"},
		{Name: "responsible", Kind: String, Desc: "Also set the accountable: me, none, or login/email/name/id"},
		{Name: "notify", Kind: Bool, Default: true, Desc: "Send email notifications for the move"},
	},
	Safety: Write,
	Columns: []Column{
		{Header: "ID", Key: "id"},
		{Header: "SUBJECT", Key: "subject"},
		{Header: "FROM", Key: "from"},
		{Header: "TO", Key: "to"},
		{Header: "MOVED", Key: "moved", Fmt: countOf},
		{Header: "KEPT", Key: "kept", Fmt: countOf},
		{Header: "WARNINGS", Key: "warnings", Fmt: countOf},
	},
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		if a.Bool("with_children") && a.Bool("keep_children") {
			return nil, fmt.Errorf("--with-children and --keep-children exclude each other")
		}
		ids, err := e.workPackages(ctx, a.String("id"))
		if err != nil {
			return nil, err
		}
		tid, err := e.ProjectID(ctx, a.String("to"))
		if err != nil {
			return nil, err
		}
		var out []map[string]any
		for _, id := range ids {
			m, err := e.moveOne(ctx, a, id, tid)
			if err != nil {
				return nil, fmt.Errorf("#%d: %w%s", id, err, movedSoFar(out))
			}
			out = append(out, m)
		}
		return NewList(out, len(out)), nil
	},
}

func countOf(v any) string {
	if l, ok := v.([]map[string]any); ok {
		return fmt.Sprint(len(l))
	}
	if l, ok := v.([]string); ok {
		return fmt.Sprint(len(l))
	}
	return "0"
}

func movedSoFar(done []map[string]any) string {
	if len(done) == 0 {
		return ""
	}
	ids := make([]string, len(done))
	for i, m := range done {
		ids[i] = fmt.Sprintf("#%v", m["id"])
	}
	return " (already moved: " + strings.Join(ids, ", ") + ")"
}

// moveOne moves one work package to project tid and reports what went along.
func (e *Env) moveOne(ctx context.Context, a Args, id, tid int) (map[string]any, error) {
	path := fmt.Sprintf("/work_packages/%d", id)
	cur, err := e.C.Get(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"id": id, "subject": cur["subject"],
		"from": linkTitle(cur, "project"), "moved": []map[string]any{}, "kept": []map[string]any{}, "warnings": []string{},
	}
	if e.DryRun {
		out["dryRun"] = true
	}
	if intOf(hal.IDFromHref(hal.Link(cur, "project"))) == tid {
		out["to"] = out["from"]
		out["unchanged"] = true
		return out, nil
	}
	levels, err := e.descendants(ctx, id)
	if err != nil {
		return nil, err
	}
	var all []map[string]any
	for _, l := range levels {
		all = append(all, l...)
	}
	keep := a.Bool("keep_children")
	if len(all) > 0 && !keep && !a.Bool("with_children") {
		return nil, fmt.Errorf("it has %d descendants (%d direct children), and OpenProject moves them all with it: pass --with-children to move them too, or --keep-children to leave them where they are", len(all), len(levels[0]))
	}

	body, err := e.wpPayload(ctx, a, tid)
	if err != nil {
		return nil, err
	}
	body["_links"].(map[string]any)["project"] = hal.Ref(href("projects", tid))
	body["lockVersion"] = cur["lockVersion"]
	if err := e.validate(ctx, path+"/form", body); err != nil {
		return nil, err
	}

	var kept []map[string]any
	if keep && len(levels) > 0 {
		kept = levels[0]
		out["kept"] = briefWPs(kept, false)
	} else if len(all) > 0 {
		out["moved"] = briefWPs(all, true)
		w, err := e.moveWarnings(ctx, tid, all)
		if err != nil {
			return nil, err
		}
		out["warnings"] = w
	}
	if e.DryRun {
		tgt, err := e.C.Get(ctx, fmt.Sprintf("/projects/%d", tid), nil)
		if err != nil {
			return nil, err
		}
		out["to"] = tgt["name"]
		return out, nil
	}
	q := url.Values{}
	if !a.Bool("notify") {
		q.Set("notify", "false")
	}
	res, err := e.moveKeeping(ctx, id, body, q, kept)
	if err != nil {
		return nil, err
	}
	out["to"] = linkTitle(res, "project")
	return out, nil
}

// moveKeeping PATCHes work package id with body; the children in keep are
// detached first and attached back afterwards (also when the move fails),
// so that the server does not drag them along.
func (e *Env) moveKeeping(ctx context.Context, id int, body map[string]any, q url.Values, keep []map[string]any) (map[string]any, error) {
	quiet := url.Values{"notify": {"false"}}
	parent := hal.Ref(href("work_packages", id))
	var detached []map[string]any
	reattach := func() error {
		var failed []string
		for _, c := range detached {
			cid := intOf(c["id"])
			b := map[string]any{"lockVersion": c["lockVersion"], "_links": map[string]any{"parent": parent}}
			if _, err := e.C.JSON(ctx, "PATCH", fmt.Sprintf("/work_packages/%d", cid), quiet, b); err != nil {
				failed = append(failed, fmt.Sprintf("#%d (%v)", cid, err))
			}
		}
		if len(failed) > 0 {
			return fmt.Errorf("could not attach back to #%d: %s; fix it with 'opcli wp update <child> --parent %d'", id, strings.Join(failed, ", "), id)
		}
		return nil
	}
	for _, c := range keep {
		cid := intOf(c["id"])
		b := map[string]any{"lockVersion": c["lockVersion"], "_links": map[string]any{"parent": hal.Ref("")}}
		res, err := e.C.JSON(ctx, "PATCH", fmt.Sprintf("/work_packages/%d", cid), quiet, b)
		if err != nil {
			if rerr := reattach(); rerr != nil {
				return nil, fmt.Errorf("detaching #%d: %w; %v", cid, err, rerr)
			}
			return nil, fmt.Errorf("detaching #%d: %w (nothing moved)", cid, err)
		}
		detached = append(detached, map[string]any{"id": cid, "lockVersion": res["lockVersion"]})
	}
	path := fmt.Sprintf("/work_packages/%d", id)
	var res map[string]any
	var err error
	for attempt := 0; ; attempt++ {
		if attempt > 0 || len(detached) > 0 {
			// Detaching children reschedules the parent: its lock version moved.
			fresh, gerr := e.C.Get(ctx, path, nil)
			if gerr != nil {
				err = gerr
				break
			}
			body["lockVersion"] = fresh["lockVersion"]
		}
		res, err = e.C.JSON(ctx, "PATCH", path, q, body)
		if !client.IsConflict(err) || attempt > 0 {
			break
		}
	}
	rerr := reattach()
	if err != nil {
		if rerr != nil {
			return nil, fmt.Errorf("%w; %v", err, rerr)
		}
		return nil, err
	}
	if rerr != nil {
		return nil, fmt.Errorf("moved, but %v", rerr)
	}
	return res, nil
}

// descendants returns the work packages below id, level by level, from any
// project and in any status.
func (e *Env) descendants(ctx context.Context, id int) ([][]map[string]any, error) {
	var levels [][]map[string]any
	seen := map[int]bool{id: true}
	parents := []any{id}
	for len(parents) > 0 {
		f := NewFilters().Add("status", "*").Add("parent", "=", parents...)
		items, _, err := e.C.Collect(ctx, "/work_packages", url.Values{"filters": {f.JSON()}}, 0)
		if err != nil {
			return nil, err
		}
		var level []map[string]any
		parents = nil
		for _, it := range items {
			cid := intOf(it["id"])
			if seen[cid] {
				continue
			}
			seen[cid] = true
			level = append(level, it)
			parents = append(parents, cid)
		}
		if len(level) > 0 {
			levels = append(levels, level)
		}
	}
	return levels, nil
}

// moveWarnings names what the server changes or leaves inconsistent in the
// descendants that move to project tid without validating them.
func (e *Env) moveWarnings(ctx context.Context, tid int, wps []map[string]any) ([]string, error) {
	tgt, err := e.C.Get(ctx, fmt.Sprintf("/projects/%d", tid), nil)
	if err != nil {
		return nil, err
	}
	name := hal.String(tgt["name"])
	set := func(path string) (map[string]bool, error) {
		items, _, err := e.C.Collect(ctx, fmt.Sprintf("/projects/%d/%s", tid, path), nil, 0)
		if err != nil {
			return nil, err
		}
		s := map[string]bool{}
		for _, it := range items {
			s[hal.Link(it, "self")] = true
		}
		return s, nil
	}
	types, err := set("types")
	if err != nil {
		return nil, err
	}
	versions, err := set("versions")
	if err != nil {
		return nil, err
	}
	users, err := set("available_assignees")
	if err != nil {
		return nil, err
	}
	var w []string
	for _, wp := range wps {
		who := fmt.Sprintf("#%v %s", wp["id"], hal.String(wp["subject"]))
		if h := hal.Link(wp, "type"); h != "" && !types[h] {
			w = append(w, fmt.Sprintf("%s: type %q is not enabled in %s; it keeps it", who, linkTitle(wp, "type"), name))
		}
		for _, v := range linkRefs(wp, "targetVersions") {
			if !versions[hal.String(v["href"])] {
				w = append(w, fmt.Sprintf("%s: version %q is not available in %s; it is cleared", who, hal.String(v["title"]), name))
			}
		}
		if hal.Link(wp, "category") != "" {
			w = append(w, fmt.Sprintf("%s: category %q belongs to the old project; it is cleared", who, linkTitle(wp, "category")))
		}
		for _, role := range []string{"assignee", "responsible"} {
			if h := hal.Link(wp, role); h != "" && !users[h] {
				w = append(w, fmt.Sprintf("%s: %s %s is not an assignable member of %s; it keeps them", who, role, linkTitle(wp, role), name))
			}
		}
	}
	return w, nil
}

func briefWPs(wps []map[string]any, withProject bool) []map[string]any {
	out := make([]map[string]any, len(wps))
	for i, wp := range wps {
		b := map[string]any{"id": intOf(wp["id"]), "subject": wp["subject"]}
		if withProject {
			b["from"] = linkTitle(wp, "project")
		} else {
			b["project"] = linkTitle(wp, "project")
		}
		out[i] = b
	}
	return out
}

// linkRefs returns the link objects of a link array, titles included.
func linkRefs(res map[string]any, name string) []map[string]any {
	links, _ := res["_links"].(map[string]any)
	raw, _ := links[name].([]any)
	var out []map[string]any
	for _, v := range raw {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
