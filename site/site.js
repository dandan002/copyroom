// Everything reads without this: it only switches tabs, copies, and moves things.
{
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches;

  // What starts below the screen rises in as it's reached. Things side by side follow one another.
  if (!still) {
    const seen = new IntersectionObserver((all) => {
      let i = 0;
      for (const { isIntersecting, target } of all) if (isIntersecting) {
        seen.unobserve(target); target.style.setProperty("--i", i++); target.classList.replace("wait", "rise");
        target.addEventListener("animationend", (e) => { if (e.target === target) target.classList.remove("rise"); });
      }
    }, { rootMargin: "99999px 0px -8% 0px" }); // Anything already passed counts as reached.
    for (const el of document.querySelectorAll(".facts > li, main h2, .ways > .try, .grid > li, .route > *, .post, .asked > .panel")) {
      if (el.closest(".post") && !el.matches(".post") || el.getBoundingClientRect().top < innerHeight) continue;
      el.classList.add("wait"); seen.observe(el);
    }
  }

  for (const list of document.querySelectorAll("[role=tablist]")) {
    const tabs = [...list.children], thumb = document.createElement("i"), place = () => { const t = tabs.find((t) => t.ariaSelected === "true"); thumb.style.setProperty("--x", `${t.offsetLeft}px`); thumb.style.setProperty("--w", `${t.offsetWidth}px`); };
    thumb.className = "thumb"; thumb.setAttribute("role", "presentation"); list.prepend(thumb); list.classList.add("slides"); place(); new ResizeObserver(place).observe(tabs[0]);
    const pick = (tab) => { for (const t of tabs) { const on = t === tab; t.ariaSelected = String(on); t.tabIndex = on ? 0 : -1; document.getElementById(t.getAttribute("aria-controls")).hidden = !on; if (on) document.getElementById(t.getAttribute("aria-controls")).classList.add("shown"); } place(); };
    for (const tab of tabs) tab.addEventListener("click", () => { pick(tab); tab.scrollIntoView({ block: "nearest", inline: "nearest" }); });
    list.addEventListener("keydown", (e) => {
      const at = tabs.indexOf(document.activeElement), to = { ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: tabs.length - 1 }[e.key];
      if (at < 0 || to === undefined) return;
      e.preventDefault(); const tab = tabs.at(to % tabs.length); pick(tab); tab.focus();
    });
  }

  const icon = document.getElementById("copy-icon");
  for (const pre of document.querySelectorAll(".code pre")) {
    const b = document.createElement("button"); b.type = "button"; b.className = "copy"; b.setAttribute("aria-label", "Copy"); b.append(icon.content.cloneNode(true)); pre.after(b);
    b.addEventListener("click", async () => {
      try { await navigator.clipboard.writeText(pre.textContent); } catch { getSelection().selectAllChildren(pre); return; }
      b.classList.add("copied"); b.setAttribute("aria-label", "Copied"); setTimeout(() => { b.classList.remove("copied"); b.setAttribute("aria-label", "Copy"); }, 1600);
    });
  }

  // New mail lands at the top and the oldest leaves, while someone's looking. The list stays the same height.
  const mail = document.querySelector(".stage .mail");
  if (!still) {
    let seen = false, left = mail.children.length;
    new IntersectionObserver(([e]) => { seen = e.isIntersecting; }, { threshold: .4 }).observe(mail);
    const timer = setInterval(() => {
      if (!seen || document.hidden) return;
      if (!left--) return clearInterval(timer);
      const row = mail.lastElementChild; row.classList.remove("new"); void row.offsetWidth; row.classList.add("new"); row.lastElementChild.textContent = "now"; mail.prepend(row);
      [...mail.children].slice(1).forEach((r, i) => { r.lastElementChild.textContent = `${(i + 1) * 3}m`; });
    }, 4200);
  }
}
