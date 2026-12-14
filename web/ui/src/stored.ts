// A scan this deployment kept, served at its own address.
//
// /{login} is the scan this deployment holds of an account, and there is one
// of each: a new scan replaces it. Nothing runs here: the page asks
// /api/stored and renders the answer with the same renderer a live scan uses.
//
// Everything here is apart from the page for the reason main.ts is not
// testable: that file reads the document the moment it is imported. What this
// module needs from the page it is handed, and what touches the document says
// so in its name.

import { DAY_BOX, longDay, yearOfWeeks, yearPicker } from "./charts";
import { briefWhen, escapeHtml, instant, num, timeOfDay, when } from "./format";
import { isUsername } from "./scan";
import type { PublishedProfile, StoredScan, StoredScanInfo, StoredScanList } from "./types";

/** An address this page serves: an account, and which of its readings. */
export interface StoredAddress {
  login: string;
  /** The reading named by the address, or 0 for the newest. */
  id: number;
}

/**
 * Reads /{login} and /{login}/{id} out of a path, and returns null for every
 * other path.
 *
 * The second form is one particular reading of an account. It is what makes
 * the readings this deployment keeps reachable at all: without an address of
 * their own they would be rows nothing can link to.
 *
 * It is the browser's half of a rule three places apply: the rewrite in
 * vercel.json, loginPath in web/web.go, and this. A path it accepts loads a
 * stored scan instead of showing the cover, so it has to accept exactly what
 * can be a GitHub login and nothing else. "/api/stored", "/index.html" and
 * "/static/main.js" all reach this page's script when a deployment is
 * misconfigured, and none of them is an account.
 */
export function storedAddress(pathname: string): StoredAddress | null {
  const parts = pathname.split("/").filter((part) => part !== "");
  if (parts.length === 0 || parts.length > 2) return null;
  const login = parts[0] as string;
  if (!isUsername(login)) return null;
  if (parts.length === 1) return { login, id: 0 };
  const raw = parts[1] as string;
  // Only digits, checked here rather than left to Number: Number(" 12 ") is
  // 12 and Number("0x10") is 16, and this goes into a request.
  if (!/^[0-9]+$/.test(raw)) return null;
  const id = Number(raw);
  if (!Number.isSafeInteger(id) || id <= 0) return null;
  return { login, id };
}

/** The address this page serves one account at, or null for a name that cannot be one. */
export function profileHref(login: string): string | null {
  // A relative path cannot go through safeUrl, which answers for http and
  // https addresses. What makes this one safe is that it is built from a
  // login and nothing else, so the check is on the login.
  return isUsername(login) ? `/${encodeURIComponent(login)}` : null;
}

/**
 * Tells the crawlers whether this page was published.
 *
 * The document ships with noindex, which is the answer for every page but a
 * published one: a dossier at a stable address is exactly what should not be
 * indexed because a crawler found it. Publishing is a decision somebody made,
 * and only then is this relaxed.
 */
export function setRobots(published: boolean): void {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="robots"]');
  if (!meta) return;
  meta.content = published ? "index, follow" : "noindex, nofollow";
}

/**
 * The date a kept reading was taken, for the record beside it.
 *
 * It used to be said in the warning above the report, which made the warning
 * open on a date and the record repeat it. The record is where a date
 * belongs, and this is the one place that decides what to write when the
 * stored row carries a time nothing can be read from.
 */
export function scannedAt(scan: StoredScan): string {
  return when(scan.scanned_at) || "at an unrecorded time";
}

/**
 * The page for an account this deployment holds nothing for.
 *
 * It says so in words. An empty report would be read as an account with
 * nothing to find, which is a different claim and a false one.
 */
