package ops

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/carlosprados/openproject-cli/internal/web"
)

// The wiki has no API v3 beyond a page's title and attachments, so these
// ops drive the web UI (internal/web) with the user's login: the index
// page for the tree, "<slug>.markdown" for the text, and the new, edit,
// rename and delete forms for writes. Attachments still go through API v3.

func init() {
	registerGroup(&Group{Name: "wiki", Short: "Read and edit a project's wiki pages",
		Long: `Read and edit a project's wiki pages.

OpenProject's API has no wiki, so these commands log into the web UI with
OPENPROJECT_USERNAME and OPENPROJECT_PASSWORD (the API key does not open it).
Pages are named by their slug, the last part of their URL ("deploy-guide"),
which OpenProject derives from the title and keeps unique.`})
	register(wikiList, wikiGet, wikiCreate, wikiUpdate, wikiDelete)
}

// wikiPage is one page of the index tree.
type wikiPage struct {
	Slug     string
	Title    string
	Parent   string
	Depth    int
	Children []string
}

type wikiCtx struct {
	e     *Env
	s     *web.Session
	pid   int
	base  string // /projects/{id}/wiki
	pages []*wikiPage
	bySlg map[string]*wikiPage
}

func (e *Env) openWiki(ctx context.Context, project string) (*wikiCtx, error) {
	pid, err := e.ProjectID(ctx, project)
	if err != nil {
		return nil, err
	}
	s := web.New(e.C.BaseURL, e.WebUser, e.WebPassword)
	s.UserAgent = e.C.UserAgent
	s.DryRun = e.C.DryRun
	w := &wikiCtx{e: e, s: s, pid: pid, base: fmt.Sprintf("/projects/%d/wiki", pid)}
	if err := w.index(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return w, nil
}

func (w *wikiCtx) close(context.Context) { w.s.Close() }

func (w *wikiCtx) pagePath(slug string, suffix ...string) string {
	return w.base + "/" + url.PathEscape(slug) + strings.Join(suffix, "")
}

// index reads the page tree.
func (w *wikiCtx) index(ctx context.Context) error {
	p, err := w.s.Get(ctx, w.base+"/index")
	if err != nil {
		return err
	}
	if p.Status == http.StatusNotFound || p.Status == http.StatusForbidden {
		return fmt.Errorf("project %d has no wiki you can see (the wiki module may be disabled)", w.pid)
	}
	if p.Status >= 400 {
		return fmt.Errorf("reading the wiki index: HTTP %d", p.Status)
	}
	w.pages = parseWikiIndex(p.Body)
	w.bySlg = map[string]*wikiPage{}
	for _, pg := range w.pages {
		w.bySlg[pg.Slug] = pg
	}
	return nil
}

// parseWikiIndex reads <ul class="pages-hierarchy">: nested ul/li, each li
// with a <span slug="..."><a>Title</a></span>.
func parseWikiIndex(body []byte) []*wikiPage {
	var root *html.Node
	web.Walk(web.Parse(body), func(n *html.Node) bool {
		if root == nil && web.IsElement(n, "ul") && web.HasClass(n, "pages-hierarchy") {
			root = n
		}
		return root == nil
	})
	var out []*wikiPage
	var walk func(ul *html.Node, parent *wikiPage, depth int)
	walk = func(ul *html.Node, parent *wikiPage, depth int) {
		for li := ul.FirstChild; li != nil; li = li.NextSibling {
			if !web.IsElement(li, "li") {
				continue
			}
			var pg *wikiPage
			var sub []*html.Node
			for c := li.FirstChild; c != nil; c = c.NextSibling {
				if web.IsElement(c, "ul") {
					sub = append(sub, c)
					continue
				}
				web.Walk(c, func(n *html.Node) bool {
					if pg == nil && n.Type == html.ElementNode && web.HasAttr(n, "slug") {
						pg = &wikiPage{Slug: web.Attr(n, "slug"), Depth: depth}
						web.Walk(n, func(a *html.Node) bool {
							if pg.Title == "" && web.IsElement(a, "a") && web.Attr(a, "href") != "" && web.Attr(a, "role") != "button" {
								pg.Title = web.Text(a)
							}
							return pg.Title == ""
						})
					}
					return pg == nil
				})
			}
			if pg == nil {
				continue
			}
			if parent != nil {
				pg.Parent = parent.Slug
				parent.Children = append(parent.Children, pg.Slug)
			}
			out = append(out, pg)
			for _, u := range sub {
				walk(u, pg, depth+1)
			}
		}
	}
	if root != nil {
		walk(root, nil, 0)
	}
	return out
}

// normSlug accepts a slug or a page URL.
func normSlug(ref string) string {
	slug := strings.Trim(ref, "/ ")
	if i := strings.LastIndex(slug, "/wiki/"); i >= 0 {
		slug = slug[i+len("/wiki/"):]
	}
	return slug
}

func (w *wikiCtx) page(ref string) (*wikiPage, error) {
	slug := normSlug(ref)
	if pg, ok := w.bySlg[slug]; ok {
		return pg, nil
	}
	for _, pg := range w.pages { // the title, when it names one page
		if strings.EqualFold(pg.Title, slug) {
			if n := w.countTitle(pg.Title); n > 1 {
				return nil, fmt.Errorf("%d wiki pages are titled %q: give the slug (see `opcli wiki list`)", n, pg.Title)
			}
			return pg, nil
		}
	}
	return nil, fmt.Errorf("no wiki page %q in project %d (see `opcli wiki list`)", slug, w.pid)
}

func (w *wikiCtx) countTitle(t string) int {
	n := 0
	for _, pg := range w.pages {
		if strings.EqualFold(pg.Title, t) {
			n++
		}
	}
	return n
}

var (
	wikiPageIDRe  = regexp.MustCompile(`/api/v3/wiki_pages/(\d+)`)
	wikiVersionRe = regexp.MustCompile(`\.markdown\?version=(\d+)`)
)

// meta reads the page's id (for attachments) and current version.
func (w *wikiCtx) meta(ctx context.Context, slug string) (id, version int, csrf string, err error) {
	p, err := w.s.Get(ctx, w.pagePath(slug))
	if err != nil {
		return 0, 0, "", err
	}
	if m := wikiPageIDRe.FindSubmatch(p.Body); m != nil {
		id, _ = strconv.Atoi(string(m[1]))
	}
	for _, m := range wikiVersionRe.FindAllSubmatch(p.Body, -1) {
		if v, _ := strconv.Atoi(string(m[1])); v > version {
			version = v
		}
	}
	return id, version, web.Meta(p.Body, "csrf-token"), nil
}

// text reads a page's Markdown; version 0 is the current one.
func (w *wikiCtx) text(ctx context.Context, slug string, version int) (string, error) {
	path := w.pagePath(slug, ".markdown")
	if version > 0 {
		path += "?version=" + strconv.Itoa(version)
	}
	p, err := w.s.Get(ctx, path)
	if err != nil {
		return "", err
	}
	if p.Status != http.StatusOK || !strings.HasPrefix(p.ContentType, "text/plain") {
		return "", fmt.Errorf("wiki page %q has no version %d", slug, version)
	}
	return string(p.Body), nil
}

func (w *wikiCtx) record(pg *wikiPage) map[string]any {
	r := map[string]any{"project": w.pid, "slug": pg.Slug, "title": pg.Title, "depth": pg.Depth,
		"url": w.e.C.WebURL(w.pagePath(pg.Slug))}
	if pg.Parent != "" {
		r["parent"] = pg.Parent
	}
	if len(pg.Children) > 0 {
		r["children"] = pg.Children
	}
	return r
}

// parentID resolves --parent (slug or title; "none" = top level) to the
// page id the forms take, checked against the form's choices (a page
// cannot move under itself or its subpages).
func (w *wikiCtx) parentID(ctx context.Context, self, ref string, f *web.Form) (string, string, error) {
	if ref == "" || strings.EqualFold(ref, "none") {
		return "", "", nil
	}
	pg, err := w.page(ref)
	if err != nil {
		return "", "", err
	}
	for p := pg; p != nil && self != ""; p = w.bySlg[p.Parent] {
		if p.Slug == self {
			return "", "", fmt.Errorf("%q cannot go under %q: that is itself or one of its subpages", self, pg.Slug)
		}
	}
	id, _, _, err := w.meta(ctx, pg.Slug)
	if err != nil {
		return "", "", err
	}
	if id == 0 {
		return "", "", fmt.Errorf("cannot read the id of wiki page %q", pg.Slug)
	}
	v := strconv.Itoa(id)
	for _, o := range f.Options["page[parent_id]"] {
		if o.Value == v {
			return v, pg.Slug, nil
		}
	}
	return "", "", fmt.Errorf("%q cannot be chosen as parent here", pg.Slug)
}

// refused turns a submission that was not a redirect into an error.
func refused(p *web.Page, what string) error {
	if p.Status >= 300 && p.Status < 400 {
		return nil
	}
	msgs := web.Errors(p.Body)
	if len(msgs) == 0 {
		msgs = []string{fmt.Sprintf("HTTP %d", p.Status)}
	}
	msg := strings.Join(msgs, "; ")
	if p.Status == http.StatusConflict || strings.Contains(strings.ToLower(msg), "outdated") ||
		strings.Contains(strings.ToLower(msg), "has been updated") {
		msg += " (someone changed the page meanwhile: read it again and retry)"
	}
	return fmt.Errorf("the server refused to %s, nothing was written: %s", what, msg)
}

func slugFromLocation(loc string) string {
	u, err := url.Parse(loc)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimRight(u.Path, "/"), "/")
	s, _ := url.PathUnescape(parts[len(parts)-1])
	return s
}

