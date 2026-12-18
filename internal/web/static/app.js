// Conveniences on top of the search form. The page works as a plain GET form
// without any of this.

const form = document.getElementById("search");
const input = form.elements.q;
const field = form.elements.field;
const searchButton = form.querySelector(".search-button");

field.addEventListener("change", () => {
  input.placeholder = field.selectedOptions[0].dataset.placeholder;
  input.focus();
});

form.querySelector(".clear").addEventListener("click", () => {
  input.value = "";
  input.focus();
});

const toggle = form.querySelector(".options-toggle");
const options = document.getElementById("options");
toggle.addEventListener("click", () => {
  options.hidden = !options.hidden;
  toggle.setAttribute("aria-expanded", String(!options.hidden));
});

// A search takes a few seconds, so show it is under way.
form.addEventListener("submit", () => searchButton.classList.add("loading"));
// Coming back to the page from history restores it as it was left.
window.addEventListener("pageshow", () => searchButton.classList.remove("loading"));

// Checkbox dropdowns: keep the summary in step and close on an outside click.
for (const dropdown of form.querySelectorAll("details.dropdown")) {
  const summary = dropdown.querySelector(".summary");
  dropdown.addEventListener("change", () => {
    const picked = [...dropdown.querySelectorAll("input:checked")].map((i) => i.dataset.label);
    summary.textContent = picked.length ? picked.join(", ") : summary.dataset.empty;
  });
}
document.addEventListener("click", (event) => {
  for (const open of document.querySelectorAll("details.dropdown[open]")) {
    if (!open.contains(event.target)) open.open = false;
  }
});
// Escape closes them too, leaving focus on the summary rather than on a
// checkbox that is no longer shown.
document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return;
  for (const open of document.querySelectorAll("details.dropdown[open]")) {
    const focused = open.contains(document.activeElement);
    open.open = false;
    if (focused) open.querySelector("summary").focus();
  }
});

// Changing the sort re-runs the search; the select belongs to the form.
document.getElementById("sort")?.addEventListener("change", () => form.requestSubmit());

// Density picker: a radio group in the ARIA pattern, so arrow keys, Home and
// End move the selection and only the selected density is a Tab stop. The
// choice is remembered in this browser; the page's inline script has already
// applied a saved one before the results rendered.
const density = document.querySelector(".density");
if (density) {
  const root = document.documentElement;
  const radios = [...density.querySelectorAll('[role="radio"]')];
  // The server marks the default as checked.
  const fallback = radios.find((r) => r.getAttribute("aria-checked") === "true");

  const select = (radio, { save = false, focus = false } = {}) => {
    root.dataset.density = radio.value;
    for (const r of radios) {
      r.setAttribute("aria-checked", String(r === radio));
      r.tabIndex = r === radio ? 0 : -1;
    }
    if (focus) radio.focus();
    if (save) {
      try {
        localStorage.setItem("roketto.density", radio.value);
      } catch {
        // Storage can be unavailable (private windows); the choice then lasts
        // only for this page.
      }
    }
  };

  density.addEventListener("click", (event) => {
    const radio = event.target.closest('[role="radio"]');
    if (radio) select(radio, { save: true });
  });

  density.addEventListener("keydown", (event) => {
    const last = radios.length - 1;
    const i = radios.findIndex((r) => r.getAttribute("aria-checked") === "true");
    const next = {
      ArrowRight: i >= last ? 0 : i + 1,
      ArrowDown: i >= last ? 0 : i + 1,
      ArrowLeft: i <= 0 ? last : i - 1,
      ArrowUp: i <= 0 ? last : i - 1,
      Home: 0,
      End: last,
    }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    select(radios[next], { save: true, focus: true });
  });

  select(radios.find((r) => r.value === root.dataset.density) ?? fallback);
  density.hidden = false;
}

// A cover that fails to load is dropped, revealing the "No Cover" placeholder.
document.addEventListener(
  "error",
  (event) => {
    if (event.target instanceof HTMLImageElement && event.target.closest(".cover")) {
      event.target.remove();
    }
  },
  true,
);

