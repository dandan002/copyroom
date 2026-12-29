// Going from a list to one of its things and back, the row and the title are the same thing, so one becomes the other.
// Browsers that can't do this between pages just open the page. This runs before the page is drawn, so it's on its own.
(() => {
  const still = matchMedia("(prefers-reduced-motion: reduce)");
  // The docs' website has a page for each language, and changing language is staying where you are.
  const place = (path) => path.replace(/^\/python(?=\/|$)/, "") || "/";
  const path = (url) => { try { const u = new URL(url); return u.origin === location.origin ? u.pathname : ""; } catch { return ""; } };
  const row = (to) => [...document.querySelectorAll("li[data-href]")].find((r) => r.dataset.href === to)?.querySelector("a");
  const name = (other, transition) => {
    const it = row(other) || (other && other === document.querySelector(".back")?.getAttribute("href") ? document.querySelector("h1") : null);
    if (!it) return;
    it.style.viewTransitionName = "title";
    transition.finished.finally(() => { it.style.viewTransitionName = ""; });
  };
  const go = (other, transition) => { if (place(other) === place(location.pathname)) transition.types?.add("same"); else if (!still.matches) name(other, transition); };

  // What's kept for the visit: whether it's begun, and whether the page is reloading by itself.
  const kept = (name, value) => { try { const was = sessionStorage[name]; if (value) sessionStorage[name] = value; else delete sessionStorage[name]; return was; } catch {} };
  const begun = kept("seen", 1), quiet = kept("quiet");
  const now = self.navigation?.activation, from = path(now?.from?.url || document.referrer), how = now?.navigationType || performance.getEntriesByType("navigation")[0]?.type;
  const again = how === "reload", back = how === "traverse" || how === "back_forward";
  // Opening the site, signing in and reloading bring in everything. After that only the page's parts arrive, one by one, and not
  // when you go back to it or do something on it.
  const fresh = again ? !quiet : !back && (from ? /^\/dashboard\/login/.test(from) : !!now || !begun);
  const root = document.documentElement;
  // The chart draws itself then, not every time it's passed.
  if (fresh || !begun) root.classList.add("first");
  if (!still.matches && (fresh || !again && !back && place(from) !== place(location.pathname))) {
    root.classList.add("arrive"); if (fresh) root.classList.add("fresh");
    addEventListener("DOMContentLoaded", () => setTimeout(() => root.classList.remove("arrive", "fresh"), 1400));
  }

  addEventListener("pageswap", (e) => { if (e.viewTransition) go(path(e.activation?.entry?.url), e.viewTransition); });
  addEventListener("pagereveal", (e) => { if (e.viewTransition) go(path(self.navigation?.activation?.from?.url), e.viewTransition); });
})();
