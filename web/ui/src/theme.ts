/**
 * Which of the two palettes the page is painted in.
 *
 * Both have been in the stylesheet from the start, measured against each
 * other for contrast, and until now the only way to reach the light one was
 * to change the whole machine's setting. This module is the switch that was
 * missing, and nothing more: it does not define a colour.
 *
 * Three states and not two. "System" is a real choice and it is the default,
 * because a reader who has told their machine to go dark at night has already
 * said what they want and should not have to say it again here. Forcing a
 * theme is for the case where this page should differ from everything else,
 * which is a thing people want and cannot ask for with a two way switch.
 *
 * Apart from the page, like everything else that is tested here: applyTheme
 * is handed a document rather than reaching for one.
 */

/** A theme the reader asked for. Null is the one they did not ask for. */
export type Theme = "light" | "dark";

/** Where the choice is kept. Not a cookie: the server has no use for it. */
const KEY = "gosint.theme";

/** The two colours the browser paints its own chrome with, from styles.css. */
const CHROME: Record<Theme, string> = { light: "#e9ebee", dark: "#15171c" };

/**
 * What the switch is on, when storage would not hold it.
 *
 * Without this the switch had exactly one step in a browser with site data
 * blocked. The state is read back out of storage on every click, storage
 * answered nothing every time, and so every click was the first one: system
 * became light, and light became light, and dark could not be reached at
 * all. A choice the reader just made is known whether or not it could be
 * written down; it is only the next visit that cannot know it.
 */
let onlyHere: Theme | null = null;
let storageRefused = false;

/**
 * The choice this browser holds, or null for following the system.
 *
 * Anything else in the key is treated as null. It is a string from storage,
 * which another tab or an older version of this page could have written, and
 * a value that is not one of the two is not a theme.
 */
export function readTheme(): Theme | null {
  if (storageRefused) return onlyHere;
  try {
    const kept = localStorage.getItem(KEY);
    return kept === "light" || kept === "dark" ? kept : null;
  } catch {
    // Private browsing, or blocked site data.
    return onlyHere;
  }
}

/** Writes the choice down, or forgets it when the reader goes back to system. */
export function writeTheme(theme: Theme | null): void {
  onlyHere = theme;
  try {
    if (theme === null) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, theme);
    storageRefused = false;
  } catch {
    // Blocked site data, or a quota that a private window reports as full.
    // The switch still works for this page; the next visit starts over.
    storageRefused = true;
  }
}

/**
 * The next state of the switch.
 *
 * System, then light, then dark, then back to system. One button and not a
 * row of three, because the top bar on a phone already carries a wordmark and
 * a New scan button, and a third control with three labels in it does not
 * fit. What a cycle costs is that the other two states are not visible, which
 * is paid back by the button naming the state it is in and the one it is
 * about to go to.
 */
export function nextTheme(theme: Theme | null): Theme | null {
  if (theme === null) return "light";
  if (theme === "light") return "dark";
  return null;
}

/** What the button says it is, in one word. */
export function themeName(theme: Theme | null): string {
  return theme === null ? "System" : theme === "light" ? "Light" : "Dark";
}

/**
 * The whole of what the button says to somebody who cannot see it.
 *
 * It names the state it is in and the one the click leads to. A control whose
 * label is only its next state ("Dark") reads, to a screen reader, as a claim
 * about the present that is false half the time.
 */
export function themeSays(theme: Theme | null): string {
  const now =
    theme === null
      ? "Colours follow your system"
      : theme === "light"
        ? "Colours are light"
        : "Colours are dark";
  const next = nextTheme(theme);
  const then = next === null ? "following your system" : next;
  return `${now}. Switch to ${then}.`;
}

/** A sun, a moon, or the half filled circle that stands for the system. */
function themeIcon(theme: Theme | null): string {
  const open = `<svg class="size-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">`;
  if (theme === "light") {
    return `${open}<circle cx="8" cy="8" r="3.1"/><path d="M8 1v1.6M8 13.4V15M15 8h-1.6M2.6 8H1M12.95 3.05l-1.13 1.13M4.18 11.82l-1.13 1.13M12.95 12.95l-1.13-1.13M4.18 4.18L3.05 3.05"/></svg>`;
  }
  if (theme === "dark") {
    return `${open}<path d="M13.2 9.6A5.6 5.6 0 0 1 6.4 2.8a5.6 5.6 0 1 0 6.8 6.8Z" stroke-linejoin="round"/></svg>`;
  }
  // Half of the disc filled: the page takes whichever side the machine is on.
  return `${open}<circle cx="8" cy="8" r="5.6"/><path d="M8 2.4a5.6 5.6 0 0 1 0 11.2Z" fill="currentColor" stroke="none"/></svg>`;
}

/**
 * What is inside the button: the icon, and the word beside it on anything
 * wider than a phone.
 *
 * Apart from the button itself because a click changes what the button shows
 * and nothing else. Writing this into the element that was clicked leaves
 * that element in place, which keeps both its listener and the keyboard focus
 * the reader had on it; replacing the button would quietly drop both.
 */
export function themeFace(theme: Theme | null): string {
  return `${themeIcon(theme)}<span class="hidden sm:inline">${themeName(theme)}</span>`;
}

/** The control itself, for the top bar. */
export function themeButton(theme: Theme | null): string {
  const says = themeSays(theme);
  // The word is hidden on a phone and the icon is not, so the button keeps a
  // name there through aria-label rather than through its text.
  return `<button id="theme" type="button" class="btn" aria-label="${says}" title="${says}">${themeFace(theme)}</button>`;
}

/**
 * Paints the document in the theme given.
 *
 * Two things happen, and the second is the one that is easy to forget. The
 * attribute picks the palette, which the stylesheet does the rest of. The
 * theme-color tags are what the browser paints ITS OWN bar with, above the
 * page, and they are written as media queries so that they follow the system
 * on their own. A forced theme has to take that decision off them, or a page
 * forced light on a dark phone keeps a dark strip along the top of itself.
 */
export function applyTheme(doc: Document, theme: Theme | null): void {
  const root = doc.documentElement;
  if (theme === null) root.removeAttribute("data-theme");
  else root.setAttribute("data-theme", theme);
  for (const want of ["light", "dark"] as const) {
    const tag = doc.querySelector<HTMLMetaElement>(`meta[name="theme-color"][data-theme="${want}"]`);
    if (!tag) continue;
    tag.media = theme === null ? `(prefers-color-scheme: ${want})` : theme === want ? "all" : "not all";
    tag.content = CHROME[want];
  }
}
