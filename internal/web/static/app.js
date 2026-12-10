function deviceTimeZone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

async function adoptDeviceTimeZone() {
  const current = document.body.dataset.detectTimezone;
  const zone = deviceTimeZone();
  if (current === undefined || !zone || zone === current) return;
  const body = new URLSearchParams({ timezone: zone, detected: "1" });
  try {
    const resp = await fetch("/settings/timezone", { method: "POST", body, credentials: "same-origin" });
    if (resp.ok) location.reload();
  } catch {}
}

function offerDeviceTimeZone() {
  const button = document.querySelector("[data-detect-tz]");
  const input = document.getElementById("tz");
  const zone = deviceTimeZone();
  if (!button || !input || !zone || zone === input.value) return;
  button.textContent = `Use ${zone}`;
  button.hidden = false;
  button.addEventListener("click", () => {
    input.value = zone;
    input.form.requestSubmit();
  });
}

function chartReadout() {
  const bars = [...document.querySelectorAll(".bars .bar")];
  const readout = document.querySelector(".readout");
  if (!bars.length || !readout) return;
  const show = (bar) => {
    readout.textContent = bar ? bar.dataset.label : readout.dataset.summary;
    readout.classList.toggle("active", Boolean(bar));
  };
  bars.forEach((bar, i) => {
    bar.tabIndex = i === bars.length - 1 ? 0 : -1;
    bar.addEventListener("mouseenter", () => show(bar));
    bar.addEventListener("mouseleave", () => show(document.activeElement?.closest?.(".bar")));
    bar.addEventListener("focus", () => show(bar));
    bar.addEventListener("blur", () => show(null));
    bar.addEventListener("keydown", (event) => {
      const moves = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: bars.length - 1 };
      const to = moves[event.key];
      if (to === undefined || !bars[to]) return;
      event.preventDefault();
      bar.tabIndex = -1;
      bars[to].tabIndex = 0;
      bars[to].focus();
    });
  });
}

function collapseTopLists() {
  document.querySelectorAll(".top ol").forEach((list) => {
    const count = list.children.length;
    if (count <= 5) return;
    list.classList.add("collapsed");
    const button = document.createElement("button");
    button.type = "button";
    button.className = "show-all";
    button.textContent = `Show all ${count}`;
    button.setAttribute("aria-expanded", "false");
    button.addEventListener("click", () => {
      const open = list.classList.toggle("collapsed") === false;
      button.textContent = open ? "Show top 5" : `Show all ${count}`;
      button.setAttribute("aria-expanded", String(open));
    });
    list.after(button);
  });
}

function rangeShortcuts() {
  const links = document.querySelectorAll(".ranges a[aria-keyshortcuts]");
  if (!links.length) return;
  document.addEventListener("keydown", (event) => {
    if (event.metaKey || event.ctrlKey || event.altKey || event.target.closest("input, textarea, select, [contenteditable]")) return;
    const link = [...links].find((a) => a.getAttribute("aria-keyshortcuts") === event.key);
    if (link && link.getAttribute("aria-current") !== "page") link.click();
  });
}

