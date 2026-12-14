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

import { escapeHtml, num, when } from "./format";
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
 * The line that says this is a photograph and not the present.
 *
 * It sits in the report's own header, above everything the scan found. A
 * reader who takes a stored report for the present is being misled by it, and
 * the date is the only thing that stops that.
 */
export function storedNote(scan: StoredScan): string {
  const unpublished = scan.published
    ? ""
    : `<span class="text-ink-soft"> Not published: this page is not listed and asks not to be indexed.</span>`;
  return `<p class="mark mark-inferred mt-3 py-0.5 text-[0.9375rem] leading-relaxed">
    <span class="font-medium">Nothing was run to show this page.</span>
    It is the scan as it stood on the date recorded with it, kept since, and not the account as it is now.
    ${unpublished}
  </p>`;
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
export function missingNote(login: string): string {
  return `<div class="mark mark-blocked mt-9 py-0.5" role="alert">
    <p class="text-[0.9375rem] font-medium">Nothing is stored for
      <span class="data"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(login)}</span></p>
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
  const scans: readonly StoredScanInfo[] = held?.scans ?? [];
  const rows = scans
    .filter((s) => s && Number.isFinite(s.id) && s.id > 0)
    .map((s) => {
      const date = when(s.finished_at || s.created_at) || "at an unrecorded time";
      const gaps = typeof s.gaps === "number" && s.gaps > 0 ? `${num(s.gaps)} gap${s.gaps === 1 ? "" : "s"}` : "";
      const marks = [gaps, s.anonymous ? "no token" : ""].filter(Boolean).join(", ");
      const detail = marks ? `<span class="shrink-0 text-ink-soft">${escapeHtml(marks)}</span>` : "";
      if (s.id === current) {
        return `<li class="border-b border-rule-soft">
          <span class="stored-run" aria-current="page">
            <span class="min-w-0 truncate font-medium">${escapeHtml(date)}<span class="text-ink-soft">, the one shown</span></span>
            ${detail}
          </span>
        </li>`;
      }
      const href = profileHref(login);
      if (!href) return "";
      return `<li class="border-b border-rule-soft">
        <a class="stored-run" href="${escapeHtml(href)}/${s.id}">
          <span class="min-w-0 truncate">${escapeHtml(date)}</span>
          ${detail}
        </a>
      </li>`;
    })
    .join("");

  const cap = capLine(held);
  // One reading is not a history, and a list of one adds nothing. The cap
  // line can still be worth saying on its own: a reader who has just been
  // refused a scan is owed the reason and the time.
  if (!rows || scans.length < 2) return cap ? `<p class="text-sm leading-relaxed text-ink-soft">${cap}</p>` : "";
  return `<h2 id="earlier-title" class="text-sm font-medium">Readings kept of this account</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      ${num(scans.length)} readings are kept here, newest first. Each is the account as it stood on its own
      date, so opening two of them is how this deployment shows what changed. ${cap}
    </p>
    <ul class="mt-2 border-t border-rule-soft">${rows}</ul>`;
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
        ? `<span class="min-w-0 truncate">${escapeHtml(p.display_name)}</span>`
        : "";
      // Stacked, because this list lives in the cover's narrow sidebar. The
      // login is on its own line and is never shortened: see
      // .stored-run-stack.
      return `<li class="border-b border-rule-soft">
        <a class="stored-run stored-run-stack" href="${escapeHtml(href)}">
          <span class="data min-w-0 max-w-full truncate"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(p.login)}</span>
          <span class="flex min-w-0 max-w-full items-baseline gap-2 text-sm text-ink-soft">${name}<span class="shrink-0">${escapeHtml(when(p.last_scanned) || when(p.updated_at))}</span></span>
        </a>
      </li>`;
    })
    .join("");
  if (!rows) return "";
  // No count, and the server sends only the newest few. A number here would
  // say how many people this deployment holds, which is the one thing the
  // listing withholds; see publishedShown. "The most recently scanned" is
  // also true when fewer than the cap are held, which a number would not be.
  return `<h2 id="published-title" class="text-sm font-medium">Pages on this deployment</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      The most recently scanned accounts that have a scan kept here and
      published at an address of its own. Each one is a scan as it stood on its date,
      not the account as it is now.
    </p>
    <ul class="mt-2 border-t border-rule-soft">${rows}</ul>`;
}
