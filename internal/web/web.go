// Package web drives OpenProject's web UI for what API v3 lacks (the wiki):
// a cookie session opened with the user's login and password, HTML forms
// read and submitted with their CSRF token.
//
// This is not a public contract: field names come from the HTML of the
// OpenProject version it was written against (17.x) and may change.
package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/carlosprados/openproject-cli/internal/client"
)

// ErrNoCredentials is returned when no login and password are configured.
var ErrNoCredentials = errors.New("this command drives OpenProject's web UI (API v3 has no wiki) and needs a login: " +
	"set OPENPROJECT_USERNAME and OPENPROJECT_PASSWORD (from a secret manager, not a file)")

// errThrottled: OpenProject bans an account's web logins for 30 minutes
// after 20 attempts in a minute, browser included. Never retry on it.
var errThrottled = errors.New("OpenProject is refusing logins for this account (too many attempts): wait before trying again, " +
	"and do not retry in a loop: past 20 attempts a minute it blocks the account's web login, browser included, for 30 minutes")

// Session is a logged-in browser session. The session cookie is kept in
// the user's cache directory (0600) between runs, so scripts do not log in
// once per command; the password is never stored.
type Session struct {
	BaseURL   string
	User      string
	Password  string
	UserAgent string
	// DryRun, when set, records submissions instead of sending them;
	// pages are still read.
	DryRun *client.Recorder
	// CacheFile holds the session cookie; empty disables the cache.
	CacheFile string

	jar      *cookiejar.Jar
	follow   *http.Client // follows redirects (reads, login)
	noFollow *http.Client // stops at the first redirect (submissions)
	loggedIn bool
	cached   bool // the session came from the cache and may have expired
}

// Page is a response.
type Page struct {
	Status      int
	ContentType string
	Body        []byte
	// URL is the final URL after redirects.
	URL *url.URL
	// Location is the redirect target of a submission, if any.
	Location string
}