var pWikiProject = pProject("")

var wikiList = &Op{
	Cmd:   []string{"wiki", "list"},
	Short: "List a project's wiki pages as a tree",
	Example: `  opcli wiki list -p demo-project
  opcli wiki list -p demo-project -o json | jq -r '.items[] | "\(.slug)\t\(.parent // "-")"'`,
	Params: []Param{pWikiProject},
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		w, err := e.openWiki(ctx, a.String("project"))
		if err != nil {
			return nil, err
		}
		defer w.close(ctx)
		items := make([]map[string]any, 0, len(w.pages))
		for _, pg := range w.pages {
			items = append(items, w.record(pg))
		}
		return NewList(items, len(items)), nil
	},
	Text: func(out io.Writer, v any) error {
		l := v.(*List)
		if len(l.Items) == 0 {
			_, err := fmt.Fprintln(out, "No wiki pages.")
			return err
		}
		for _, it := range l.Items {
			if _, err := fmt.Fprintf(out, "%s%s  (%s)\n", strings.Repeat("  ", intOf(it["depth"])), it["title"], it["slug"]); err != nil {
				return err
			}
		}
		return nil
	},
}

var wikiGet = &Op{
	Cmd:     []string{"wiki", "get"},
	Aliases: []string{"view", "show"},
	Short:   "Show a wiki page's Markdown",
	Long: `Show a wiki page: its Markdown as stored, plus (in JSON) title, parent,
subpages, page id and current version. Text output is the Markdown alone,
ready to redirect to a file.`,
	Example: `  opcli wiki get deploy-guide -p demo-project > deploy-guide.md
  opcli wiki get deploy-guide -p demo-project --version 3
  opcli wiki get deploy-guide -p demo-project -o json | jq '{title, version, parent}'`,
	Params: []Param{
		{Name: "slug", Kind: String, Required: true, Positional: true, Desc: "Page slug (or its URL, or a title that names one page)"},
		pWikiProject,
		{Name: "version", Kind: Int, Desc: "An earlier version (default: current)"},
	},
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		w, err := e.openWiki(ctx, a.String("project"))
		if err != nil {
			return nil, err
		}
		defer w.close(ctx)
		pg, err := w.page(a.String("slug"))
		if err != nil {
			return nil, err
		}
		id, version, _, err := w.meta(ctx, pg.Slug)
		if err != nil {
			return nil, err
		}
		if v := a.Int("version"); v < 0 || (version > 0 && v > version) {
			return nil, fmt.Errorf("wiki page %q has versions 1 to %d", pg.Slug, version)
		}
		text, err := w.text(ctx, pg.Slug, a.Int("version"))
		if err != nil {
			return nil, err
		}
		r := w.record(pg)
		r["id"], r["version"], r["text"] = id, version, text
		if v := a.Int("version"); v > 0 {
			r["version"] = v
		}
		return r, nil
	},
	Text: func(out io.Writer, v any) error {
		_, err := io.WriteString(out, fmt.Sprint(v.(map[string]any)["text"]))
		return err
	},
}