// Launches: a card's button downloads its book to the server's folder in the
// background. Without this script the button posts its form and the page comes
// back showing the launch; with it, the page stays put and follows every launch
// on the cards and in the launches status until it lands.
const downloads = document.body.dataset.downloads;
const panel = document.querySelector(".launches");
const panelToggle = panel.querySelector(".launches-toggle");
const panelBody = panel.querySelector(".launches-panel");
const panelList = panel.querySelector(".launches-list");
const panelCount = panel.querySelector(".launches-count");
const panelHeadline = panel.querySelector(".launches-headline");
const panelCurrent = panel.querySelector(".launches-current");
const panelProgress = panel.querySelector(".launches-progress");
const panelAllowance = panel.querySelector(".launches-allowance");
const panelClear = panel.querySelector(".launches-clear");
const announcer = document.querySelector(".announcer");

// The state each launch was last seen in, so that screen readers hear of a
// launch once, as it lands or fails, rather than of every launch on every
// refresh. Launches already over when the page opens are not news.
const seen = new Map();
const announce = (launches) => {
  const news = [];
  for (const launch of launches) {
    const before = seen.get(launch.id);
    seen.set(launch.id, launch.state);
    if (!before || before === launch.state) continue;
    const title = launch.title || launch.id;
    if (launch.state === "complete") news.push(`${title} is in Orbit.`);
    if (launch.state === "failed") news.push(`${title} failed to launch. ${launch.detail}`);
  }
  if (news.length > 0) announcer.textContent = news.join(" ");
};

// A landed book's button asks before launching the book again: a first click
// turns it into a yellow "Relaunch?", and a second, within a few seconds,
// downloads the book once more. Clicking anywhere else, or waiting, puts the
// button back.
const armed = new Map(); // button → the label and title to put back

const arm = (button) => {
  const label = button.querySelector(".label");
  armed.set(button, {
    label: label.textContent,
    title: button.title,
    timer: setTimeout(() => disarm(button), 5000),
  });
  button.dataset.armed = "";
  label.textContent = "Relaunch?";
  button.title = "Click again to download the book once more.";
};

const disarm = (button) => {
  const before = armed.get(button);
  if (!before) return;
  armed.delete(button);
  clearTimeout(before.timer);
  delete button.dataset.armed;
  button.querySelector(".label").textContent = before.label;
  button.title = before.title;
};

document.addEventListener("click", (event) => {
  for (const button of armed.keys()) {
    if (!button.contains(event.target)) disarm(button);
  }
});
document.addEventListener("focusout", (event) => disarm(event.target));

// A book not launched, as the server words it: what a card goes back to once
// its launch is forgotten.
const unlaunched = { state: "", label: "Launch to Orbit", percent: 0, active: false };

const showOnCard = (button, launch) => {
  // Still landed: leave the question up while it waits for an answer.
  if (armed.has(button) && launch.state === "complete") return;
  disarm(button);
  button.dataset.state = launch.state;
  button.disabled = launch.active;
  button.style.setProperty("--progress", `${launch.percent}%`);
  button.title = launch.detail ?? "";
  button.querySelector(".label").textContent = launch.label;
};

const showOnCards = (launch) => {
  for (const launchForm of document.querySelectorAll("form.launch")) {
    if (launchForm.elements.md5.value === launch.id) showOnCard(launchForm.querySelector("button"), launch);
  }
};

// showAllowance says how many downloads the account had left when Z-Library
// last counted them, and when that was: roketto asks only on handing out a
// file, so the number can be some hours old.
const showAllowance = (allowance) => {
  panelAllowance.hidden = !allowance;
  if (!allowance) return;
  const { left, perDay } = allowance;
  const at = new Date(allowance.at);
  const when =
    at.toDateString() === new Date().toDateString()
      ? at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
      : at.toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
  const count = perDay ? `${left} of ${perDay} downloads` : `${left} download${left === 1 ? "" : "s"}`;
  panelAllowance.textContent = `${count} left · as of ${when}`;
  panelAllowance.toggleAttribute("data-none", left === 0);
};

