package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

func init() {
	registerGroup(&Group{Name: "manifest", Short: "Build manifests for 'opcli apply' from other systems"})
	register(manifestFromJira)
}

var manifestFromJira = &Op{
	Cmd:   []string{"manifest", "from-jira"},
	Short: "Turn Jira issues (jira8 JSON) into an apply manifest",
	Long: `Read Jira issues as jira8 prints them and write a manifest for 'opcli apply':
one work package per issue, keyed by the issue key ("[ABC-12] Summary"),
so a replica made by another tool is adopted and a rerun changes nothing.
It reads files only and never calls Jira or OpenProject: run
'opcli apply --dry-run' on the result to see what the server says.

Input: 'jira8 issue view KEY --markdown -o json' for each issue (one object,
an array, or several objects one after another). --markdown matters: the
description and the comments are taken as they come.

Each entry gets:
  - project: from the first "place" rule that matches the issue (rules with
    "under" match an issue and everything below it in the input), else
    "project";
  - type, status, priority: through the map (a name not mapped is kept;
    priority only when "priorities" is given);
  - parent: the sub-task's parent, else the Epic Link (epic_link_field);
  - assignee: through "users" (Jira username or email), else the Jira
    email; "none" when unassigned;
  - due: the Jira due date;
  - fields: per OpenProject type, a custom field filled from a Jira field
    (created, updated, resolutiondate, duedate, reporter, or a field id);
  - description: the Jira description plus a link to the issue ("link"),
    since attachments are not copied (an image of an attachment becomes a
    link to it in Jira);
  - comments: each one once, with an attribution line ("comment_ref") that
    apply uses to recognise it on the next run; "comment_aliases" are other
    marks that also count as already copied (a replica made by another
    tool), with {key}, {id}, {author}, {date} and {time} (YYYY-MM-DD HH:MM);
  - owns: subject, description, type, parent, version, project, status
    and assignee, or --owns: Jira decides those fields until the cutover;
    after it, generate with an --owns that leaves the team's fields out.

Map (YAML):
  adopt_from: [ABC]            # projects holding "[ABC-n]" replicas
  project: ACME                # default target project
  place:                       # first match wins
    - under: ABC-42            # an epic (or any issue) and all below it
      project: ACME-WEB
    - jira_project: OPS
      project: ACME-OPS
  epic_link_field: customfield_10001
  types: {Story: User story, Sub-task: Task}
  statuses: {Done: Closed, "To deploy": Closed}
  priorities: {Major: Normal}
  users: {jdoe: jane@example.com}
  fields: {Bug: {"Detected on": created}}
  link: "Jira: [{key}]({url})"
  comment_ref: "Jira {key} · comment {id} · {author} · {date}"
  comment_aliases: ["{time} (Jira)"]   # how another tool marked copied comments
  owns: [subject, description, type, parent, project, status]`,
	Example: `  opcli manifest from-jira issues.json --map map.yaml --out manifest.yaml
  opcli apply -f manifest.yaml --dry-run
  opcli manifest from-jira issues.json --map map.yaml --owns subject,description,type,parent,project --out manifest.yaml
  cat issues.json | opcli manifest from-jira - --map map.yaml -o json | jq '.work_packages | length'`,
	Params: []Param{
		{Name: "issues", Kind: String, Required: true, Positional: true, Desc: "jira8 JSON file of issues ('-' for stdin)"},
		{Name: "map", Kind: String, Required: true, Desc: "YAML map: projects, types, statuses, users, fields"},
		{Name: "owns", Kind: Strings, Desc: "Fields Jira decides on update, replacing the map's and the default (comma-separated)"},
		{Name: "out", Kind: String, Desc: "Write the manifest to this file instead of printing it"},
	},
	Run: runFromJira,
	Text: func(w io.Writer, v any) error {
		if m, ok := v.(*Message); ok {
			_, err := fmt.Fprintln(w, m.Message)
			return err
		}
		return writeYAML(w, v)
	},
}

type jiraMap struct {
	AdoptFrom     []string                     `yaml:"adopt_from"`
	Project       string                       `yaml:"project"`
	Place         []jiraPlace                  `yaml:"place"`
	EpicLinkField string                       `yaml:"epic_link_field"`
	Types         map[string]string            `yaml:"types"`
	Statuses      map[string]string            `yaml:"statuses"`
	Priorities    map[string]string            `yaml:"priorities"`
	Users         map[string]string            `yaml:"users"`
	Fields        map[string]map[string]string `yaml:"fields"`
	Link          string                       `yaml:"link"`
	CommentRef    string                       `yaml:"comment_ref"`
	CommentAlias  []string                     `yaml:"comment_aliases"`
	Owns          []string                     `yaml:"owns"`
	Unknown       map[string]any               `yaml:",inline"`
}

