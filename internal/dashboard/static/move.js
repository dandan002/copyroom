// Going from a list to one of its things and back, the row and the title are the same thing, so one becomes the other.
// Browsers that can't do this between pages just open the page. This runs before the page is drawn, so it's on its own.
(() => {
  // The chart draws itself once a visit, not every time it's passed.
  try { if (location.pathname === "/dashboard" && !sessionStorage.seen) { sessionStorage.seen = 1; document.documentElement.classList.add("first"); } } catch {}

  const still = matchMedia("(prefers-reduced-motion: reduce)");
  // The docs' website has a page for each language, and changing language is staying where you are.
  const place = (path) => path.replace(/^\/python(?=\/|$)/, "") || "/";
  const path = (url) => { try { return new URL(url).pathname; } catch { return ""; } };
  const row = (to) => [...document.querySelectorAll("li[data-href]")].find((r) => r.dataset.href === to)?.querySelector("a");
  const name = (other, transition) => {
    const it = row(other) || (other && other === document.querySelector(".back")?.getAttribute("href") ? document.querySelector("h1") : null);
    if (!it) return;
    it.style.viewTransitionName = "title";
    transition.finished.finally(() => { it.style.viewTransitionName = ""; });
  };
  const go = (other, transition) => { if (place(other) === place(location.pathname)) transition.types?.add("same"); else if (!still.matches) name(other, transition); };

  // A page's parts arrive one by one when you come to it, but not when you go back to it, reload it, or do something on it.
  const from = path(self.navigation?.activation?.from?.url || document.referrer), how = self.navigation?.activation?.navigationType || performance.getEntriesByType("navigation")[0]?.type;
  if (!still.matches && !["reload", "traverse", "back_forward"].includes(how) && (!from || place(from) !== place(location.pathname))) {
    const root = document.documentElement;
    root.classList.add("arrive");
    addEventListener("DOMContentLoaded", () => setTimeout(() => root.classList.remove("arrive"), 1200));
  }

  addEventListener("pageswap", (e) => { if (e.viewTransition) go(path(e.activation?.entry?.url), e.viewTransition); });
  addEventListener("pagereveal", (e) => { if (e.viewTransition) go(path(self.navigation?.activation?.from?.url), e.viewTransition); });
})();
