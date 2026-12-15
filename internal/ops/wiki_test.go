package ops

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/carlosprados/openproject-cli/internal/client"
)

// fakeWiki imitates the web UI of OpenProject 17's wiki (project 4).
type fakeWiki struct {
	t        *testing.T
	mu       sync.Mutex
	pages    map[string]*fwPage
	nextID   int
	logins   int
	throttle bool
	writes   []string // "METHOD path"
	forms    []map[string]string
}

type fwPage struct {
	id                   int
	slug, title, parent  string
	text                 string
	version, lockVersion int
}

const fwBase = "/projects/4/wiki"

func newFakeWiki(t *testing.T) (*Env, *fakeWiki) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	f := &fakeWiki{t: t, nextID: 10, pages: map[string]*fwPage{
		"wiki":   {id: 1, slug: "wiki", title: "Wiki", text: "Start", version: 2},
		"manual": {id: 5, slug: "manual", title: "Manual", parent: "wiki", text: "Read me\n", version: 1},
		"setup":  {id: 6, slug: "setup", title: "Setup & <run>", parent: "manual", text: "steps", version: 1},
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	env := NewEnv(client.New(srv.URL, "k"), "4")
	env.WebUser, env.WebPassword = "jane", "secret"
	return env, f
}

func (f *fakeWiki) children(parent string) []*fwPage {
	var out []*fwPage
	for _, p := range f.pages {
		if p.parent == parent {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].title < out[j].title })
	return out
}

func (f *fakeWiki) tree(parent string) string {
	var b strings.Builder
	b.WriteString(`<ul class="pages-hierarchy -with-hierarchy">`)
	for _, p := range f.children(parent) {
		fmt.Fprintf(&b, `<li><span class="tree-menu--item" slug="%s"><a title="Updated" href="%s/%s">%s</a>`, p.slug, fwBase, p.slug, html.EscapeString(p.title))
		if len(f.children(p.slug)) > 0 {
			b.WriteString(`<span class="hidden-for-sighted"><a tabindex="0" role="button" href="#">toggle</a></span>`)
		}
		b.WriteString(`</span>`)
		if len(f.children(p.slug)) > 0 {
			b.WriteString(f.tree(p.slug))
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul>`)
	return b.String()
}

func (f *fakeWiki) parentSelect(name, selected string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<select name="%s"><option value="">-- No parent page --</option>`, name)
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, p := range f.children(parent) {
			sel := ""
			if p.slug == selected {
				sel = ` selected="selected"`
			}
			fmt.Fprintf(&b, `<option%s value="%d">%s%s</option>`, sel, p.id, strings.Repeat("  » ", depth), html.EscapeString(p.title))
			walk(p.slug, depth+1)
		}
	}
	walk("", 0)
	b.WriteString(`</select>`)
	return b.String()
}

func (f *fakeWiki) byID(id string) string {
	for _, p := range f.pages {
		if strconv.Itoa(p.id) == id {
			return p.slug
		}
	}
	return ""
}

func fwSlug(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	return b.String()
}

const fwToken = `<input type="hidden" name="authenticity_token" value="tok" />`