type jiraPlace struct {
	Under       string         `yaml:"under"`
	JiraProject string         `yaml:"jira_project"`
	Project     string         `yaml:"project"`
	Unknown     map[string]any `yaml:",inline"`
}

// The manifest as from-jira writes it: the subset of apply's format it
// fills, in a stable order.
type jiraManifest struct {
	AdoptFrom    []string    `yaml:"adopt_from,omitempty" json:"adopt_from,omitempty"`
	WorkPackages []jiraWPOut `yaml:"work_packages" json:"work_packages"`
}

type jiraWPOut struct {
	Key         string            `yaml:"key" json:"key"`
	Project     string            `yaml:"project" json:"project"`
	Type        string            `yaml:"type,omitempty" json:"type,omitempty"`
	Subject     string            `yaml:"subject" json:"subject"`
	Parent      string            `yaml:"parent,omitempty" json:"parent,omitempty"`
	Status      string            `yaml:"status,omitempty" json:"status,omitempty"`
	Priority    string            `yaml:"priority,omitempty" json:"priority,omitempty"`
	Assignee    string            `yaml:"assignee,omitempty" json:"assignee,omitempty"`
	Due         string            `yaml:"due,omitempty" json:"due,omitempty"`
	Fields      map[string]string `yaml:"fields,omitempty" json:"fields,omitempty"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Comments    []jiraComOut      `yaml:"comments,omitempty" json:"comments,omitempty"`
	Owns        []string          `yaml:"owns" json:"owns"`
}

type jiraComOut struct {
	Ref     string   `yaml:"ref" json:"ref"`
	Aliases []string `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Body    string   `yaml:"body,omitempty" json:"body,omitempty"`
}

var jiraDefaultOwns = append(append([]string{}, defaultOwns...), "status", "assignee")

func runFromJira(ctx context.Context, e *Env, a Args) (any, error) {
	mp, err := readJiraMap(a.String("map"))
	if err != nil {
		return nil, err
	}
	issues, err := readJiraIssues(a.String("issues"))
	if err != nil {
		return nil, err
	}
	owns := jiraDefaultOwns
	if len(mp.Owns) > 0 {
		owns = mp.Owns
	}
	if a.Has("owns") {
		owns = a.Strings("owns")
	}
	for _, o := range owns {
		if !validOwn(o) {
			return nil, fmt.Errorf("owns %q: not a field apply knows (subject, description, type, parent, version, project, start, due, assignee, responsible, status, priority, estimate, percent_done)", o)
		}
	}
	m, err := buildJiraManifest(mp, issues, owns)
	if err != nil {
		return nil, err
	}
	if out := a.String("out"); out != "" {
		var buf bytes.Buffer
		if err := writeYAML(&buf, m); err != nil {
			return nil, err
		}
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			return nil, err
		}
		return &Message{OK: true, Message: fmt.Sprintf("Wrote %d work packages to %s", len(m.WorkPackages), out)}, nil
	}
	return m, nil
}

func writeYAML(w io.Writer, v any) error {
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return err
	}
	return enc.Close()
}

func readJiraMap(path string) (*jiraMap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m jiraMap
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("map %s: %w", path, err)
	}
	var bad []string
	for k := range m.Unknown {
		bad = append(bad, fmt.Sprintf("unknown key %q", k))
	}
	for i, p := range m.Place {
		for k := range p.Unknown {
			bad = append(bad, fmt.Sprintf("place[%d]: unknown key %q", i, k))
		}
		if p.Project == "" || (p.Under == "") == (p.JiraProject == "") {
			bad = append(bad, fmt.Sprintf("place[%d]: needs project and one of under or jira_project", i))
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return nil, fmt.Errorf("map %s: %s", path, strings.Join(bad, "; "))
	}
	if m.Link == "" {
		m.Link = "Jira: [{key}]({url})"
	}
	if m.CommentRef == "" {
		m.CommentRef = "Jira {key} · comment {id} · {author} · {date}"
	}
	return &m, nil
}