var wikiWriteParams = []Param{
	{Name: "parent", Kind: String, Desc: "Parent page slug ('none' for top level)"},
	{Name: "text", Kind: String, File: true, Desc: "Page content (Markdown); local images are uploaded as attachments of the page"},
	{Name: "comment", Kind: String, Short: "m", Desc: "Note for the page history"},
}

var wikiCreate = &Op{
	Cmd:   []string{"wiki", "create"},
	Short: "Create a wiki page",
	Long: `Create a wiki page. OpenProject derives the slug from the title (accents
and symbols dropped, "-1" added if taken): read it from the result.

Local images in the Markdown are uploaded as attachments of the new page
after it is created, and the text is saved again with their links
(OpenProject merges both saves into one version).`,
	Example: `  opcli wiki create -p demo-project --title "Deploy guide" --text-file deploy.md
  opcli wiki create -p demo-project --title "Rollback" --parent deploy-guide --text "# Rollback" -m "first draft"
  opcli wiki create -p demo-project --title "Deploy guide" --text-file deploy.md --dry-run`,
	Params: append([]Param{
		pWikiProject,
		{Name: "title", Kind: String, Required: true, Short: "t", Desc: "Page title"},
	}, wikiWriteParams...),
	Safety: Write,
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		files, err := collectFiles(a, "text")
		if err != nil {
			return nil, err
		}
		w, err := e.openWiki(ctx, a.String("project"))
		if err != nil {
			return nil, err
		}
		defer w.close(ctx)
		p, err := w.s.Get(ctx, w.base+"/new")
		if err != nil {
			return nil, err
		}
		f := web.FindForm(p.Body, func(f *web.Form) bool { return f.Has("page[text]") && f.Has("page[title]") })
		if f == nil {
			return nil, fmt.Errorf("no new-page form in project %d: you may lack the permission to edit the wiki", w.pid)
		}
		f.Set("page[title]", a.String("title"))
		f.Set("page[text]", a.String("text"))
		f.Set("page[journal_notes]", a.String("comment"))
		parentSlug := ""
		if a.Has("parent") {
			id, slug, err := w.parentID(ctx, "", a.String("parent"), f)
			if err != nil {
				return nil, err
			}
			f.Set("page[parent_id]", id)
			parentSlug = slug
		}
		res, err := w.s.Submit(ctx, http.MethodPost, f.Action, f.Values)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"project": w.pid, "title": a.String("title")}
		if parentSlug != "" {
			out["parent"] = parentSlug
		}
		if e.DryRun {
			if !files.empty() {
				out["images"] = files.paths()
			}
			return out, nil
		}
		if err := refused(res, "create the page"); err != nil {
			return nil, err
		}
		slug := slugFromLocation(res.Location)
		out["slug"], out["url"] = slug, e.C.WebURL(w.pagePath(slug))
		if !files.empty() {
			up, err := w.attachImages(ctx, slug, a, files)
			if err != nil {
				return nil, fmt.Errorf("page %q created, but its images failed: %w", slug, err)
			}
			out["uploaded"] = up
		}
		return out, nil
	},
}

