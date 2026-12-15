package web

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Parse parses an HTML document; it never fails (the parser recovers).
func Parse(body []byte) *html.Node {
	n, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return &html.Node{Type: html.DocumentNode}
	}
	return n
}

// Walk visits n and its descendants depth first; fn returning false skips
// the children of that node.
func Walk(n *html.Node, fn func(*html.Node) bool) {
	if !fn(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		Walk(c, fn)
	}
}

// Attr returns an attribute of n.
func Attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// HasAttr reports whether n has the attribute.
func HasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// HasClass reports whether n's class list contains c.
func HasClass(n *html.Node, c string) bool {
	for _, x := range strings.Fields(Attr(n, "class")) {
		if x == c {
			return true
		}
	}
	return false
}

// IsElement reports whether n is the element tag.
func IsElement(n *html.Node, tag string) bool { return n.Type == html.ElementNode && n.Data == tag }

// Text returns the text of n, whitespace collapsed.
func Text(n *html.Node) string {
	var b strings.Builder
	Walk(n, func(c *html.Node) bool {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
			b.WriteByte(' ')
		}
		return c.Type != html.ElementNode || (c.Data != "script" && c.Data != "style" && c.Data != "svg" && c.Data != "button")
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

// rawText returns the text of n as is (textarea content).
func rawText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

// Meta returns the content of <meta name=...>.
func Meta(body []byte, name string) string {
	out := ""
	Walk(Parse(body), func(n *html.Node) bool {
		if out == "" && IsElement(n, "meta") && Attr(n, "name") == name {
			out = Attr(n, "content")
		}
		return out == ""
	})
	return out
}

// Option is one choice of a select.
type Option struct {
	Value    string
	Text     string
	Selected bool
}

// Form is an HTML form with the values a browser would submit unchanged.
type Form struct {
	Action string
	// Method is the Rails method: the _method field, else the method
	// attribute, upper case.
	Method  string
	Values  url.Values
	Options map[string][]Option
}

// Has reports whether the form has a field.
func (f *Form) Has(name string) bool { _, ok := f.Values[name]; return ok || f.Options[name] != nil }

// Get returns a field's value (the last one, as Rails reads it).
func (f *Form) Get(name string) string {
	v := f.Values[name]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

// Set replaces a field's value.
func (f *Form) Set(name, value string) { f.Values.Set(name, value) }

// Forms returns every form of the document.
func Forms(body []byte) []*Form {
	var out []*Form
	Walk(Parse(body), func(n *html.Node) bool {
		if IsElement(n, "form") {
			out = append(out, readForm(n))
			return false
		}
		return true
	})
	return out
}

// FindForm returns the first form that matches.
func FindForm(body []byte, match func(*Form) bool) *Form {
	for _, f := range Forms(body) {
		if match(f) {
			return f
		}
	}
	return nil
}

func readForm(n *html.Node) *Form {
	f := &Form{Action: Attr(n, "action"), Method: strings.ToUpper(Attr(n, "method")), Values: url.Values{}, Options: map[string][]Option{}}
	if f.Method == "" {
		f.Method = "GET"
	}
	Walk(n, func(c *html.Node) bool {
		if c.Type != html.ElementNode {
			return true
		}
		name := Attr(c, "name")
		switch c.Data {
		case "input":
			if name == "" || HasAttr(c, "disabled") {
				return false
			}
			switch strings.ToLower(Attr(c, "type")) {
			case "submit", "button", "image", "file", "reset":
			case "checkbox", "radio":
				if HasAttr(c, "checked") {
					f.Values.Add(name, valueOr(c, "on"))
				}
			default:
				f.Values.Add(name, Attr(c, "value"))
			}
		case "textarea":
			if name != "" {
				f.Values.Add(name, rawText(c))
			}
			return false
		case "select":
			if name == "" {
				return false
			}
			var opts []Option
			Walk(c, func(o *html.Node) bool {
				if IsElement(o, "option") {
					text := Text(o)
					v := text
					if HasAttr(o, "value") {
						v = Attr(o, "value")
					}
					opts = append(opts, Option{Value: v, Text: rawText(o), Selected: HasAttr(o, "selected")})
				}
				return true
			})
			f.Options[name] = opts
			for _, o := range opts {
				if o.Selected {
					f.Values.Add(name, o.Value)
				}
			}
			if !anySelected(opts) && len(opts) > 0 && !HasAttr(c, "multiple") {
				f.Values.Add(name, opts[0].Value) // what a browser sends
			}
			return false
		}
		return true
	})
	if m := f.Get("_method"); m != "" {
		f.Method = strings.ToUpper(m)
	}
	return f
}

func valueOr(n *html.Node, def string) string {
	if HasAttr(n, "value") {
		return Attr(n, "value")
	}
	return def
}

func anySelected(opts []Option) bool {
	for _, o := range opts {
		if o.Selected {
			return true
		}
	}
	return false
}

// Errors returns the error messages a page shows: form validation and
// flash banners.
func Errors(body []byte) []string {
	var out []string
	seen := map[string]bool{}
	Walk(Parse(body), func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		cls := Attr(n, "class")
		isErr := HasClass(n, "FormControl-inlineValidation") || HasClass(n, "errorExplanation") ||
			(strings.Contains(cls, "flash") && strings.Contains(cls, "error")) ||
			(HasClass(n, "op-toast") && strings.Contains(cls, "-error"))
		if !isErr {
			return true
		}
		if HasAttr(n, "hidden") {
			return false
		}
		if t := Text(n); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
		return false
	})
	return out
}