// showInPanel sums the launches up in the status, with the launch under way
// (or else the latest) and the progress of all those in flight, and lists
// every one in its panel.
const showInPanel = (launches) => {
  panel.hidden = launches.length === 0;
  const active = launches.filter((l) => l.active);
  const landed = launches.filter((l) => l.state === "complete").length;
  const failed = launches.filter((l) => l.state === "failed").length;
  const headline =
    active.length > 0
      ? `${active.length} in flight`
      : [landed && `${landed} in Orbit`, failed && `${failed} failed`].filter(Boolean).join(" · ");
  const current = active.find((l) => l.state === "downloading") ?? active[0] ?? launches[0];
  const progress = active.reduce((sum, l) => sum + l.percent, 0) / (active.length || 1);
  panelHeadline.textContent = headline;
  panelCurrent.textContent = current ? `${current.title || current.id} · ${current.label}` : "";
  panelProgress.style.setProperty("--progress", `${progress}%`);
  panel.toggleAttribute("data-active", active.length > 0);
  panelCount.textContent = active.length || "";
  panelToggle.setAttribute("aria-label", `Launches: ${headline}`);
  panelClear.hidden = landed + failed === 0;
  if (launches.length === 0) openPanel(false);

  const list = launches.map(listItem);
  for (const id of items.keys()) {
    if (!launches.some((l) => l.id === id)) items.delete(id);
  }
  // Put in order only when the order changed, so that an item whose button
  // is being clicked is not taken out from under the click.
  if (list.length !== panelList.children.length || list.some((item, i) => panelList.children[i] !== item)) {
    panelList.replaceChildren(...list);
  }
};

// The panel's item for each launch, kept from one refresh to the next. Its
// button cancels a launch in flight or retries a failed one.
const items = new Map();
const listItem = (launch) => {
  let item = items.get(launch.id);
  if (!item) {
    item = document.createElement("li");
    item.dataset.id = launch.id;
    item.innerHTML =
      '<span class="launch-title"></span><span class="launch-status"></span>' +
      '<button type="button" class="launch-action"></button><span class="launch-bar"></span>';
    items.set(launch.id, item);
  }
  item.dataset.state = launch.state;
  const title = item.querySelector(".launch-title");
  title.textContent = title.title = launch.title || launch.id;
  item.querySelector(".launch-status").textContent = launch.detail || launch.label;
  item.querySelector(".launch-bar").style.setProperty("--progress", `${launch.percent}%`);
  const action = item.querySelector(".launch-action");
  const verb = launch.active ? "Cancel" : launch.state === "failed" ? "Retry" : "";
  action.hidden = !verb;
  action.textContent = verb;
  action.dataset.action = verb.toLowerCase();
  action.setAttribute("aria-label", `${verb} ${title.textContent}`);
  return item;
};

// refresh shows every launch, reporting whether any is still in flight. It
// throws when the launches cannot be had: offline, the server restarting, or
// the sign-in in front of the page expired and answering with its own page.
const refresh = async () => {
  const response = await fetch(downloads, { headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(response.statusText);
  const { launches, allowance } = await response.json();
  const byId = new Map(launches.map((l) => [l.id, l]));
  for (const launchForm of document.querySelectorAll("form.launch")) {
    const id = launchForm.elements.md5.value;
    showOnCard(launchForm.querySelector("button"), byId.get(id) ?? { ...unlaunched, id });
  }
  showInPanel(launches);
  showAllowance(allowance);
  announce(launches);
  return launches.some((l) => l.active);
};

// visible resolves once the tab is in view, so a hidden tab stops asking and
// catches up as soon as it is looked at again.
const visible = () =>
  new Promise((resolve) => {
    if (!document.hidden) return resolve();
    const shown = () => {
      if (document.hidden) return;
      document.removeEventListener("visibilitychange", shown);
      resolve();
    };
    document.addEventListener("visibilitychange", shown);
  });

// pause waits ms, or less if wake is called first.
let wake = () => {};
const pause = (ms) =>
  new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    wake = () => {
      clearTimeout(timer);
      resolve();
    };
  });

// follow refreshes every second while any launch is in flight. A refresh that
// fails is tried again, waiting twice as long each time up to half a minute,
// so that a server restarting under a launch is followed again once it is
// back. A launch made meanwhile wakes it to look at once, and to look again
// even if the refresh under way, asked before the launch, found none in
// flight.
let following = false;
let woken = false;
const follow = async () => {
  if (following) {
    woken = true;
    return wake();
  }
  following = true;
  for (let wait = 1000; ; ) {
    woken = false;
    try {
      if (!(await refresh()) && !woken) break;
      wait = 1000;
    } catch {
      wait = Math.min(wait * 2, 30000);
    }
    await pause(wait);
    await visible();
  }
  following = false;
};

// toast shows why a launch could not start, for a few seconds: a button's
// tooltip would never be seen on a phone.
const toastBox = document.querySelector(".toast");
let toastTimer;
const toast = (message) => {
  toastBox.hidden = false;
  toastBox.textContent = message;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (toastBox.hidden = true), 6000);
};

