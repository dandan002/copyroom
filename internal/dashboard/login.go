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
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dandan002/copyroom/internal/netaddr"
	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
)

const (
	sessionFor      = 30 * 24 * time.Hour
	passwordSetting = "dashboard-password"
	minPassword     = 10
)

// secure is whether the session cookie needs https. Not when the browser is on the server itself at http://localhost, as
// it says when signing in, since some browsers won't keep such a cookie there. A proxy can change the Host, but not that.
func (d *Dashboard) secure(r *http.Request) bool {
	if !strings.HasPrefix(d.cfg.BaseURL, "https://") {
		return false
	}
	o, err := url.Parse(r.Header.Get("Origin"))
	return err != nil || o.Scheme != "http" || netaddr.LocalBase(&http.Request{Host: o.Host}) == ""
}

func (d *Dashboard) cookieName(r *http.Request) string {
	if d.secure(r) {
		return "__Host-copyroom"
	}
	return "copyroom"
}

// session is the hash of the reader's session, and whether they're signed in.
func (d *Dashboard) session(r *http.Request) ([]byte, bool) {
	// On the server itself, the cookie may be either, and one left from before can't be allowed to hide the other.
	names := []string{"__Host-copyroom"}
	if netaddr.LocalBase(r) != "" || !strings.HasPrefix(d.cfg.BaseURL, "https://") {
		names = append(names, "copyroom")
	}
	var first []byte
	for _, name := range names {
		c, err := r.Cookie(name)
		if err != nil {
			continue
		}
		hash := secret.Hash(c.Value)
		if ok, err := d.store.HasSession(r.Context(), hash); err == nil && ok {
			return hash, true
		}
		if first == nil {
			first = hash
		}
	}
	return first, false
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
	http.SetCookie(w, &http.Cookie{Name: d.cookieName(r), Value: token, Path: "/", MaxAge: int(sessionFor.Seconds()), HttpOnly: true, Secure: d.secure(r), SameSite: http.SameSiteLaxMode})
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
	// Counted before the password is checked, or many at once would all get in before the first was found to be wrong.
	if !d.tries.Take(from) {
		v.Error = "Too many attempts. Wait a few minutes or use a sign-in link."
		return d.render(w, r, http.StatusTooManyRequests, "login", v)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(r.PostFormValue("password"))) != nil {
		d.log.Warn("wrong dashboard password")
		v.Error = "Wrong password."
		return d.render(w, r, http.StatusUnauthorized, "login", v)
	}
	d.tries.Forget(from)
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
	http.SetCookie(w, &http.Cookie{Name: d.cookieName(r), Path: "/", MaxAge: -1, HttpOnly: true, Secure: d.secure(r), SameSite: http.SameSiteLaxMode})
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
