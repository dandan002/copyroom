package dashboard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dandan002/mailsend/internal/netaddr"
	"github.com/dandan002/mailsend/internal/secret"
	"github.com/dandan002/mailsend/internal/store"
)

const (
	sessionFor      = 30 * 24 * time.Hour
	passwordSetting = "dashboard-password"
	minPassword     = 10
)

func (d *Dashboard) secure() bool { return strings.HasPrefix(d.cfg.BaseURL, "https://") }

func (d *Dashboard) cookieName() string {
	if d.secure() {
		return "__Host-mailsend"
	}
	return "mailsend"
}

// session is the hash of the reader's session, and whether they're signed in.
func (d *Dashboard) session(r *http.Request) ([]byte, bool) {
	c, err := r.Cookie(d.cookieName())
	if err != nil {
		return nil, false
	}
	hash := secret.Hash(c.Value)
	ok, err := d.store.HasSession(r.Context(), hash)
	return hash, err == nil && ok
}

func (d *Dashboard) signedIn(fn page) page {
	return func(w http.ResponseWriter, r *http.Request) error {
		if _, ok := d.session(r); ok {
			return fn(w, r)
		}
		to := "/dashboard/login"
		if r.Method == http.MethodGet && r.URL.Path != "/dashboard" {
			to += "?next=" + url.QueryEscape(r.URL.RequestURI())
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return nil
	}
}

func (d *Dashboard) signIn(w http.ResponseWriter, r *http.Request) error {
	token := secret.NewToken("")
	if err := d.store.AddSession(r.Context(), secret.Hash(token), time.Now().Add(sessionFor)); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: d.cookieName(), Value: token, Path: "/", MaxAge: int(sessionFor.Seconds()), HttpOnly: true, Secure: d.secure(), SameSite: http.SameSiteLaxMode})
	return nil
}

// passwordHash is the saved one, or nil when none has been chosen.
func (d *Dashboard) passwordHash(r *http.Request) ([]byte, error) {
	sealed, err := d.store.Setting(r.Context(), passwordSetting)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.box.Open(sealed, "setting:"+passwordSetting)
}

func (d *Dashboard) login(w http.ResponseWriter, r *http.Request) error {
	next := r.FormValue("next")
	// Only ever back into the dashboard.
	if next != "/dashboard" && !strings.HasPrefix(next, "/dashboard/") && !strings.HasPrefix(next, "/dashboard?") {
		next = "/dashboard"
	}
	if _, ok := d.session(r); ok {
		return done(w, r, next, "")
	}
	hash, err := d.passwordHash(r)
	if err != nil {
		return err
	}
	v := view{Title: "Sign in", D: map[string]any{"HasPassword": hash != nil, "Next": next}}
	if r.Method == http.MethodGet || hash == nil {
		return d.render(w, r, http.StatusOK, "login", v)
	}
	from := d.visitor(r)
	if !d.tries.take(from) {
		v.Error = "Too many attempts. Wait a few minutes or use a sign-in link."
		return d.render(w, r, http.StatusTooManyRequests, "login", v)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(r.PostFormValue("password"))) != nil {
		d.log.Warn("wrong dashboard password")
		v.Error = "Wrong password."
		return d.render(w, r, http.StatusUnauthorized, "login", v)
	}
	d.tries.right(from)
	if err := d.signIn(w, r); err != nil {
		return err
	}
	return done(w, r, next, "")
}

// loginLink signs in with a link from the command line. Opening it only shows a button, so that something fetching a
// preview of the link doesn't use it up.
func (d *Dashboard) loginLink(w http.ResponseWriter, r *http.Request) error {
	if r.Method == http.MethodGet {
		if _, ok := d.session(r); ok {
			return done(w, r, "/dashboard", "")
		}
		return d.render(w, r, http.StatusOK, "login", view{Title: "Sign in", D: map[string]any{"Link": true}})
	}
	ok, err := d.store.UseLoginLink(r.Context(), secret.Hash(r.PathValue("code")))
	if err != nil {
		return err
	}
	if !ok {
		return d.render(w, r, http.StatusUnauthorized, "login", view{Title: "Sign in", Error: "This link has been used or has expired.", D: map[string]any{"HasPassword": false}})
	}
	if err := d.signIn(w, r); err != nil {
		return err
	}
	hash, err := d.passwordHash(r)
	if err != nil {
		return err
	}
	if hash == nil {
		return done(w, r, "/dashboard/password", "")
	}
	return done(w, r, "/dashboard", "")
}