// readJiraIssues takes one issue, an array of them, a search result
// ({"issues": […]}) or several of those one after another.
func readJiraIssues(path string) ([]map[string]any, error) {
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var out []map[string]any
	var add func(v any) error
	add = func(v any) error {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				if err := add(e); err != nil {
					return err
				}
			}
		case map[string]any:
			if list, ok := x["issues"].([]any); ok {
				return add(list)
			}
			if _, ok := x["key"].(string); !ok {
				return fmt.Errorf("%s: an object without \"key\" is not a Jira issue", path)
			}
			if _, ok := x["fields"].(map[string]any); !ok {
				return fmt.Errorf("%s: issue %v has no \"fields\"", path, x["key"])
			}
			out = append(out, x)
		default:
			return fmt.Errorf("%s: expected Jira issues as JSON objects", path)
		}
		return nil
	}
	for {
		var v any
		if err := dec.Decode(&v); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := add(v); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no issues", path)
	}
	return out, nil
}

func buildJiraManifest(mp *jiraMap, issues []map[string]any, owns []string) (*jiraManifest, error) {
	parent := map[string]string{}
	byKey := map[string]map[string]any{}
	var order []string
	for _, is := range issues {
		key := is["key"].(string)
		if byKey[key] == nil {
			order = append(order, key)
		}
		byKey[key] = is // a later copy wins
	}
	for key, is := range byKey {
		if p := jiraParent(is, mp.EpicLinkField); p != "" && p != key {
			parent[key] = p
		}
	}
	m := &jiraManifest{AdoptFrom: mp.AdoptFrom, WorkPackages: []jiraWPOut{}}
	var unplaced []string
	for _, key := range order {
		is := byKey[key]
		f := is["fields"].(map[string]any)
		proj := placeIssue(mp, key, jiraName(f["project"], "key"), parent)
		if proj == "" {
			unplaced = append(unplaced, key)
			continue
		}
		typ := mapped(mp.Types, jiraName(f["issuetype"], "name"))
		w := jiraWPOut{
			Key:     key,
			Project: proj,
			Type:    typ,
			Subject: strings.TrimSpace(jiraStr(f["summary"])),
			Parent:  parent[key],
			Status:  mapped(mp.Statuses, jiraName(f["status"], "name")),
			Due:     jiraDate(f["duedate"]),
			Owns:    owns,
		}
		if mp.Priorities != nil {
			w.Priority = mp.Priorities[jiraName(f["priority"], "name")]
		}
		w.Assignee = "none"
		if u, ok := f["assignee"].(map[string]any); ok {
			w.Assignee = jiraUser(mp, u)
		}
		for name, src := range mp.Fields[typ] {
			if v := jiraFieldValue(mp, f, src); v != "" {
				if w.Fields == nil {
					w.Fields = map[string]string{}
				}
				w.Fields[name] = v
			}
		}
		link := fill(mp.Link, map[string]string{"key": key, "url": jiraStr(is["url"])})
		atts := jiraAttachments(f)
		desc := linkAttachments(strings.TrimSpace(jiraStr(f["description"])), atts)
		if desc != "" {
			desc += "\n\n"
		}
		w.Description = desc + link
		if c, ok := f["comment"].(map[string]any); ok {
			list, _ := c["comments"].([]any)
			for _, raw := range list {
				cm, _ := raw.(map[string]any)
				if cm == nil {
					continue
				}
				vals := map[string]string{
					"key": key, "id": jiraStr(cm["id"]), "author": jiraName(cm["author"], "displayName"),
					"date": jiraDate(cm["created"]), "time": jiraTime(cm["created"]),
				}
				out := jiraComOut{Ref: fill(mp.CommentRef, vals), Body: linkAttachments(strings.TrimSpace(jiraStr(cm["body"])), atts)}
				for _, al := range mp.CommentAlias {
					out.Aliases = append(out.Aliases, fill(al, vals))
				}
				w.Comments = append(w.Comments, out)
			}
		}
		m.WorkPackages = append(m.WorkPackages, w)
	}
	if len(unplaced) > 0 {
		return nil, fmt.Errorf("no project for %d issues (no place rule matches and the map has no default project): %s", len(unplaced), strings.Join(unplaced, ", "))
	}
	return m, nil
}