function songSearch() {
  const box = document.querySelector("[data-song-search]");
  if (!box) return;
  const form = box.closest("form");
  const input = box.querySelector("#song-q");
  const list = box.querySelector("#song-results");
  const status = box.querySelector("[data-search-status]");
  const picked = form.querySelector("[data-picked]");
  const fields = ["artist", "track", "album"].map((name) => form.elements[name]);
  const hidden = ["spotify_id", "artist_spotify_id", "album_spotify_id", "image_url", "duration_ms"];
  const cache = new Map();
  let options = [];
  let active = -1;
  let timer;
  let controller;

  box.hidden = false;

  const close = () => {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
    input.removeAttribute("aria-activedescendant");
    active = -1;
  };

  const highlight = (i) => {
    options.forEach((o, j) => o.el.setAttribute("aria-selected", String(j === i)));
    active = i;
    if (i < 0) {
      input.removeAttribute("aria-activedescendant");
      return;
    }
    input.setAttribute("aria-activedescendant", options[i].el.id);
    options[i].el.scrollIntoView({ block: "nearest" });
  };

  const art = (url, size) => {
    if (!url) {
      const blank = document.createElement("span");
      blank.className = "art-blank";
      blank.setAttribute("aria-hidden", "true");
      return blank;
    }
    const img = document.createElement("img");
    img.src = url;
    img.alt = "";
    img.width = img.height = size;
    return img;
  };

  const text = (song) => {
    const wrap = document.createElement("span");
    wrap.className = "picked-text";
    const name = document.createElement("span");
    name.className = "name";
    name.textContent = song.track;
    const by = document.createElement("span");
    by.className = "by";
    by.textContent = song.album ? `${song.artist}, ${song.album}` : song.artist;
    wrap.append(name, by);
    return wrap;
  };

  const pick = (song) => {
    fields[0].value = song.artist;
    fields[1].value = song.track;
    fields[2].value = song.album;
    form.elements.spotify_id.value = song.spotify_id;
    form.elements.artist_spotify_id.value = song.artist_spotify_id;
    form.elements.album_spotify_id.value = song.album_spotify_id;
    form.elements.image_url.value = song.image_url;
    form.elements.duration_ms.value = song.duration_ms || "";
    picked.replaceChildren(art(song.image_url, 56), text(song));
    picked.hidden = false;
    input.value = "";
    status.textContent = `Picked “${song.track}” by ${song.artist}.`;
    close();
  };

  const render = (data) => {
    list.replaceChildren();
    options = [];
    const group = (label, songs, showPlays) => {
      if (!songs.length) return;
      const heading = document.createElement("li");
      heading.className = "group";
      heading.setAttribute("role", "presentation");
      heading.textContent = label;
      list.append(heading);
      songs.forEach((song) => {
        const el = document.createElement("li");
        el.id = `song-option-${options.length}`;
        el.setAttribute("role", "option");
        el.setAttribute("aria-selected", "false");
        el.append(art(song.image_url, 40), text(song));
        if (showPlays) {
          const plays = document.createElement("span");
          plays.className = "plays";
          plays.textContent = song.plays === 1 ? "1 play" : `${song.plays} plays`;
          el.append(plays);
        }
        const index = options.length;
        el.addEventListener("mousedown", (event) => event.preventDefault());
        el.addEventListener("click", () => pick(song));
        el.addEventListener("mousemove", () => active !== index && highlight(index));
        options.push({ el, song });
        list.append(el);
      });
    };
    group("You've played", data.history, true);
    group("From Spotify", data.spotify, false);
    const count = options.length;
    status.textContent = data.note || (count ? `${count} ${count === 1 ? "song" : "songs"} found. Use the arrow keys to choose.` : "No matches. Type the details below instead.");
    list.hidden = count === 0;
    input.setAttribute("aria-expanded", String(count > 0));
    active = -1;
  };

  const search = async (q) => {
    if (cache.has(q)) return render(cache.get(q));
    controller?.abort();
    controller = new AbortController();
    status.textContent = "Searching…";
    try {
      const resp = await fetch(`/add/search?q=${encodeURIComponent(q)}`, { signal: controller.signal, credentials: "same-origin" });
      if (!resp.ok) throw new Error(resp.statusText);
      const data = await resp.json();
      cache.set(q, data);
      if (input.value.trim() === q) render(data);
    } catch (err) {
      if (err.name !== "AbortError") status.textContent = "Search failed. Type the details below instead.";
    }
  };

  input.addEventListener("input", () => {
    clearTimeout(timer);
    const q = input.value.trim();
    if (q.length < 2) {
      controller?.abort();
      close();
      status.textContent = "";
      return;
    }
    timer = setTimeout(() => search(q), 300);
  });

  input.addEventListener("keydown", (event) => {
    if (list.hidden && event.key !== "Escape") return;
    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        highlight(Math.min(active + 1, options.length - 1));
        break;
      case "ArrowUp":
        event.preventDefault();
        highlight(Math.max(active - 1, 0));
        break;
      case "Enter":
        if (active >= 0) {
          event.preventDefault();
          pick(options[active].song);
        }
        break;
      case "Escape":
        if (!list.hidden) {
          event.preventDefault();
          close();
        }
        break;
    }
  });

  input.addEventListener("blur", close);
  input.addEventListener("focus", () => {
    if (options.length && input.value.trim().length >= 2) {
      list.hidden = false;
      input.setAttribute("aria-expanded", "true");
    }
  });

  fields.forEach((field) =>
    field.addEventListener("input", () => {
      if (!form.elements.spotify_id.value && !form.elements.image_url.value) return;
      hidden.forEach((name) => (form.elements[name].value = ""));
      picked.hidden = true;
    }),
  );
}

function whenPicker() {
  const at = document.getElementById("at");
  if (!at) return;
  const earlier = document.querySelector('input[name="when"][value="earlier"]');
  const radios = document.querySelectorAll('input[name="when"]');
  const sync = () => at.classList.toggle("idle", !earlier.checked);
  radios.forEach((r) => r.addEventListener("change", sync));
  ["focus", "input"].forEach((type) =>
    at.addEventListener(type, () => {
      earlier.checked = true;
      sync();
    }),
  );
  sync();
}

function refreshNowPlaying() {
  if (!document.querySelector("[data-now-playing]")) return;
  const refresh = async () => {
    const current = document.querySelector("[data-now-playing]");
    if (!current || document.visibilityState !== "visible") return;
    try {
      const resp = await fetch("/now-playing", { credentials: "same-origin" });
      if (!resp.ok) return;
      const html = (await resp.text()).trim();
      if (html !== current.outerHTML.trim()) current.outerHTML = html;
    } catch {}
  };
  setInterval(refresh, 30000);
  document.addEventListener("visibilitychange", refresh);
}

document.addEventListener("DOMContentLoaded", () => {
  adoptDeviceTimeZone();
  offerDeviceTimeZone();
  chartReadout();
  collapseTopLists();
  rangeShortcuts();
  songSearch();
  whenPicker();
  refreshNowPlaying();
});
