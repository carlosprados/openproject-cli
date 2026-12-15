package ops

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/carlosprados/openproject-cli/internal/client"
)

// moveServer fakes a tree in project Old (4): #1 with children #2 (version,
// category and an assignee that are not valid in Ops) and #3 (in project 5),
// and grandchild #4 below #2, a Milestone. Target Ops (6) has only Task and
// user 8. failMove makes the PATCH of #1 fail.
func moveServer(t *testing.T, failMove bool) (*Env, *[]string) {
	var mu sync.Mutex
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/hal+json")
		p := r.URL.Path
		empty := `{"total":0,"count":0,"_embedded":{"elements":[]}}`
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			writes = append(writes, fmt.Sprintf("PATCH %s?%s %s", p, r.URL.RawQuery, body))
			mu.Unlock()
			if p == "/api/v3/work_packages/1" {
				if failMove {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"_type":"Error","message":"Project is invalid."}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":1,"lockVersion":5,"_links":{"project":{"href":"/api/v3/projects/6","title":"Ops"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":99,"lockVersion":9}`))
			return
		}
		filters := r.URL.Query().Get("filters")
		switch {
		case p == "/api/v3/projects/OPS", p == "/api/v3/projects/6":
			_, _ = w.Write([]byte(`{"id":6,"identifier":"OPS","name":"Ops"}`))
		case p == "/api/v3/work_packages/1":
			_, _ = w.Write([]byte(`{"id":1,"subject":"Root","lockVersion":3,"_links":{"project":{"href":"/api/v3/projects/4","title":"Old"}}}`))
		case p == "/api/v3/work_packages/1/form":
			_, _ = w.Write([]byte(`{"_embedded":{"schema":{},"validationErrors":{}}}`))
		case p == "/api/v3/work_packages" && strings.Contains(filters, `"values":["1"]`):
			_, _ = w.Write([]byte(`{"total":2,"count":2,"_embedded":{"elements":[
				{"id":2,"subject":"Child","lockVersion":2,"_links":{"project":{"href":"/api/v3/projects/4","title":"Old"},
				 "type":{"href":"/api/v3/types/1","title":"Task"},"targetVersions":[{"href":"/api/v3/versions/9","title":"V9"}],
				 "category":{"href":"/api/v3/categories/3","title":"Backend"},"assignee":{"href":"/api/v3/users/7","title":"Ann"}}},
				{"id":3,"subject":"Elsewhere","lockVersion":1,"_links":{"project":{"href":"/api/v3/projects/5","title":"Third"},
				 "type":{"href":"/api/v3/types/1","title":"Task"},"assignee":{"href":"/api/v3/users/8","title":"Bo"}}}]}}`))
		case p == "/api/v3/work_packages" && strings.Contains(filters, `"values":["2","3"]`):
			_, _ = w.Write([]byte(`{"total":1,"count":1,"_embedded":{"elements":[
				{"id":4,"subject":"Grandchild","_links":{"project":{"href":"/api/v3/projects/4","title":"Old"},"type":{"href":"/api/v3/types/2","title":"Milestone"}}}]}}`))
		case p == "/api/v3/work_packages":
			_, _ = w.Write([]byte(empty))
		case p == "/api/v3/projects/6/types":
			_, _ = w.Write([]byte(`{"total":1,"count":1,"_embedded":{"elements":[{"id":1,"_links":{"self":{"href":"/api/v3/types/1"}}}]}}`))
		case p == "/api/v3/projects/6/available_assignees":
			_, _ = w.Write([]byte(`{"total":1,"count":1,"_embedded":{"elements":[{"id":8,"_links":{"self":{"href":"/api/v3/users/8"}}}]}}`))
		case p == "/api/v3/projects/6/versions":
			_, _ = w.Write([]byte(empty))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"_type":"Error","message":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return NewEnv(client.New(srv.URL, "k"), ""), &writes
}

func TestWPMoveNeedsAChoiceWhenItHasDescendants(t *testing.T) {
	env, writes := moveServer(t, false)
	_, err := wpMoveOp.Run(context.Background(), env, Args{"id": "1", "to": "OPS"})
	if err == nil || !strings.Contains(err.Error(), "3 descendants (2 direct children)") {
		t.Errorf("want a refusal naming the descendants, got %v", err)
	}
	if len(*writes) > 0 {
		t.Errorf("nothing must be written: %v", *writes)
	}
}

func TestWPMoveWithChildrenDryRunWarnsAndWritesNothing(t *testing.T) {
	env, writes := moveServer(t, false)
	env.DryRun = true
	res, err := wpMoveOp.Run(context.Background(), env, Args{"id": "1", "to": "OPS", "with_children": true})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(*List).Items[0]
	if m["to"] != "Ops" || m["from"] != "Old" || len(m["moved"].([]map[string]any)) != 3 {
		t.Errorf("plan: %v", m)
	}
	warn := strings.Join(m["warnings"].([]string), "\n")
	for _, want := range []string{`#2 Child: version "V9"`, `#2 Child: category "Backend"`, "#2 Child: assignee Ann", `#4 Grandchild: type "Milestone"`} {
		if !strings.Contains(warn, want) {
			t.Errorf("missing warning %q in:\n%s", want, warn)
		}
	}
	if strings.Contains(warn, "#3") {
		t.Errorf("#3 is fine in Ops:\n%s", warn)
	}
	if len(*writes) > 0 {
		t.Errorf("dry run wrote %v", *writes)
	}
}

func TestWPMoveKeepChildrenDetachesMovesAndAttachesBack(t *testing.T) {
	env, writes := moveServer(t, false)
	res, err := wpMoveOp.Run(context.Background(), env, Args{"id": "1", "to": "OPS", "keep_children": true, "notify": true})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(*List).Items[0]; m["to"] != "Ops" || len(m["kept"].([]map[string]any)) != 2 {
		t.Errorf("result: %v", m)
	}
	w := *writes
	if len(w) != 5 {
		t.Fatalf("want 2 detaches, the move and 2 attaches: %v", w)
	}
	for i, c := range []string{"2", "3"} {
		if !strings.HasPrefix(w[i], "PATCH /api/v3/work_packages/"+c+"?notify=false") || !strings.Contains(w[i], `"parent":{"href":null}`) {
			t.Errorf("detach #%s quietly: %s", c, w[i])
		}
		if !strings.HasPrefix(w[3+i], "PATCH /api/v3/work_packages/"+c+"?notify=false") ||
			!strings.Contains(w[3+i], `"parent":{"href":"/api/v3/work_packages/1"}`) || !strings.Contains(w[3+i], `"lockVersion":9`) {
			t.Errorf("attach #%s back with the lock version of the detach: %s", c, w[3+i])
		}
	}
	if !strings.HasPrefix(w[2], "PATCH /api/v3/work_packages/1? ") || !strings.Contains(w[2], `"project":{"href":"/api/v3/projects/6"}`) {
		t.Errorf("the move notifies (--notify) and sets the project: %s", w[2])
	}
}

func TestWPMoveKeepChildrenAttachesBackWhenTheMoveFails(t *testing.T) {
	env, writes := moveServer(t, true)
	_, err := wpMoveOp.Run(context.Background(), env, Args{"id": "1", "to": "OPS", "keep_children": true})
	if err == nil || !strings.Contains(err.Error(), "Project is invalid") {
		t.Errorf("want the server's error, got %v", err)
	}
	w := *writes
	if len(w) != 5 || !strings.Contains(w[4], `"parent":{"href":"/api/v3/work_packages/1"}`) {
		t.Errorf("children must be attached back: %v", w)
	}
}