// jiraAttachments maps attachment file names to their URL in Jira.
func jiraAttachments(f map[string]any) map[string]string {
	out := map[string]string{}
	list, _ := f["attachment"].([]any)
	for _, raw := range list {
		a, _ := raw.(map[string]any)
		if name, url := jiraStr(a["filename"]), jiraStr(a["content"]); name != "" && url != "" {
			out[name] = url
		}
	}
	return out
}

var localImage = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)

// linkAttachments turns images that name a Jira attachment (jira8 writes
// them as ![alt](file.png)) into links to the attachment in Jira, since
// attachments are not copied.
func linkAttachments(text string, atts map[string]string) string {
	return localImage.ReplaceAllStringFunc(text, func(m string) string {
		sub := localImage.FindStringSubmatch(m)
		if url, ok := atts[sub[2]]; ok {
			return "[" + sub[2] + "](" + url + ")"
		}
		return m
	})
}

// jiraParent is the sub-task's parent, else the Epic Link.
func jiraParent(is map[string]any, epicField string) string {
	f := is["fields"].(map[string]any)
	if p, ok := f["parent"].(map[string]any); ok {
		if k := jiraStr(p["key"]); k != "" {
			return k
		}
	}
	if epicField != "" {
		return jiraStr(f[epicField])
	}
	return ""
}

// placeIssue returns the project of the first rule that matches key: a
// jira_project rule by the issue's project, an under rule when the rule's
// key is the issue or one of its ancestors in the input.
func placeIssue(mp *jiraMap, key, jiraProject string, parent map[string]string) string {
	for _, r := range mp.Place {
		if r.JiraProject != "" && strings.EqualFold(r.JiraProject, jiraProject) {
			return r.Project
		}
		if r.Under != "" {
			seen := map[string]bool{}
			for k := key; k != "" && !seen[k]; k = parent[k] {
				if k == r.Under {
					return r.Project
				}
				seen[k] = true
			}
		}
	}
	return mp.Project
}

func jiraUser(mp *jiraMap, u map[string]any) string {
	for _, k := range []string{jiraStr(u["name"]), jiraStr(u["emailAddress"])} {
		if v, ok := mp.Users[k]; ok && k != "" {
			return v
		}
	}
	if e := jiraStr(u["emailAddress"]); e != "" {
		return e
	}
	return jiraStr(u["name"])
}

// jiraFieldValue reads a Jira field for a custom field: dates as
// YYYY-MM-DD, users through the map, options by value or name.
func jiraFieldValue(mp *jiraMap, f map[string]any, src string) string {
	switch v := f[src].(type) {
	case nil:
		return ""
	case string:
		if d := jiraDate(v); d != "" {
			return d
		}
		return v
	case json.Number:
		return v.String()
	case map[string]any:
		if _, ok := v["emailAddress"]; ok {
			return jiraUser(mp, v)
		}
		for _, k := range []string{"value", "name", "displayName", "key"} {
			if s := jiraStr(v[k]); s != "" {
				return s
			}
		}
	case []any:
		var parts []string
		for _, e := range v {
			if s := jiraFieldValue(mp, map[string]any{"x": e}, "x"); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	}
	return ""
}

// jiraDate keeps the date of a Jira date or timestamp
// ("2026-11-05T17:36:23.000+0100" → "2026-11-05"); anything else is "".
func jiraDate(v any) string {
	s := jiraStr(v)
	if len(s) < 10 || s[4] != '-' || s[7] != '-' {
		return ""
	}
	if len(s) > 10 && s[10] != 'T' {
		return ""
	}
	for i, c := range s[:10] {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return ""
		}
	}
	return s[:10]
}

// jiraTime is "YYYY-MM-DD HH:MM" of a Jira timestamp, in its own offset.
func jiraTime(v any) string {
	s := jiraStr(v)
	if jiraDate(s) == "" || len(s) < 16 {
		return ""
	}
	return s[:10] + " " + s[11:16]
}

func jiraStr(v any) string {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, "\r\n", "\n")
	case json.Number:
		return x.String()
	}
	return ""
}

func jiraName(v any, field string) string {
	m, _ := v.(map[string]any)
	return jiraStr(m[field])
}

func mapped(m map[string]string, name string) string {
	if v, ok := m[name]; ok {
		return v
	}
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return name
}

func fill(tpl string, vals map[string]string) string {
	for k, v := range vals {
		tpl = strings.ReplaceAll(tpl, "{"+k+"}", v)
	}
	return tpl
}