export function missingNote(login: string, gone = false): string {
  const at = `<span class="data"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(login)}</span>`;
  // A reading that has gone is not an account nobody has read. This
  // deployment keeps a limited number of readings and the oldest go, so a
  // link to one that has gone is an ordinary thing to follow, and its reader
  // is one click from the readings that are kept.
  if (gone) {
    const href = profileHref(login);
    return `<div class="mark mark-inferred mt-9 py-0.5" role="alert">
      <p class="text-[0.9375rem] font-medium">That reading of ${at} is not kept any more</p>
      <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">
        This deployment keeps a limited number of readings of an account, and the oldest go as newer
        ones arrive.${
          href
            ? ` The readings it does keep are on <a class="link" href="${escapeHtml(href)}">that account's own page</a>.`
            : ""
        } Scanning the account again reads it as it stands now.
      </p>
    </div>`;
  }
  return `<div class="mark mark-blocked mt-9 py-0.5" role="alert">
    <p class="text-[0.9375rem] font-medium">Nothing is stored for ${at}</p>
    <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">
      This address serves scans this deployment kept, and there is none for that account. That is not
      a report of an account with nothing to find: nobody has scanned it here. Run one below and read
      it in this browser.
    </p>
  </div>`;
}

/**
 * The readings of this account that are kept here, and how its cap stands.
 *
 * Without it a reader sees one photograph and has no sign that others exist:
 * the store keeps up to thirty and each has an address, but only one a
 * number nothing on the page would tell them. The one being read is in the
 * list and marked rather than left out, so the list is the whole of what is
 * kept and not a list of the others.
 *
 * The dates are the scans' own and not when they reached the store, which is
 * the same rule the public listing follows: a reader is being shown when the
 * account was read, not when a row was written.
 */
export function earlierScans(login: string, current: number, held: StoredScanList): string {
  const days = readingDays(held?.scans ?? []);
  const kept = [...days.values()].reduce((n, day) => n + day.length, 0);
  const cap = capLine(held);
  // One reading is not a history, and a calendar of one adds nothing. The cap
  // line can still be worth saying on its own: a reader who has just been
  // refused a scan is owed the reason and the time.
  if (kept < 2) return cap ? `<p class="text-sm leading-relaxed text-ink-soft">${cap}</p>` : "";

  const href = profileHref(login);
  return `<h2 id="earlier-title" class="display text-[1.0625rem]">Readings kept of this account</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      ${num(kept)} readings are kept here, a square to the day each was taken. Each is the account as
      it stood on its own date, so opening two of them is how this deployment shows what changed.
      A square opens the newest reading of its day. ${cap}
    </p>
    ${readingYears(days, current, href)}
    ${readingsOfDay(days, current, href)}`;
}

/* ------------------------------- the readings kept, drawn as a year --- */

/**
 * The readings of each day, newest first, keyed by that day in UTC.
 *
 * UTC because every date this page writes is in UTC, and a calendar whose
 * squares disagreed with the dates printed under it would be worse than no
 * calendar. A reading with a time nothing can be read from has no day to be
 * drawn on and is left out, as is one whose id could not be an address.
 */
function readingDays(scans: readonly StoredScanInfo[]): Map<string, StoredScanInfo[]> {
  const days = new Map<string, StoredScanInfo[]>();
  for (const scan of scans) {
    if (!scan || !Number.isFinite(scan.id) || scan.id <= 0) continue;
    const ms = takenAt(scan);
    if (ms === null) continue;
    const date = new Date(ms).toISOString().slice(0, 10);
    const day = days.get(date);
    if (day) day.push(scan);
    else days.set(date, [scan]);
  }
  for (const day of days.values()) day.sort((a, b) => (takenAt(b) ?? 0) - (takenAt(a) ?? 0));
  return days;
}

/** When a reading was taken, in milliseconds, or null when nothing says. */
function takenAt(scan: StoredScanInfo): number | null {
  return instant(scan.finished_at || scan.created_at);
}

/**
 * The readings kept, a square to the day, a grid to the year.
 *
 * This was a list, and a list is the wrong shape for it: thirty readings are
 * thirty rows of a date and nothing else, a column of dates taller than the
 * report it belongs to. The same thirty readings are a calendar the height
 * of a paragraph, and it says the thing a list never did, which is how often
 * this account is read and how far apart the readings are.
 *
 * A whole year of it, drawn the way the contribution calendar below is
 * drawn, and not the weeks the readings happen to fall in. A window that
 * fits its own data has no scale: a fortnight of readings and a year of them
 * are the same picture, and a reader cannot see which they are looking at
 * without reading the months. A year is a size everybody already knows.
 *
 * A day with readings is a link to the newest of them. The rest of that day
 * are a list under the calendar once a reader is on one of them, which is
 * the only moment they are worth the room.
 */
function readingYears(days: Map<string, StoredScanInfo[]>, current: number, href: string | null): string {
  const years = [...new Set([...days.keys()].map((date) => Number(date.slice(0, 4))))]
    .filter((year) => Number.isFinite(year))
    .sort((a, b) => b - a);
  // The year the reader is on is the one that opens, not the newest kept:
  // the calendar is an index of the page it is on.
  const here = [...days].find(([, day]) => day.some((scan) => scan.id === current));
  const open = here ? Number(here[0].slice(0, 4)) : (years[0] ?? 0);
  const shown = years.includes(open) ? open : (years[0] ?? 0);
  const grids = years
    .map(
      (year) => `<div class="cal-panel" data-cal-panel="${year}"${year === shown ? "" : " hidden"}>
        <div class="overflow-x-auto pb-1">${readingYear(year, days, current, href)}</div>
      </div>`,
    )
    .join("");
  // The picker sits above the calendar and not beside it: a year of squares
  // is as wide as this column goes, and a control beside it took the width
  // of December with it.
  const pick = yearPicker(years, shown);
  return `<div class="cal-wrap mt-3">
      ${pick ? `<div class="mb-2">${pick}</div>` : ""}
      ${grids}
    </div>`;
}

function readingYear(
  year: number,
  days: Map<string, StoredScanInfo[]>,
  current: number,
  href: string | null,
): string {
  const kept = [...days].filter(([date]) => date.startsWith(`${year}-`)).reduce((n, [, day]) => n + day.length, 0);
  const label = `${num(kept)} ${kept === 1 ? "reading" : "readings"} kept in ${year}, one square per day`;
  return yearOfWeeks(year, label, (date, at, x, y) => {
    const box = `x="${x}" y="${y}" width="${DAY_BOX}" height="${DAY_BOX}" rx="2"`;
    const day = days.get(date);
    const newest = day?.[0];
    // A day with no reading is the quiet square the contribution calendar
    // draws for a day with nothing on it. Not the outline that calendar uses
    // for a day it could not read: every day here was one this deployment
    // could have read the account on, and did not.
    if (!day?.length || !newest) return `<rect ${box} class="cal-day"></rect>`;
    // One, two or three readings in a day, which is all the store takes: a
    // darker square is a day it was read more often, on the page's one ramp.
    const step = Math.min(day.length + 1, 4);
    const says = `${num(day.length)} ${day.length === 1 ? "reading" : "readings"} on ${longDay(at)}`;
    const shown = day.some((scan) => scan.id === current);
    if (shown || !href) {
      const mark = shown ? ` aria-current="page"` : "";
      const name = shown ? `${says}, the day on the screen` : says;
      return `<rect ${box} class="cal-day cal-here" data-l="${step}" role="img"${mark} aria-label="${escapeHtml(name)}"></rect>`;
    }
    return `<a href="${escapeHtml(href)}/${newest.id}" aria-label="${escapeHtml(says)}" title="${escapeHtml(says)}">
      <rect ${box} class="cal-day" data-l="${step}"></rect></a>`;
  });
}

/**
 * The readings of the day on the screen, by the hour each was taken.
 *
 * The calendar can only send a reader to one reading a day, so a day read
 * twice would hide its earlier reading behind its later one. This is where
 * that reading is: beneath the calendar, for the one day a reader is already
 * looking at, and nothing for every other day.
 *
 * Behind a disclosure, because the list has no ceiling. Three readings a day
 * is this deployment's setting and not a law, and the calendar exists so
 * that what is kept cannot run away down the page: an open list underneath
 * it would put that growth straight back. Closed it is one line whatever the
 * day holds.
 *
 * A day holding one reading says nothing at all. The record beside the
 * account already carries that reading's date and time, and a list of one is
 * the same fact written twice.
 *
 * A disclosure holding links and not a select: every one of these is a
 * different page, and a select that navigates when its value changes sends a
 * reader working down it with the arrow keys to another reading before they
 * have chosen one. Links can also be opened in a tab of their own, which is
 * what two readings side by side is for.
 */
function readingsOfDay(days: Map<string, StoredScanInfo[]>, current: number, href: string | null): string {
  const here = [...days].find(([, day]) => day.some((scan) => scan.id === current));
  if (!here) return "";
  const [date, day] = here;
  if (day.length < 2) return "";
  const ms = instant(`${date}T00:00:00Z`);
  const title = ms === null ? "that day" : longDay(new Date(ms));
  const open = day.find((scan) => scan.id === current) ?? day[0];
  const shownAt = open ? takenAt(open) : null;
  const rows = day
    .map((scan) => {
      const at = takenAt(scan);
      const time = at === null ? "at an unrecorded time" : timeOfDay(at);
      const marks = [
        typeof scan.gaps === "number" && scan.gaps > 0 ? `${num(scan.gaps)} gap${scan.gaps === 1 ? "" : "s"}` : "",
        scan.anonymous ? "no token" : "",
      ]
        .filter(Boolean)
        .join(", ");
      const detail = marks ? `<span class="shrink-0 text-ink-soft">${escapeHtml(marks)}</span>` : "";
      if (scan.id === current) {
        return `<li class="border-b border-rule-soft">
          <span class="stored-run" aria-current="page">
            <span class="min-w-0 truncate font-medium">${escapeHtml(time)}<span class="text-ink-soft">, the one shown</span></span>
            ${detail}
          </span>
        </li>`;
      }
      if (!href) return "";
      return `<li class="border-b border-rule-soft">
        <a class="stored-run" href="${escapeHtml(href)}/${scan.id}">
          <span class="min-w-0 truncate">${escapeHtml(time)}</span>
          ${detail}
        </a>
      </li>`;
    })
    .join("");
  return `<details class="fold mt-4">
      <summary>${num(day.length)} readings on ${escapeHtml(title)}${
        shownAt === null ? "" : `, showing ${escapeHtml(timeOfDay(shownAt))}`
      }</summary>
      <ul class="mt-2 border-t border-rule-soft">${rows}</ul>
    </details>`;
}

/**
 * How the cap on this account stands, in a sentence, or nothing when there
 * is nothing worth saying.
 *
 * Only said once an account is at its cap or one short of it. Below that the
 * number is a limit nobody is near, and a page that counted down from three
 * on every visit would be making a rule sound like a warning.
 */
function capLine(held: StoredScanList): string {
  const used = typeof held?.used === "number" ? held.used : 0;
  const limit = typeof held?.limit === "number" ? held.limit : 0;
  if (limit <= 0 || used < limit - 1) return "";
  const left = limit - used;
  if (left > 0) {
    return `${num(left)} more ${left === 1 ? "reading" : "readings"} of this account may be taken today.`;
  }
  const back = when(held.next_at ?? "");
  return `This account has had the ${num(limit)} readings a day this deployment keeps${back ? `, so the next one is possible after ${escapeHtml(back)}` : ""}.`;
}

/**
 * The accounts this deployment publishes, for the cover.
 *
 * It is deliberately apart from the list of scans kept in this browser: one
 * is a page anybody can open at its own address, the other is something only
 * this machine has. Reading them as one list would be reading a public page
 * as a private one.
 */
export function publishedList(profiles: readonly PublishedProfile[]): string {
  const rows = profiles
    .map((p) => {
      const href = profileHref(p?.login ?? "");
      if (!href) return "";
      // The scan's own date, and not when the row was last written: the line
      // above this list says each entry is a scan as it stood on its date,
      // and publishing an older scan moved updated_at without moving that.
      // The older field is the fallback for a deployment answering from a
      // build that predates the newer one.
      //
      // The name truncates and the date does not: a long display name must
      // not push the date off the row.
      const name = p.display_name
        ? `<span class="min-w-0 truncate text-ink-soft">${escapeHtml(p.display_name)}</span>`
        : "";
      // Stacked, because this list lives in the cover's narrow sidebar. The
      // login is on its own line and is never shortened: see
      // .stored-run-stack.
      return `<li class="border-b border-rule-soft">
        <a class="stored-run stored-run-stack" href="${escapeHtml(href)}">
          <span class="data min-w-0 max-w-full truncate"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(p.login)}</span>
          <span class="flex min-w-0 max-w-full items-baseline gap-2 text-[0.8125rem] text-ink-faint">${name}<span class="shrink-0">${escapeHtml(briefWhen(p.last_scanned) || briefWhen(p.updated_at))}</span></span>
        </a>
      </li>`;
    })
    .join("");
  if (!rows) return "";
  // No count, and the server sends only the newest few. A number here would
  // say how many people this deployment holds, which is the one thing the
  // listing withholds; see publishedShown. "The most recently scanned" is
  // also true when fewer than the cap are held, which a number would not be.
  return `<h2 id="published-title" class="display text-[1.0625rem]">Pages on this deployment</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      The accounts read most recently, each kept at an address of its own and
      each the account as it stood on its own date. Times are UTC.
    </p>
    <ul class="mt-3 border-t border-rule-soft">${rows}</ul>`;
}