// ask sends a change to the launches. It returns roketto's answer, or shows
// why there is none and returns null. A successful answer that is neither
// JSON nor empty comes from the sign-in in front of roketto, answering for it.
const ask = async (url, options) => {
  let problem = "roketto could not be reached. Reload the page and try again.";
  try {
    const response = await fetch(url, { ...options, headers: { Accept: "application/json" } });
    const json = response.headers.get("Content-Type")?.startsWith("application/json");
    if (response.ok && (json || response.status === 204)) return response;
    if (!response.ok) {
      problem = (await response.text()).trim() || `roketto answered ${response.status} ${response.statusText}.`;
    }
  } catch {
    // Offline.
  }
  toast(problem);
  return null;
};

document.addEventListener("submit", async (event) => {
  const launchForm = event.target.closest("form.launch");
  if (!launchForm) return;
  event.preventDefault();
  const button = launchForm.querySelector("button");
  const relaunch = armed.has(button);
  if (button.dataset.state === "complete" && !relaunch) {
    arm(button);
    return;
  }
  disarm(button);
  const body = new URLSearchParams(new FormData(launchForm));
  if (relaunch) body.set("relaunch", "1");
  button.disabled = true;
  const response = await ask(launchForm.action, { method: "POST", body });
  if (!response) {
    button.disabled = false;
    return;
  }
  const launch = await response.json();
  // Seen from the start, so that it is news however quickly it lands.
  seen.set(launch.id, launch.state);
  showOnCards(launch);
  follow();
});

// The panel's buttons. A launch cancelled is forgotten, as though it had never
// been made, and its card can launch it afresh; a retry goes out with the
// details of the first launch, which the server kept.
panelList.addEventListener("click", async (event) => {
  const action = event.target.closest(".launch-action");
  if (!action) return;
  const id = action.closest("li").dataset.id;
  action.disabled = true;
  if (action.dataset.action === "retry") {
    const response = await ask(`${downloads}/${id}/retry`, { method: "POST" });
    if (response) {
      const launch = await response.json();
      seen.set(launch.id, launch.state);
      showOnCards(launch);
    }
  } else {
    await ask(`${downloads}/${id}`, { method: "DELETE" });
  }
  action.disabled = false;
  follow();
});

panelClear.addEventListener("click", async () => {
  await ask(downloads, { method: "DELETE" });
  follow();
});

const openPanel = (open) => {
  panelBody.hidden = !open;
  panelToggle.setAttribute("aria-expanded", String(open));
};
panelToggle.addEventListener("click", () => openPanel(panelBody.hidden));
document.addEventListener("click", (event) => {
  if (!panelBody.hidden && !panel.contains(event.target)) openPanel(false);
});
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && !panelBody.hidden) openPanel(false);
});

// The status sits right of the search bar while the bar is in view, and
// floats at the top of the page once it scrolls away. The home page renders
// it floating already.
const searchbar = document.querySelector(".topbar .searchbar");
if (searchbar) {
  new IntersectionObserver(([entry]) => {
    panel.classList.toggle("floating", !entry.isIntersecting);
  }).observe(searchbar);
}

// Load more: the next page's cards join these rather than replacing them,
// and the link moves on to the page after, or goes once there is none.
// Without this script the link opens the next page on its own.
document.querySelector(".more")?.addEventListener("click", async (event) => {
  event.preventDefault();
  const more = event.currentTarget;
  if (more.classList.contains("loading")) return;
  more.classList.add("loading");
  try {
    const response = await fetch(more.href);
    if (!response.ok) throw new Error(response.statusText);
    const next = new DOMParser().parseFromString(await response.text(), "text/html");
    // The sign-in in front of roketto answers with its own page.
    if (!next.querySelector(".results")) throw new Error("not a results page");
    const cards = next.querySelectorAll(".grid > .card");
    const grid = document.querySelector(".grid");
    grid.append(...cards);
    const count = grid.children.length;
    document.querySelector(".results-head .count").textContent = `${count} result${count === 1 ? "" : "s"}`;
    announcer.textContent = `${cards.length} more results.`;
    const after = next.querySelector(".more");
    if (after) more.setAttribute("href", after.getAttribute("href"));
    else more.remove();
  } catch {
    toast("More results could not be loaded. Try again.");
  } finally {
    more.classList.remove("loading");
  }
});

follow();