// attachImages uploads the images of --text to the page and saves the text
// with their links.
func (w *wikiCtx) attachImages(ctx context.Context, slug string, a Args, files *textFiles) ([]map[string]any, error) {
	id, _, _, err := w.meta(ctx, slug)
	if err != nil {
		return nil, err
	}
	if id == 0 {
		return nil, fmt.Errorf("cannot read the id of wiki page %q", slug)
	}
	t := w.e.containerAttacher(fmt.Sprintf("/wiki_pages/%d", id))
	texts, err := files.apply(ctx, t, a)
	if err != nil {
		return nil, err
	}
	f, err := w.editForm(ctx, slug)
	if err != nil {
		return nil, err
	}
	f.Set("page[text]", texts["text"])
	f.Set("page[journal_notes]", "")
	res, err := w.s.Submit(ctx, f.Method, f.Action, f.Values)
	if err != nil {
		return nil, err
	}
	if err := refused(res, "save the image links"); err != nil {
		return nil, err
	}
	return t.Uploaded, nil
}

func (w *wikiCtx) editForm(ctx context.Context, slug string) (*web.Form, error) {
	p, err := w.s.Get(ctx, w.pagePath(slug, "/edit"))
	if err != nil {
		return nil, err
	}
	f := web.FindForm(p.Body, func(f *web.Form) bool { return f.Has("page[text]") && f.Has("page[lock_version]") })
	if f == nil {
		return nil, fmt.Errorf("no edit form for wiki page %q: you may lack the permission to edit it, or it is protected", slug)
	}
	return f, nil
}