func (f *fakeWiki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	htmlOut := func(status int, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, `<html><head><meta name="csrf-token" content="tok"></head><body>%s</body></html>`, body)
	}
	if strings.HasPrefix(path, "/api/v3/") {
		f.api(w, r)
		return
	}
	if path == "/login" {
		if r.Method == http.MethodGet {
			htmlOut(200, `<form action="/login" method="post">`+fwToken+`<input name="username"><input type="password" name="password"></form>`)
			return
		}
		_ = r.ParseForm()
		f.logins++
		if f.throttle {
			htmlOut(429, "Too many login attempts")
			return
		}
		if r.PostForm.Get("authenticity_token") != "tok" || r.PostForm.Get("username") != "jane" || r.PostForm.Get("password") != "secret" {
			htmlOut(200, `<div class="op-toast -error">Invalid user or password<button>Close</button></div><form action="/login" method="post"><input name="username"></form>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "_open_project_session", Value: "s" + strconv.Itoa(f.logins), Path: "/"})
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if path == "/" {
		htmlOut(200, "home")
		return
	}
	if c, err := r.Cookie("_open_project_session"); err != nil || !strings.HasPrefix(c.Value, "s") {
		http.Redirect(w, r, "/login?back_url=x", http.StatusFound)
		return
	}
	if !strings.HasPrefix(path, fwBase+"/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(path, fwBase+"/")
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		if form["authenticity_token"] != "tok" {
			htmlOut(422, "InvalidAuthenticityToken")
			return
		}
		m := strings.ToUpper(form["_method"])
		if m == "" {
			m = "POST"
		}
		f.writes = append(f.writes, m+" "+path)
		f.forms = append(f.forms, form)
		f.submit(w, r, m, rest, form, htmlOut)
		return
	}
	switch {
	case rest == "index":
		htmlOut(200, `<div id="content">`+f.tree("")+`</div>`)
	case rest == "new":
		htmlOut(200, `<form action="`+fwBase+`/new" method="post">`+fwToken+`<input type="text" name="page[title]" />`+
			f.parentSelect("page[parent_id]", "")+`<textarea name="page[text]"></textarea><input type="text" name="page[journal_notes]" /><button name="save" value="Create" type="submit">Create</button></form>`)
	case strings.HasSuffix(rest, ".markdown"):
		p := f.pages[strings.TrimSuffix(rest, ".markdown")]
		if p == nil {
			htmlOut(200, `<form action="new">create it</form>`)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		if v := r.URL.Query().Get("version"); v != "" && v != strconv.Itoa(p.version) {
			fmt.Fprintf(w, "old v%s of %s", v, p.slug)
			return
		}
		fmt.Fprint(w, p.text)
	case strings.HasSuffix(rest, "/edit"):
		p := f.pages[strings.TrimSuffix(rest, "/edit")]
		htmlOut(200, fmt.Sprintf(`<form action="%s/%s" method="post"><input type="hidden" name="_method" value="put" />%s<input type="text" value="%s" name="page[title]" />%s<input type="hidden" value="%d" name="page[lock_version]" /><textarea name="page[text]">
%s</textarea><input type="text" name="page[journal_notes]" /></form>`, fwBase, p.slug, fwToken, html.EscapeString(p.title), f.parentSelect("page[parent_id]", p.parent), p.lockVersion, html.EscapeString(p.text)))
	case strings.HasSuffix(rest, "/rename"):
		p := f.pages[strings.TrimSuffix(rest, "/rename")]
		htmlOut(200, fmt.Sprintf(`<form action="%s/%s/rename" method="post"><input type="hidden" name="_method" value="patch" />%s<input type="text" value="%s" name="page[title]" /><input name="page[redirect_existing_links]" type="hidden" value="0" /><input type="checkbox" value="1" name="page[redirect_existing_links]" /><input type="submit" name="commit" value="Rename" /></form>`, fwBase, p.slug, fwToken, html.EscapeString(p.title)))
	default:
		p := f.pages[rest]
		if p == nil {
			htmlOut(200, "create this page")
			return
		}
		htmlOut(200, fmt.Sprintf(`<h2>%s</h2><opce-attachments data-resource="{&quot;href&quot;:&quot;/api/v3/wiki_pages/%d/attachments&quot;}"></opce-attachments><a href="%s/%s.markdown?version=%d">Markdown</a>`, html.EscapeString(p.title), p.id, fwBase, p.slug, p.version))
	}
}

func (f *fakeWiki) submit(w http.ResponseWriter, r *http.Request, method, rest string, form map[string]string, htmlOut func(int, string)) {
	switch {
	case method == "POST" && rest == "new":
		if form["page[title]"] == "" {
			htmlOut(422, `<div class="FormControl-inlineValidation" hidden="hidden"></div><div class="FormControl-inlineValidation"><span>Title can&#39;t be blank.</span></div>`)
			return
		}
		f.nextID++
		slug := fwSlug(form["page[title]"])
		f.pages[slug] = &fwPage{id: f.nextID, slug: slug, title: form["page[title]"], parent: f.byID(form["page[parent_id]"]), text: form["page[text]"], version: 1}
		http.Redirect(w, r, fwBase+"/"+slug, http.StatusFound)
	case method == "PUT":
		p := f.pages[rest]
		if form["page[lock_version]"] != strconv.Itoa(p.lockVersion) {
			htmlOut(409, `<div class="flash error">Information has been updated by at least one other user in the meantime.</div>`)
			return
		}
		p.text, p.parent = form["page[text]"], f.byID(form["page[parent_id]"])
		p.version++
		p.lockVersion++
		http.Redirect(w, r, fwBase+"/"+p.slug, http.StatusFound)
	case method == "PATCH" && strings.HasSuffix(rest, "/rename"):
		p := f.pages[strings.TrimSuffix(rest, "/rename")]
		delete(f.pages, p.slug)
		p.title, p.slug = form["page[title]"], fwSlug(form["page[title]"])
		f.pages[p.slug] = p
		http.Redirect(w, r, fwBase+"/"+p.slug, http.StatusFound)
	case method == "DELETE":
		p := f.pages[rest]
		kids := f.children(p.slug)
		if len(kids) > 0 && form["todo"] == "" {
			htmlOut(200, `<form><input type="radio" name="todo" value="nullify" checked="checked" /></form>`)
			return
		}
		for _, k := range kids {
			if form["todo"] == "destroy" {
				delete(f.pages, k.slug)
			} else {
				k.parent = ""
			}
		}
		delete(f.pages, p.slug)
		http.Redirect(w, r, fwBase+"/wiki/toc", http.StatusSeeOther)
	default:
		htmlOut(404, "no route")
	}
}