// New builds a session; it logs in on first use. The cookie cache is
// <user cache dir>/opcli/web-session-<hash of URL and user>.json.
func New(baseURL, user, password string) *Session {
	jar, _ := cookiejar.New(nil)
	s := &Session{
		BaseURL:  strings.TrimRight(baseURL, "/"),
		User:     user,
		Password: password,
		jar:      jar,
		follow:   &http.Client{Jar: jar, Timeout: client.RequestTimeout},
		noFollow: &http.Client{Jar: jar, Timeout: client.RequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if dir, err := os.UserCacheDir(); err == nil && user != "" {
		sum := sha256.Sum256([]byte(s.BaseURL + "\x00" + user))
		s.CacheFile = filepath.Join(dir, "opcli", "web-session-"+hex.EncodeToString(sum[:8])+".json")
	}
	return s
}

func (s *Session) do(ctx context.Context, c *http.Client, method, path string, form url.Values) (*Page, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "text/html,text/plain;q=0.9,*/*;q=0.8")
	if s.UserAgent != "" {
		req.Header.Set("User-Agent", s.UserAgent)
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach OpenProject at %s: %w", s.BaseURL, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	return &Page{Status: res.StatusCode, ContentType: res.Header.Get("Content-Type"), Body: data,
		URL: res.Request.URL, Location: res.Header.Get("Location")}, nil
}

// Login opens the session: from the cache when there is one, else with the
// login form. It fails on a wrong login, and when the account needs a second
// factor or a password change, which a script cannot give.
func (s *Session) Login(ctx context.Context) error {
	if s.loggedIn {
		return nil
	}
	if s.User == "" || s.Password == "" {
		return ErrNoCredentials
	}
	if s.loadCookies() {
		s.loggedIn, s.cached = true, true
		return nil
	}
	return s.login(ctx)
}

func (s *Session) login(ctx context.Context) error {
	s.dropCookies()
	p, err := s.do(ctx, s.follow, http.MethodGet, "/login", nil)
	if err != nil {
		return err
	}
	f := FindForm(p.Body, func(f *Form) bool { return f.Action == "/login" && f.Has("username") })
	if f == nil {
		return fmt.Errorf("login: no login form at %s/login (single sign-on only?)", s.BaseURL)
	}
	f.Set("username", s.User)
	f.Set("password", s.Password)
	p, err = s.do(ctx, s.follow, http.MethodPost, "/login", f.Values)
	if err != nil {
		return err
	}
	switch path := p.URL.Path; {
	case p.Status == http.StatusTooManyRequests:
		return errThrottled
	case strings.Contains(path, "two_factor"):
		return errors.New("login: this account needs a second factor (2FA), which opcli cannot provide")
	case strings.HasPrefix(path, "/account/change_password"):
		return errors.New("login: OpenProject asks to change the password first: do it in the browser")
	case path == "/login" || p.Status >= 400:
		msg := strings.Join(Errors(p.Body), "; ")
		if msg == "" {
			msg = "wrong login or password"
		}
		return fmt.Errorf("login as %s failed (do not retry blindly: repeated failures block the account): %s", s.User, msg)
	}
	s.loggedIn, s.cached = true, false
	s.saveCookies()
	return nil
}

// Get reads a page, following redirects. A cached session that turns out
// expired is replaced by a new login once.
func (s *Session) Get(ctx context.Context, path string) (*Page, error) {
	if err := s.Login(ctx); err != nil {
		return nil, err
	}
	p, err := s.do(ctx, s.follow, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if p.URL.Path == "/login" && s.cached {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
		if p, err = s.do(ctx, s.follow, http.MethodGet, path, nil); err != nil {
			return nil, err
		}
	}
	if p.URL.Path == "/login" {
		return nil, fmt.Errorf("%s: the session was refused (no permission?)", path)
	}
	return p, nil
}

// Submit posts a form without following its redirect: Location tells where
// the server went (a new page's address). method is the Rails method
// (POST, PUT, PATCH, DELETE), sent as _method. In a dry run it records the
// request and returns a Page with status 0.
func (s *Session) Submit(ctx context.Context, method, path string, form url.Values) (*Page, error) {
	if err := s.Login(ctx); err != nil {
		return nil, err
	}
	form = cloneValues(form)
	if method != http.MethodPost {
		form.Set("_method", strings.ToLower(method))
	}
	if s.DryRun != nil {
		body := map[string]any{}
		for k, v := range form {
			if k == "authenticity_token" || k == "_method" {
				continue
			}
			if len(v) == 1 {
				body[k] = v[0]
			} else {
				body[k] = v
			}
		}
		s.DryRun.Requests = append(s.DryRun.Requests, client.Recorded{Method: method, Path: path, Body: body})
		return &Page{}, nil
	}
	p, err := s.do(ctx, s.noFollow, http.MethodPost, path, form)
	if err == nil && p.Status >= 300 && p.Status < 400 {
		if u, _ := url.Parse(p.Location); u != nil && u.Path == "/login" {
			return nil, fmt.Errorf("%s: the session was refused (logged out or no permission)", path)
		}
	}
	return p, err
}

// Close keeps the session cookie for the next run.
func (s *Session) Close() {
	if s.loggedIn {
		s.saveCookies()
	}
}

type cachedCookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (s *Session) base() *url.URL {
	u, _ := url.Parse(s.BaseURL + "/")
	return u
}

func (s *Session) loadCookies() bool {
	if s.CacheFile == "" {
		return false
	}
	data, err := os.ReadFile(s.CacheFile)
	if err != nil {
		return false
	}
	var cs []cachedCookie
	if json.Unmarshal(data, &cs) != nil || len(cs) == 0 {
		return false
	}
	var hc []*http.Cookie
	for _, c := range cs {
		hc = append(hc, &http.Cookie{Name: c.Name, Value: c.Value, Path: "/"})
	}
	s.jar.SetCookies(s.base(), hc)
	return true
}

func (s *Session) saveCookies() {
	if s.CacheFile == "" {
		return
	}
	var cs []cachedCookie
	for _, c := range s.jar.Cookies(s.base()) {
		cs = append(cs, cachedCookie{Name: c.Name, Value: c.Value})
	}
	data, _ := json.Marshal(cs)
	if os.MkdirAll(filepath.Dir(s.CacheFile), 0o700) != nil {
		return
	}
	_ = os.WriteFile(s.CacheFile, data, 0o600)
}

func (s *Session) dropCookies() {
	jar, _ := cookiejar.New(nil)
	s.jar = jar
	s.follow.Jar, s.noFollow.Jar = jar, jar
	if s.CacheFile != "" {
		_ = os.Remove(s.CacheFile)
	}
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}
