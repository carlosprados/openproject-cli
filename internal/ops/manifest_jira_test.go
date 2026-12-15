package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two objects one after another, as a loop over 'jira8 issue view' writes them.
const jiraIssues = `{"key":"K-1","url":"https://jira.example.test/browse/K-1","fields":{
  "summary":"Epic ","issuetype":{"name":"Epic"},"status":{"name":"In Progress"},"project":{"key":"K"},
  "assignee":{"name":"jdoe","emailAddress":"jdoe@example.test"},"description":"Line one\r\nline two"}}
[{"key":"K-2","url":"https://jira.example.test/browse/K-2","fields":{
  "summary":"Bug","issuetype":{"name":"Bug"},"status":{"name":"Done"},"project":{"key":"K"},
  "customfield_10001":"K-1","assignee":null,"duedate":"2026-12-20","created":"2026-11-05T17:36:23.000+0100",
  "priority":{"name":"Major"},"reporter":{"name":"ann","emailAddress":"ann@example.test"},
  "description":"See ![shot.png](shot.png) and ![x](https://example.test/x.png)",
  "attachment":[{"filename":"shot.png","content":"https://jira.example.test/att/1/shot.png"}],
  "comment":{"comments":[{"id":"501","created":"2026-11-02T10:07:59.000+0100","author":{"displayName":"Ann Example"},"body":"first\r\n"}]}}},
 {"key":"K-3","fields":{"summary":"Sub","issuetype":{"name":"Sub-task"},"parent":{"key":"K-2"},
  "status":{"name":"To Do"},"project":{"key":"K"},"assignee":{"name":"bob","emailAddress":"bob@example.test"}}},
 {"key":"OPS-9","fields":{"summary":"Ops","issuetype":{"name":"Task"},"status":{"name":"To Do"},"project":{"key":"OPS"}}}]`

const jiraMapYAML = `adopt_from: [OLD]
project: DEFAULT
place:
  - jira_project: OPS
    project: OPSP
  - under: K-1
    project: WEB
epic_link_field: customfield_10001
types: {Sub-task: Task}
statuses: {done: Closed}
priorities: {Major: Normal}
users: {jdoe: jane@example.test}
fields: {Bug: {Detected: created, Reporter: reporter}}
comment_aliases: ["{time} (Jira)"]
`

func runFromJiraFiles(t *testing.T, mapYAML string, a Args) (any, error) {
	dir := t.TempDir()
	in, mp := filepath.Join(dir, "issues.json"), filepath.Join(dir, "map.yaml")
	if err := os.WriteFile(in, []byte(jiraIssues), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp, []byte(mapYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if a == nil {
		a = Args{}
	}
	a["issues"], a["map"] = in, mp
	return manifestFromJira.Run(context.Background(), nil, a)
}

func TestFromJiraBuildsEntries(t *testing.T) {
	res, err := runFromJiraFiles(t, jiraMapYAML, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := res.(*jiraManifest)
	if len(m.AdoptFrom) != 1 || len(m.WorkPackages) != 4 {
		t.Fatalf("manifest: %+v", m)
	}
	by := map[string]jiraWPOut{}
	for _, w := range m.WorkPackages {
		by[w.Key] = w
	}
	k1, k2, ops := by["K-1"], by["K-2"], by["OPS-9"]
	if k1.Project != "WEB" || k1.Subject != "Epic" || k1.Type != "Epic" || k1.Status != "In Progress" || k1.Assignee != "jane@example.test" || k1.Parent != "" {
		t.Errorf("K-1: %+v", k1)
	}
	if k1.Description != "Line one\nline two\n\nJira: [K-1](https://jira.example.test/browse/K-1)" {
		t.Errorf("K-1 description: %q", k1.Description)
	}
	if k2.Project != "WEB" || k2.Parent != "K-1" || k2.Status != "Closed" || k2.Assignee != "none" || k2.Due != "2026-12-20" || k2.Priority != "Normal" {
		t.Errorf("K-2: %+v", k2)
	}
	if k2.Fields["Detected"] != "2026-11-05" || k2.Fields["Reporter"] != "ann@example.test" {
		t.Errorf("K-2 fields: %v", k2.Fields)
	}
	if !strings.HasPrefix(k2.Description, "See [shot.png](https://jira.example.test/att/1/shot.png) and ![x](https://example.test/x.png)") {
		t.Errorf("an attachment image becomes a link, a web image stays: %q", k2.Description)
	}
	if len(k2.Comments) != 1 || k2.Comments[0].Ref != "Jira K-2 · comment 501 · Ann Example · 2026-11-02" ||
		k2.Comments[0].Body != "first" || strings.Join(k2.Comments[0].Aliases, "|") != "2026-11-02 10:07 (Jira)" {
		t.Errorf("K-2 comments: %+v", k2.Comments)
	}
	if sub := by["K-3"]; sub.Project != "WEB" || sub.Parent != "K-2" || sub.Type != "Task" || sub.Assignee != "bob@example.test" {
		t.Errorf("K-3 is under K-1 through K-2: %+v", sub)
	}
	if ops.Project != "OPSP" {
		t.Errorf("OPS-9 by jira_project: %+v", ops)
	}
	if strings.Join(k1.Owns, ",") != "subject,description,type,parent,version,project,status,assignee" {
		t.Errorf("default owns: %v", k1.Owns)
	}
}

func TestFromJiraOwnsAndPlacementErrors(t *testing.T) {
	res, err := runFromJiraFiles(t, jiraMapYAML, Args{"owns": []any{"subject,description"}})
	if err != nil {
		t.Fatal(err)
	}
	if o := res.(*jiraManifest).WorkPackages[0].Owns; strings.Join(o, ",") != "subject,description" {
		t.Errorf("--owns replaces: %v", o)
	}
	if _, err := runFromJiraFiles(t, jiraMapYAML, Args{"owns": []any{"colour"}}); err == nil || !strings.Contains(err.Error(), `owns "colour"`) {
		t.Errorf("unknown owns: %v", err)
	}
	noDefault := strings.Replace(jiraMapYAML, "project: DEFAULT\n", "", 1)
	noDefault = strings.Replace(noDefault, "  - jira_project: OPS\n    project: OPSP\n", "", 1)
	if _, err := runFromJiraFiles(t, noDefault, nil); err == nil || !strings.Contains(err.Error(), "no project for 1 issues") || !strings.Contains(err.Error(), "OPS-9") {
		t.Errorf("unplaced issues must be named: %v", err)
	}
	if _, err := runFromJiraFiles(t, jiraMapYAML+"colour: red\nplace2: []\n", nil); err == nil || !strings.Contains(err.Error(), `unknown key "colour"`) {
		t.Errorf("unknown map key: %v", err)
	}
}
