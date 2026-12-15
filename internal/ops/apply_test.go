package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/carlosprados/openproject-cli/internal/client"
)

// applyServer fakes the parts of OpenProject that apply reads: project DEMO
// (4) with keyed work package #10 "[K-1] …" and #11 "[URGENT] …" (not a
// key of the manifest's kind), project OLD (5) with replicas "[J-7]" and
// two "[J-8]", types Task, Milestone and Bug (Bug not enabled in DEMO).
func applyServer(t *testing.T) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var writes []string
	next := 100
	schema := `{"_embedded":{"schema":{
		"subject":{"type":"String","name":"Subject","writable":true,"required":true},
		"customField9":{"type":"String","name":"Key","writable":true}},
		"validationErrors":{}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/hal+json")
		p := r.URL.Path
		if r.Method != http.MethodGet && !strings.HasSuffix(p, "/form") {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			writes = append(writes, fmt.Sprintf("%s %s?%s %s", r.Method, p, r.URL.RawQuery, body))
			next++
			id := next
			mu.Unlock()
			fmt.Fprintf(w, `{"id":%d}`, id)
			return
		}
		switch {
		case strings.HasSuffix(p, "/form"):
			_, _ = w.Write([]byte(schema))
		case p == "/api/v3/work_packages" && strings.Contains(r.URL.Query().Get("filters"), `"parent":{"operator":"=","values":["20"]}`):
			// the replica #20 has a child of the team's, not in the manifest
			_, _ = w.Write([]byte(`{"total":1,"count":1,"_embedded":{"elements":[
				{"id":25,"subject":"Team sub-task","lockVersion":2,"_links":{"project":{"href":"/api/v3/projects/5"}}}]}}`))
		case p == "/api/v3/work_packages/10/activities":
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[
				{"id":1,"comment":{"format":"markdown","raw":"*Jira K-1 · comment 1*\n\nold"}},
				{"id":2,"comment":{"format":"markdown","raw":"**JIRAUSER1** · 2026-10-01 09:15 (Jira)\n\ncopied"}}]}}`))
		case p == "/api/v3/work_packages/20":
			_, _ = w.Write([]byte(`{"id":20,"lockVersion":4}`))
		case p == "/api/v3/projects/DEMO":
			_, _ = w.Write([]byte(`{"id":4,"identifier":"DEMO","name":"Demo","_links":{"status":{"href":"/api/v3/project_statuses/on_track"}}}`))
		case p == "/api/v3/projects/OLD":
			_, _ = w.Write([]byte(`{"id":5,"identifier":"OLD","name":"Old"}`))
		case p == "/api/v3/projects/ROOT":
			_, _ = w.Write([]byte(`{"id":3,"identifier":"ROOT","name":"Root"}`))
		case p == "/api/v3/projects/3/work_packages":
			// ROOT's collection includes its subproject DEMO's work packages
			_, _ = w.Write([]byte(`{"total":1,"count":1,"_embedded":{"elements":[
				{"id":10,"subject":"[K-1] Old title","_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/4"}}}]}}`))
		case p == "/api/v3/types":
			_, _ = w.Write([]byte(`{"total":3,"count":3,"_embedded":{"elements":[
				{"id":1,"name":"Task","isDefault":true},{"id":2,"name":"Milestone","isDefault":true,"isMilestone":true},{"id":3,"name":"Bug"}]}}`))
		case p == "/api/v3/statuses":
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[{"id":1,"name":"New"},{"id":2,"name":"Doing"}]}}`))
		case p == "/api/v3/projects/4/types":
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[{"id":1,"name":"Task"},{"id":2,"name":"Milestone"}]}}`))
		case p == "/api/v3/projects/4/work_packages":
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[
				{"id":11,"subject":"[URGENT] Fix login","lockVersion":1,
				 "_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/4"},"status":{"href":"/api/v3/statuses/1","title":"New"}}},
				{"id":10,"subject":"[K-1] Old title","lockVersion":1,"description":{"raw":"Same text"},
				 "_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/4"},"status":{"href":"/api/v3/statuses/1","title":"New"}}}]}}`))
		case p == "/api/v3/projects/5/work_packages":
			_, _ = w.Write([]byte(`{"total":3,"count":3,"_embedded":{"elements":[
				{"id":20,"subject":"[J-7] Replica","lockVersion":3,"_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/5","title":"Old"}}},
				{"id":21,"subject":"[J-8] One","lockVersion":1,"_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/5"}}},
				{"id":22,"subject":"[J-8] Two","lockVersion":1,"_links":{"type":{"href":"/api/v3/types/1"},"project":{"href":"/api/v3/projects/5"}}}]}}`))
		case strings.HasPrefix(p, "/api/v3/projects/") && strings.HasSuffix(p, "/types"):
			// projects this run creates get the types active in new projects
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[{"id":1,"name":"Task"},{"id":2,"name":"Milestone"}]}}`))
		case p == "/api/v3/relations", strings.HasSuffix(p, "/versions"), strings.HasSuffix(p, "/work_packages"):
			_, _ = w.Write([]byte(`{"total":0,"count":0,"_embedded":{"elements":[]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"_type":"Error","message":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &writes
}

const applyBase = `adopt_from: [OLD]
work_packages:
  - key: K-1
    project: DEMO
    subject: New title
    description: |
      Same text
    status: Doing
  - key: J-7
    project: DEMO
    subject: Replica
  - key: N-1
    project: DEMO
    type: Task
    subject: Fresh
    parent: K-1
    follows: [{key: K-1, lag: 2}]
  - key: M-1
    project: DEMO
    type: Milestone
    subject: Go live
    due: 2026-12-01
`

const applyBroken = `  - key: J-8
    project: DEMO
    subject: Ambiguous
  - key: B-1
    project: DEMO
    type: Bug
    subject: Not enabled
`

func runApplyFile(t *testing.T, env *Env, manifest string, a Args) (*ApplyResult, error) {
	path := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if a == nil {
		a = Args{}
	}
	a["file"] = path
	res, err := applyOp.Run(context.Background(), env, a)
	if err != nil {
		return nil, err
	}
	return res.(*ApplyResult), nil
}

func planByKey(r *ApplyResult) map[string]PlanItem {
	out := map[string]PlanItem{}
	for _, it := range r.WorkPackages {
		out[it.Key] = it
	}
	return out
}

func TestApplyDryRunPlansEverythingAndWritesNothing(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	env.DryRun = true
	env.C.DryRun = &client.Recorder{}
	r, err := runApplyFile(t, env, applyBase+applyBroken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(*writes) > 0 || len(env.C.DryRun.Requests) > 0 {
		t.Fatalf("a dry run wrote: %v %v", *writes, env.C.DryRun.Requests)
	}
	plan := planByKey(r)

	k1 := plan["K-1"]
	if k1.Action != "update" || k1.ID != 10 || k1.Changes["subject"].To != "[K-1] New title" {
		t.Errorf("K-1: %+v", k1)
	}
	if _, ok := k1.Changes["description"]; ok {
		t.Errorf("K-1: the same description with a trailing newline is not a change: %+v", k1.Changes)
	}
	if _, ok := k1.Ignored["status"]; !ok {
		t.Errorf("K-1: status is not owned by default, so it must be ignored: %+v", k1)
	}
	j7 := plan["J-7"]
	if j7.Action != "adopt" || j7.ID != 20 || j7.Changes["project"].To != "DEMO" || len(j7.Changes) != 1 {
		t.Errorf("J-7 must adopt the replica #20 and move it, its subject already right: %+v", j7)
	}
	if plan["N-1"].Action != "create" || plan["M-1"].Action != "create" {
		t.Errorf("N-1, M-1: %+v %+v", plan["N-1"], plan["M-1"])
	}
	if len(r.Relations) != 1 || r.Relations[0].Action != "create" || r.Relations[0].Key != "N-1 follows K-1 (lag 2)" {
		t.Errorf("relations: %+v", r.Relations)
	}

	var problems []string
	for _, p := range r.Problems {
		problems = append(problems, p.Entry+" "+p.Kind+" "+p.Message)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{"J-8 server 2 replicas start with [J-8]: #21", "B-1 web type Bug is not enabled in project DEMO"} {
		if !strings.Contains(all, want) {
			t.Errorf("problems lack %q:\n%s", want, all)
		}
	}
	if len(r.Problems) != 2 {
		t.Errorf("want 2 problems, got:\n%s", all)
	}
}

func TestApplyRefusesToWriteWithProblems(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	_, err := runApplyFile(t, env, applyBase+applyBroken, nil)
	if err == nil || !strings.Contains(err.Error(), "2 problem(s), nothing was written") {
		t.Fatalf("err = %v", err)
	}
	if len(*writes) > 0 {
		t.Fatalf("wrote despite problems: %v", *writes)
	}
}

func TestApplyWritesOwnedChangesOnly(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	r, err := runApplyFile(t, env, applyBase, nil)
	if err != nil {
		t.Fatal(err)
	}
	find := func(prefix string) map[string]any {
		for _, w := range *writes {
			if strings.HasPrefix(w, prefix) {
				_, body, _ := strings.Cut(w, " {")
				var m map[string]any
				if err := json.Unmarshal([]byte("{"+body), &m); err != nil {
					t.Fatalf("%s: %v", w, err)
				}
				if strings.HasPrefix(prefix, "PATCH /api/v3/work_packages/") && !strings.Contains(w, "notify=false") {
					t.Errorf("%s: notifications must be off by default", w)
				}
				return m
			}
		}
		t.Fatalf("no write %q in %v", prefix, *writes)
		return nil
	}
	k1 := find("PATCH /api/v3/work_packages/10?")
	if k1["subject"] != "[K-1] New title" || k1["lockVersion"] != float64(1) || k1["_links"] != nil || k1["description"] != nil {
		t.Errorf("K-1 must send only the subject: %v", k1)
	}
	j7 := find("PATCH /api/v3/work_packages/20?")
	links, _ := j7["_links"].(map[string]any)
	if links == nil || fmt.Sprint(links["project"]) != "map[href:/api/v3/projects/4]" {
		t.Errorf("J-7 adoption must move the replica: %v", j7)
	}
	if j7["subject"] != nil {
		t.Errorf("J-7: the replica's subject already is \"[J-7] Replica\": %v", j7)
	}
	if j7["lockVersion"] != float64(4) {
		t.Errorf("J-7: detaching its child changes its lock version, refetch it: %v", j7)
	}
	// Its child #25 is not in the manifest: it stays in OLD, still attached.
	var seq []string
	for _, w := range *writes {
		if strings.Contains(w, "/work_packages/25?") || strings.Contains(w, "/work_packages/20?") {
			seq = append(seq, w)
		}
	}
	if len(seq) != 3 || !strings.Contains(seq[0], "/25?") || !strings.Contains(seq[0], `"parent":{"href":null}`) ||
		!strings.Contains(seq[1], "/20?") ||
		!strings.Contains(seq[2], "/25?") || !strings.Contains(seq[2], `"parent":{"href":"/api/v3/work_packages/20"}`) {
		t.Errorf("moving J-7 must detach #25, move, attach it back: %v", seq)
	}
	var n1, m1 map[string]any
	for _, w := range *writes {
		if !strings.HasPrefix(w, "POST /api/v3/work_packages?") {
			continue
		}
		_, body, _ := strings.Cut(w, " {")
		var m map[string]any
		_ = json.Unmarshal([]byte("{"+body), &m)
		if !strings.Contains(w, "notify=false") {
			t.Errorf("%s: notifications must be off by default", w)
		}
		switch m["subject"] {
		case "[N-1] Fresh":
			n1 = m
		case "[M-1] Go live":
			m1 = m
		}
	}
	if n1 == nil || fmt.Sprint(n1["_links"].(map[string]any)["parent"]) != "map[href:/api/v3/work_packages/10]" {
		t.Errorf("N-1 must be created under #10 with its key: %v", n1)
	}
	if m1 == nil || m1["date"] != "2026-12-01" || m1["dueDate"] != nil {
		t.Errorf("a milestone has one date, sent as date: %v", m1)
	}
	rel := find("POST /api/v3/work_packages/")
	if rel["type"] != "follows" || rel["lag"] != float64(2) {
		t.Errorf("relation: %v", rel)
	}
	if r.Summary["create"] != 3 || r.Summary["update"] != 1 || r.Summary["adopt"] != 1 {
		t.Errorf("summary: %v", r.Summary)
	}
}

func TestApplyLeavesMatchingEntriesAlone(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	r, err := runApplyFile(t, env, `work_packages:
  - key: K-1
    project: DEMO
    subject: Old title
    description: Same text
    owns: [subject, description]
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(*writes) > 0 || r.WorkPackages[0].Action != "unchanged" {
		t.Fatalf("a manifest that matches must write nothing: %v %+v", *writes, r.WorkPackages)
	}
}

func TestApplyManifestChecks(t *testing.T) {
	srv, _ := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	env.DryRun = true
	r, err := runApplyFile(t, env, `key_field: Key
work_packages:
  - key: A
    project: DEMO
    subjet: typo
  - key: A
    project: DEMO
  - key: bad key
    project: DEMO
`, Args{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range r.Problems {
		got = append(got, p.Message)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{`unknown key "subjet"`, "key listed twice", "cannot contain spaces"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0].Message, "key_field is ignored") {
		t.Errorf("key_field is a warning now: %+v", r.Warnings)
	}
}

func TestApplyCreatesProjectsThenTheirWorkPackages(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	manifest := `projects:
  - identifier: CHILD
    name: Child
    parent: NEWP
    versions: [{name: Phase 1, end: 2027-01-31}]
  - identifier: NEWP
    name: New project
    parent: DEMO
work_packages:
  - key: C-1
    project: CHILD
    type: Bug
    subject: In the new project
    version: Phase 1
`
	env.DryRun = true
	r, err := runApplyFile(t, env, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Problems) != 0 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0].Message, "type Bug is not active in new projects") {
		t.Fatalf("a type new projects lack is a warning, not a problem: %+v %+v", r.Problems, r.Warnings)
	}
	if r.Projects[0].Action != "create" || r.Versions[0].Action != "create" || r.WorkPackages[0].Note != "validated when project CHILD exists" {
		t.Fatalf("plan: %+v %+v %+v", r.Projects, r.Versions, r.WorkPackages)
	}

	env.DryRun = false
	_, err = runApplyFile(t, env, manifest, nil)
	// CHILD only gets Task and Milestone: the Bug is caught once it exists.
	if err == nil || !strings.Contains(err.Error(), "type Bug is not enabled in project CHILD") {
		t.Fatalf("err = %v", err)
	}
	var order []string
	for _, w := range *writes {
		f := strings.Fields(w)
		order = append(order, f[0]+" "+strings.Split(f[1], "?")[0])
	}
	got := strings.Join(order, ", ")
	if want := "POST /api/v3/projects, POST /api/v3/projects, POST /api/v3/versions"; got != want {
		t.Fatalf("writes: %s, want %s (parent NEWP first, then CHILD, its version, and no work package)", got, want)
	}
	if !strings.Contains((*writes)[1], `"parent":{"href":"/api/v3/projects/101"}`) {
		t.Errorf("CHILD must hang from the NEWP just created: %s", (*writes)[1])
	}
}

func TestApplyPruneClosesKeyedWorkPackagesNoLongerListed(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	// K-1 is gone from the manifest; K-2 is new; "[URGENT] Fix login" is not
	// a key of the manifest's kind (K-) and must be left alone.
	r, err := runApplyFile(t, env, `work_packages:
  - key: K-2
    project: DEMO
    subject: Next
`, Args{"prune": "Doing"})
	if err != nil {
		t.Fatal(err)
	}
	plan := planByKey(r)
	if len(r.WorkPackages) != 2 || plan["K-1"].Action != "prune" || plan["K-1"].ID != 10 || plan["K-2"].Action != "create" {
		t.Fatalf("plan: %+v", r.WorkPackages)
	}
	var patches []string
	for _, w := range *writes {
		if strings.HasPrefix(w, "PATCH ") {
			patches = append(patches, w)
		}
	}
	if len(patches) != 1 || !strings.HasPrefix(patches[0], "PATCH /api/v3/work_packages/10?notify=false") ||
		!strings.Contains(patches[0], `"status":{"href":"/api/v3/statuses/2"}`) {
		t.Fatalf("writes: %v", *writes)
	}
}

func TestApplyKeyHelpers(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"K-1", "Design"}:             "[K-1] Design",
		{"K-1", "[K-1] Design"}:       "[K-1] Design",
		{"K-1", "  [K-1]   Design  "}: "[K-1] Design",
		{"K-1", "[K-2] Design"}:       "[K-1] [K-2] Design",
	} {
		if got := keyedSubject(in[0], in[1]); got != want {
			t.Errorf("keyedSubject(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
	for in, want := range map[string]string{"ENOGV8-4298": "ENOGV8-", "WEB.12": "WEB.", "URGENT": "", "42": "", "K-1": "K-"} {
		if got := keySpace(in); got != want {
			t.Errorf("keySpace(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestApplyAdoptFromParentDoesNotTakeTheManifestsOwn(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	r, err := runApplyFile(t, env, `adopt_from: [ROOT]
work_packages:
  - key: K-1
    project: DEMO
    subject: Old title
    description: Same text
    owns: [subject, description]
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if it := r.WorkPackages[0]; it.Action != "unchanged" || it.Note != "" || len(*writes) > 0 {
		t.Fatalf("#10 lives in a manifest project, not a replica: %+v %v", it, *writes)
	}
}

func TestApplyAddsOnlyMissingComments(t *testing.T) {
	srv, writes := applyServer(t)
	env := NewEnv(client.New(srv.URL, "k"), "")
	manifest := strings.Replace(applyBase, "    status: Doing\n", `    status: Doing
    comments:
      - ref: Jira K-1 · comment 1
        body: already there
      - ref: Jira K-1 · comment 2
        aliases: ["2026-10-01 09:15 (Jira)"]
        body: copied by the old tool
      - ref: Jira K-1 · comment 3
        body: new one
`, 1)
	r, err := runApplyFile(t, env, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Comments) != 1 || r.Comments[0].Note != "Jira K-1 · comment 3" || r.Summary["comment"] != 1 {
		t.Errorf("plan: %+v %v", r.Comments, r.Summary)
	}
	var posts []string
	for _, w := range *writes {
		if strings.Contains(w, "/activities") {
			posts = append(posts, w)
		}
	}
	if len(posts) != 1 || !strings.HasPrefix(posts[0], "POST /api/v3/work_packages/10/activities?notify=false ") ||
		!strings.Contains(posts[0], `"raw":"*Jira K-1 · comment 3*\n\nnew one"`) {
		t.Errorf("one quiet comment with its ref first: %v", posts)
	}

	bad := strings.Replace(applyBase, "    status: Doing\n", "    status: Doing\n    comments: [{body: no ref}]\n", 1)
	if _, err := runApplyFile(t, env, bad, Args{}); err == nil || !strings.Contains(err.Error(), "comments[0]: ref is required") {
		t.Errorf("a comment without ref: %v", err)
	}
}