var wikiUpdate = &Op{
	Cmd:   []string{"wiki", "update"},
	Short: "Change a wiki page's text, title or parent",
	Long: `Change a wiki page. Only what you pass changes; text equal to the current
one is not saved again (no new version).

--title renames the page: its slug changes with it and OpenProject redirects
the old address and links to the new one. Local images in the Markdown are
uploaded as attachments of the page (once: same name and size are reused).`,
	Example: `  opcli wiki update deploy-guide -p demo-project --text-file deploy.md -m "Add rollback"
  opcli wiki update deploy-guide -p demo-project --title "Deployment guide"
  opcli wiki update rollback -p demo-project --parent none
  opcli wiki get deploy-guide -p demo-project | sed 's/v1/v2/' | opcli wiki update deploy-guide -p demo-project --text-file -`,
	Params: append([]Param{
		{Name: "slug", Kind: String, Required: true, Positional: true, Desc: "Page slug (or its URL, or a title that names one page)"},
		pWikiProject,
		{Name: "title", Kind: String, Short: "t", Desc: "New title (renames the page and its slug)"},
	}, wikiWriteParams...),
	Safety: Write,
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		if !a.Has("text") && !a.Has("title") && !a.Has("parent") {
			return nil, fmt.Errorf("nothing to update: pass --text, --title or --parent")
		}
		files, err := collectFiles(a, "text")
		if err != nil {
			return nil, err
		}
		w, err := e.openWiki(ctx, a.String("project"))
		if err != nil {
			return nil, err
		}
		defer w.close(ctx)
		pg, err := w.page(a.String("slug"))
		if err != nil {
			return nil, err
		}
		out := w.record(pg)
		delete(out, "children")
		delete(out, "depth")
		changed := []string{}

		if a.Has("text") || a.Has("parent") {
			f, err := w.editForm(ctx, pg.Slug)
			if err != nil {
				return nil, err
			}
			edit := false
			if a.Has("parent") {
				id, slug, err := w.parentID(ctx, pg.Slug, a.String("parent"), f)
				if err != nil {
					return nil, err
				}
				if f.Get("page[parent_id]") != id {
					f.Set("page[parent_id]", id)
					edit = true
					changed = append(changed, "parent")
					if out["parent"] = slug; slug == "" {
						delete(out, "parent")
					}
				}
			}
			if a.Has("text") {
				text := a.String("text")
				if !files.empty() && !e.DryRun {
					id, _, _, err := w.meta(ctx, pg.Slug)
					if err != nil {
						return nil, err
					}
					t := e.containerAttacher(fmt.Sprintf("/wiki_pages/%d", id))
					texts, err := files.apply(ctx, t, a)
					if err != nil {
						return nil, err
					}
					text = texts["text"]
					out["uploaded"] = t.Uploaded
				} else if !files.empty() {
					out["images"] = files.paths()
				}
				if normEOL(text) != normEOL(f.Get("page[text]")) {
					f.Set("page[text]", text)
					edit = true
					changed = append(changed, "text")
				}
			}
			if edit {
				f.Set("page[journal_notes]", a.String("comment"))
				res, err := w.s.Submit(ctx, f.Method, f.Action, f.Values)
				if err != nil {
					return nil, err
				}
				if !e.DryRun {
					if err := refused(res, "update the page"); err != nil {
						return nil, err
					}
				}
			}
		}

		if a.Has("title") && a.String("title") != pg.Title {
			p, err := w.s.Get(ctx, w.pagePath(pg.Slug, "/rename"))
			if err != nil {
				return nil, err
			}
			f := web.FindForm(p.Body, func(f *web.Form) bool { return strings.HasSuffix(f.Action, "/rename") && f.Has("page[title]") })
			if f == nil {
				return nil, fmt.Errorf("no rename form for wiki page %q: you may lack the permission to rename it", pg.Slug)
			}
			f.Set("page[title]", a.String("title"))
			f.Set("page[redirect_existing_links]", "1")
			res, err := w.s.Submit(ctx, f.Method, f.Action, f.Values)
			if err != nil {
				return nil, err
			}
			out["title"] = a.String("title")
			changed = append(changed, "title")
			if !e.DryRun {
				if err := refused(res, "rename the page"); err != nil {
					return nil, err
				}
				if slug := slugFromLocation(res.Location); slug != "" && slug != "rename" {
					out["slug"], out["url"] = slug, e.C.WebURL(w.pagePath(slug))
				}
			}
		}
		out["changed"] = changed
		return out, nil
	},
}