func (d *Dashboard) logout(w http.ResponseWriter, r *http.Request) error {
	hash, _ := d.session(r)
	if err := d.store.DeleteSession(r.Context(), hash); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: d.cookieName(), Path: "/", MaxAge: -1, HttpOnly: true, Secure: d.secure(), SameSite: http.SameSiteLaxMode})
	return done(w, r, "/dashboard/login", "")
}

func (d *Dashboard) password(w http.ResponseWriter, r *http.Request) error {
	hash, err := d.passwordHash(r)
	if err != nil {
		return err
	}
	v := view{Nav: "settings", Title: "Change password", D: map[string]any{"First": hash == nil}}
	if hash == nil {
		v.Title = "Set a password"
	}
	if r.Method == http.MethodGet {
		return d.render(w, r, http.StatusOK, "password", v)
	}
	chosen := r.PostFormValue("password")
	switch {
	case len([]rune(chosen)) < minPassword:
		v.Error = "Use at least 10 characters."
	case len(chosen) > 72:
		v.Error = "Use 72 characters or fewer."
	case chosen != r.PostFormValue("again"):
		v.Error = "Passwords don't match."
	}
	if v.Error != "" {
		return d.render(w, r, http.StatusBadRequest, "password", v)
	}
	hash, err = bcrypt.GenerateFromPassword([]byte(chosen), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := d.store.SetSetting(r.Context(), passwordSetting, d.box.Seal(hash, "setting:"+passwordSetting)); err != nil {
		return err
	}
	mine, _ := d.session(r)
	if err := d.store.DeleteOtherSessions(r.Context(), mine); err != nil {
		return err
	}
	if v.D.(map[string]any)["First"].(bool) {
		return done(w, r, "/dashboard", "")
	}
	return done(w, r, "/dashboard/settings", "password")
}

// tries slows down guessing: ten passwords in a quarter of an hour is the most from one address. Counting each address
// by itself keeps a stranger from locking out whoever runs the server.
type tries struct {
	mu    sync.Mutex
	times map[netip.Prefix][]time.Time
}

const (
	maxTries = 10
	triesFor = 15 * time.Minute
)

// take uses up a try, if there's one left. That's done before the password is checked, or many at once would all get in
// before the first was found to be wrong.
func (t *tries) take(from netip.Prefix) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, times := range t.times {
		times = slices.DeleteFunc(times, func(at time.Time) bool { return time.Since(at) > triesFor })
		if t.times[k] = times; len(times) == 0 {
			delete(t.times, k)
		}
	}
	if len(t.times[from]) >= maxTries {
		return false
	}
	if t.times == nil {
		t.times = map[netip.Prefix][]time.Time{}
	}
	t.times[from] = append(t.times[from], time.Now())
	return true
}

// right forgets the tries it took to get in.
func (t *tries) right(from netip.Prefix) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.times, from)
}

// visitor is where a request is from. What it says about that itself is only believed of the proxy in front.
func (d *Dashboard) visitor(r *http.Request) netip.Prefix {
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr().Unmap()
	if d.isProxy(r.Context(), ip) {
		// The last is the one the proxy added.
		said := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(said[len(said)-1])); err == nil {
			ip = a
		}
	}
	return netaddr.Network(ip)
}

func (d *Dashboard) isProxy(ctx context.Context, ip netip.Addr) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, p := range strings.Split(d.cfg.Proxy, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if in, err := netip.ParsePrefix(p); err == nil {
			if in.Contains(ip) {
				return true
			}
			continue
		}
		// An address is its own answer.
		found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", p)
		if slices.ContainsFunc(found, func(a netip.Addr) bool { return a.Unmap() == ip }) {
			return true
		}
	}
	return false
}