func (f *fakeWiki) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/hal+json")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/attachments"):
		fmt.Fprint(w, `{"_type":"Collection","total":0,"count":0,"_embedded":{"elements":[]}}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/attachments"):
		f.writes = append(f.writes, "UPLOAD "+r.URL.Path)
		fmt.Fprint(w, `{"_type":"Attachment","id":77,"fileName":"shot.png"}`)
	default:
		w.WriteHeader(404)
		fmt.Fprint(w, `{"_type":"Error","errorIdentifier":"urn:openproject-org:api:v3:errors:NotFound","message":"not found"}`)
	}
}

func runWiki(t *testing.T, env *Env, cmd string, a Args) (any, error) {
	t.Helper()
	return ByCmd(cmd).Execute(context.Background(), env, a)
}

func TestWikiListReadsTheTree(t *testing.T) {
	env, _ := newFakeWiki(t)
	res, err := runWiki(t, env, "wiki list", Args{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range res.(*List).Items {
		got = append(got, fmt.Sprintf("%v/%v/%v/%v", it["slug"], it["title"], it["parent"], it["depth"]))
	}
	want := []string{"wiki/Wiki/<nil>/0", "manual/Manual/wiki/1", "setup/Setup & <run>/manual/2"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("tree = %v, want %v", got, want)
	}
}

func TestWikiGetReturnsMarkdownIDAndVersion(t *testing.T) {
	env, _ := newFakeWiki(t)
	res, err := runWiki(t, env, "wiki get", Args{"slug": "manual"})
	if err != nil {
		t.Fatal(err)
	}
	r := res.(map[string]any)
	if r["text"] != "Read me\n" || r["id"] != 5 || r["version"] != 1 || r["parent"] != "wiki" || fmt.Sprint(r["children"]) != "[setup]" {
		t.Fatalf("got %v", r)
	}
	if _, err := runWiki(t, env, "wiki get", Args{"slug": "wiki", "version": 5}); err == nil || !strings.Contains(err.Error(), "versions 1 to 2") {
		t.Fatalf("version past the current one: %v", err)
	}
	res, _ = runWiki(t, env, "wiki get", Args{"slug": "wiki", "version": 1})
	if res.(map[string]any)["text"] != "old v1 of wiki" {
		t.Fatalf("old version: %v", res)
	}
	if _, err := runWiki(t, env, "wiki get", Args{"slug": "nope"}); err == nil || !strings.Contains(err.Error(), "wiki list") {
		t.Fatalf("missing page: %v", err)
	}
}

func TestWikiReusesTheSessionAcrossCommands(t *testing.T) {
	env, f := newFakeWiki(t)
	for i := 0; i < 3; i++ {
		if _, err := runWiki(t, env, "wiki list", Args{}); err != nil {
			t.Fatal(err)
		}
	}
	if f.logins != 1 {
		t.Fatalf("logins = %d, want 1 (cookie kept between runs)", f.logins)
	}
	files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "opcli", "web-session-*.json"))
	if len(files) != 1 {
		t.Fatalf("cache files = %v", files)
	}
	if st, _ := os.Stat(files[0]); st.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %v", st.Mode())
	}
	if data, _ := os.ReadFile(files[0]); strings.Contains(string(data), "secret") {
		t.Fatal("the password must never be stored")
	}
	_ = os.WriteFile(files[0], []byte(`[{"name":"_open_project_session","value":"expired"}]`), 0o600)
	if _, err := runWiki(t, env, "wiki list", Args{}); err != nil {
		t.Fatal(err)
	}
	if f.logins != 2 {
		t.Fatalf("an expired cookie must log in again once: logins = %d", f.logins)
	}
}

func TestWikiLoginErrors(t *testing.T) {
	env, f := newFakeWiki(t)
	env.WebPassword = "wrong"
	if _, err := runWiki(t, env, "wiki list", Args{}); err == nil || !strings.Contains(err.Error(), "Invalid user or password") || strings.Contains(err.Error(), "Close") {
		t.Fatalf("wrong password: %v", err)
	}
	f.throttle = true
	env.WebPassword = "secret"
	if _, err := runWiki(t, env, "wiki list", Args{}); err == nil || !strings.Contains(err.Error(), "do not retry") {
		t.Fatalf("throttled: %v", err)
	}
	env.WebUser = ""
	if _, err := runWiki(t, env, "wiki list", Args{}); err == nil || !strings.Contains(err.Error(), "OPENPROJECT_USERNAME") {
		t.Fatalf("no credentials: %v", err)
	}
}

func TestWikiCreateUnderParent(t *testing.T) {
	env, f := newFakeWiki(t)
	res, err := runWiki(t, env, "wiki create", Args{"title": "Deploy Guide", "parent": "manual", "text": "# Deploy", "comment": "first"})
	if err != nil {
		t.Fatal(err)
	}
	r := res.(map[string]any)
	if r["slug"] != "deploy-guide" || r["parent"] != "manual" {
		t.Fatalf("got %v", r)
	}
	form := f.forms[len(f.forms)-1]
	if form["page[parent_id]"] != "5" || form["page[text]"] != "# Deploy" || form["page[journal_notes]"] != "first" {
		t.Fatalf("form = %v", form)
	}
	if _, err := runWiki(t, env, "wiki create", Args{"title": " "}); err == nil {
		t.Fatal("blank title must fail")
	}
}

func TestWikiCreateRejectionShowsTheReason(t *testing.T) {
	env, _ := newFakeWiki(t)
	w, _ := env.openWiki(context.Background(), "")
	p, err := w.s.Submit(context.Background(), http.MethodPost, fwBase+"/new", map[string][]string{"authenticity_token": {"tok"}, "page[title]": {""}})
	if err != nil {
		t.Fatal(err)
	}
	if err := refused(p, "create the page"); err == nil || !strings.Contains(err.Error(), "Title can't be blank.") {
		t.Fatalf("refusal: %v", err)
	}
}

func TestWikiCreateDryRunWritesNothing(t *testing.T) {
	env, f := newFakeWiki(t)
	env.DryRun, env.C.DryRun = true, &client.Recorder{}
	if _, err := runWiki(t, env, "wiki create", Args{"title": "Deploy", "text": "x"}); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 0 || len(env.C.DryRun.Requests) != 1 || env.C.DryRun.Requests[0].Method != "POST" {
		t.Fatalf("writes %v, recorded %+v", f.writes, env.C.DryRun.Requests)
	}
	if body := env.C.DryRun.Requests[0].Body.(map[string]any); body["page[title]"] != "Deploy" || body["authenticity_token"] != nil {
		t.Fatalf("recorded body %v", body)
	}
}

func TestWikiUpdateSkipsUnchangedTextAndSendsLockVersion(t *testing.T) {
	env, f := newFakeWiki(t)
	res, err := runWiki(t, env, "wiki update", Args{"slug": "manual", "text": "Read me"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 0 || fmt.Sprint(res.(map[string]any)["changed"]) != "[]" {
		t.Fatalf("same text must not be saved: %v %v", f.writes, res)
	}
	f.pages["manual"].lockVersion = 3
	if _, err := runWiki(t, env, "wiki update", Args{"slug": "manual", "text": "New", "comment": "why"}); err != nil {
		t.Fatal(err)
	}
	form := f.forms[len(f.forms)-1]
	if f.writes[0] != "PUT "+fwBase+"/manual" || form["page[lock_version]"] != "3" || form["page[text]"] != "New" ||
		form["page[parent_id]"] != "1" || form["page[title]"] != "Manual" || form["page[journal_notes]"] != "why" {
		t.Fatalf("writes %v form %v", f.writes, form)
	}
}

func TestWikiUpdateParentRenameAndCycles(t *testing.T) {
	env, f := newFakeWiki(t)
	if _, err := runWiki(t, env, "wiki update", Args{"slug": "manual", "parent": "setup"}); err == nil || !strings.Contains(err.Error(), "subpages") {
		t.Fatalf("cycle: %v", err)
	}
	res, err := runWiki(t, env, "wiki update", Args{"slug": "setup", "parent": "none"})
	if err != nil {
		t.Fatal(err)
	}
	if f.pages["setup"].parent != "" || res.(map[string]any)["parent"] != nil {
		t.Fatalf("parent none: %v %v", f.pages["setup"].parent, res)
	}
	res, err = runWiki(t, env, "wiki update", Args{"slug": "manual", "title": "User Manual"})
	if err != nil {
		t.Fatal(err)
	}
	r := res.(map[string]any)
	form := f.forms[len(f.forms)-1]
	if r["slug"] != "user-manual" || form["page[redirect_existing_links]"] != "1" || form["_method"] != "patch" {
		t.Fatalf("rename: %v form %v", r, form)
	}
	if _, err := runWiki(t, env, "wiki update", Args{"slug": "wiki"}); err == nil {
		t.Fatal("nothing to update must fail")
	}
}

func TestWikiUpdateConflictIsReported(t *testing.T) {
	env, f := newFakeWiki(t)
	w, _ := env.openWiki(context.Background(), "")
	form, _ := w.editForm(context.Background(), "manual")
	f.pages["manual"].lockVersion = 9 // someone saved meanwhile
	p, err := w.s.Submit(context.Background(), form.Method, form.Action, form.Values)
	if err != nil {
		t.Fatal(err)
	}
	if err := refused(p, "update the page"); err == nil || !strings.Contains(err.Error(), "read it again") {
		t.Fatalf("conflict: %v", err)
	}
}

func TestWikiUpdateUploadsImagesToThePage(t *testing.T) {
	env, f := newFakeWiki(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := runWiki(t, env, "wiki update", Args{"slug": "manual", "text": "See ![s](shot.png)", FileDirKey("text"): dir})
	if err != nil {
		t.Fatal(err)
	}
	if f.writes[0] != "UPLOAD /api/v3/wiki_pages/5/attachments" || f.pages["manual"].text != "See ![s](/api/v3/attachments/77/content)" {
		t.Fatalf("writes %v text %q", f.writes, f.pages["manual"].text)
	}
}

func TestWikiDeleteNeedsChildrenChoiceAndSlug(t *testing.T) {
	env, f := newFakeWiki(t)
	if _, err := runWiki(t, env, "wiki delete", Args{"slug": "manual"}); err == nil || !strings.Contains(err.Error(), "--children") {
		t.Fatalf("children: %v", err)
	}
	if _, err := runWiki(t, env, "wiki delete", Args{"slug": "Manual"}); err == nil || !strings.Contains(err.Error(), "slug") {
		t.Fatalf("by title: %v", err)
	}
	if _, err := runWiki(t, env, "wiki delete", Args{"slug": "manual", "children": "keep"}); err != nil {
		t.Fatal(err)
	}
	if f.pages["manual"] != nil || f.pages["setup"] == nil || f.pages["setup"].parent != "" {
		t.Fatalf("pages after keep: %v", f.pages)
	}
	if f.forms[0]["todo"] != "nullify" || f.forms[0]["_method"] != "delete" {
		t.Fatalf("form %v", f.forms[0])
	}
}