// paths lists the local images, for a dry run.
func (tf *textFiles) paths() []string {
	var out []string
	for _, imgs := range tf.images {
		for _, im := range imgs {
			out = append(out, im.path)
		}
	}
	return out
}

func normEOL(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

var wikiDelete = &Op{
	Cmd:   []string{"wiki", "delete"},
	Short: "Delete a wiki page",
	Long: `Delete a wiki page and its history. A page with subpages needs --children:
keep (they move to the top level) or delete (they go too).`,
	Example: `  opcli wiki delete old-notes -p demo-project --yes
  opcli wiki delete manual -p demo-project --children keep --yes`,
	Params: []Param{
		{Name: "slug", Kind: String, Required: true, Positional: true, Desc: "Page slug (or its URL)"},
		pWikiProject,
		{Name: "children", Kind: String, Enum: []string{"keep", "delete"}, Desc: "What to do with subpages: keep (move to top level) or delete"},
	},
	Safety: Destructive,
	Run: func(ctx context.Context, e *Env, a Args) (any, error) {
		w, err := e.openWiki(ctx, a.String("project"))
		if err != nil {
			return nil, err
		}
		defer w.close(ctx)
		pg, ok := w.bySlg[normSlug(a.String("slug"))]
		if !ok { // never delete by title: titles repeat
			return nil, fmt.Errorf("no wiki page with slug %q in project %d (see `opcli wiki list`)", a.String("slug"), w.pid)
		}
		form := url.Values{}
		if len(pg.Children) > 0 {
			switch a.String("children") {
			case "keep":
				form.Set("todo", "nullify")
			case "delete":
				form.Set("todo", "destroy")
			default:
				return nil, fmt.Errorf("%q has %d subpages (%s): pass --children keep or --children delete",
					pg.Slug, len(pg.Children), strings.Join(pg.Children, ", "))
			}
		}
		_, _, csrf, err := w.meta(ctx, pg.Slug)
		if err != nil {
			return nil, err
		}
		form.Set("authenticity_token", csrf)
		res, err := w.s.Submit(ctx, http.MethodDelete, w.pagePath(pg.Slug), form)
		if err != nil {
			return nil, err
		}
		if !e.DryRun {
			if err := refused(res, "delete the page"); err != nil {
				return nil, err
			}
		}
		msg := fmt.Sprintf("Deleted wiki page %q", pg.Slug)
		if len(pg.Children) > 0 {
			msg += fmt.Sprintf(" (%d subpages %s)", len(pg.Children), map[string]string{"keep": "moved to the top level", "delete": "deleted"}[a.String("children")])
		}
		return &Message{OK: true, Message: msg}, nil
	},
}
