// A scan this deployment kept, served at its own address.
//
// /{login} is the newest stored scan of an account and /{login}/{id} is one
// particular scan. Nothing runs: the page asks /api/stored and renders the
// answer with the same renderer a live scan uses.
//
// Everything here is apart from the page for the reason main.ts is not
// testable: that file reads the document the moment it is imported. What this
// module needs from the page it is handed, and what touches the document says
// so in its name.

import { escapeHtml, num, when } from "./format";
import { isUsername } from "./scan";
import type { PublishedProfile, RecentAccount, StoredScan, StoredScanInfo } from "./types";

/** The address of a stored scan, as the path spells it. */
export interface StoredAddress {
  login: string;
  /** The scan asked for by its own id, 0 when it is the newest one. */
  id: number;
}

/**
 * Reads /{login} and /{login}/{id} out of a path, and returns null for every
 * other path.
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
  // Only digits: Number(" 12 ") is 12 and Number("0x10") is 16, and an id is
  // written into a request.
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
  const date = when(scan.scanned_at);
  const unpublished = scan.published
    ? ""
    : `<span class="text-ink-soft"> Not published: this page is not listed and asks not to be indexed.</span>`;
  return `<p class="mark mark-inferred mt-3 max-w-[72ch] py-0.5 text-[0.9375rem] leading-relaxed">
    <span class="font-medium">Scanned ${escapeHtml(date || "at an unrecorded time")}, and kept since.</span>
    Nothing was run to show this page: it is the scan as it stood then, not the account as it is now.
    ${unpublished}
  </p>`;
}

/**
 * The page for an account this deployment holds nothing for.
 *
 * It says so in words. An empty report would be read as an account with
 * nothing to find, which is a different claim and a false one.
 */
export function missingNote(login: string): string {
  return `<div class="mark mark-blocked mt-9 max-w-[60ch] py-0.5" role="alert">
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
          <span class="flex min-w-0 max-w-full items-baseline gap-2 text-sm text-ink-soft">${name}<span class="shrink-0">${escapeHtml(when(p.updated_at))}</span></span>
        </a>
      </li>`;
    })
    .join("");
  if (!rows) return "";
  return `<h2 id="published-title" class="text-sm font-medium">Pages on this deployment</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      ${num(profiles.length)} ${profiles.length === 1 ? "account has" : "accounts have"} a scan kept here and
      published at an address of its own. Each one is a scan as it stood on its date, not the account as it is now.
    </p>
    <ul class="mt-2 border-t border-rule-soft">${rows}</ul>`;
}

/* ------------------------------------- what this deployment has scanned --- */

/**
 * The listing of accounts scanned here lately, for whoever runs the
 * deployment.
 *
 * It is drawn apart from publishedList and worded so the two can never be
 * read as one. That one is the public list of accounts with a page here; this
 * one says who has been looked into, which is not in any report and which the
 * server hands over only against the deployment's own token. A row for an
 * account nobody published is a row only the operator sees, and the listing
 * says so rather than leaving it to be noticed.
 */
export function recentList(accounts: readonly RecentAccount[]): string {
  const rows = (accounts ?? [])
    .filter((a) => a && isUsername(a.login ?? ""))
    .map((a) => {
      const href = profileHref(a.login);
      if (!href) return "";
      const date = when(a.last_scanned) || when(a.last_stored) || "at an unrecorded time";
      const name = a.display_name
        ? `<span class="min-w-0 truncate text-ink-soft">${escapeHtml(a.display_name)}</span>`
        : "";
      // What the operator needs at a glance: whether this page is one the
      // world can find, and how much history is behind it.
      const marks = [
        a.published ? "published" : "not listed",
        a.scans > 1 ? `${num(a.scans)} scans` : "",
      ]
        .filter(Boolean)
        .join(", ");
      return `<li class="border-b border-rule-soft">
        <a class="stored-run" href="${escapeHtml(href)}">
          <span class="flex min-w-0 items-baseline gap-2">
            <span class="data min-w-0 truncate"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(a.login)}</span>
            ${name}
          </span>
          <span class="flex min-w-0 shrink-0 items-baseline gap-2 text-ink-soft">
            <span class="truncate text-sm">${escapeHtml(marks)}</span>
            <span class="shrink-0">${escapeHtml(date)}</span>
          </span>
        </a>
      </li>`;
    })
    .join("");
  if (!rows) {
    return `<p class="mt-2 text-sm leading-relaxed text-ink-soft">
      This deployment is holding no scans yet.
    </p>`;
  }
  return `<p class="mt-1 text-sm leading-relaxed text-ink-soft">
      ${num(accounts.length)} ${accounts.length === 1 ? "account" : "accounts"}, most recently scanned first, by
      when the scan itself finished and not by when it reached this deployment. Every time on this page is UTC.
      An account marked <span class="font-medium">not listed</span> has a page at its own address that asks not
      to be indexed and is on no public list: this listing is the only place it appears, and it is yours alone.
    </p>
    <ul class="mt-2 border-t border-rule-soft">${rows}</ul>`;
}

/**
 * The other scans of this account that are kept here.
 *
 * Without it a reader sees one photograph and has no sign that others exist:
 * the store keeps several and they are addressable, but only by a number
 * nothing on the page would tell them. The one being read is in the list and
 * marked, rather than left out, so the list is the whole of what is kept and
 * not a list of the others.
 */
export function earlierScans(login: string, current: number, scans: readonly StoredScanInfo[]): string {
  const rows = (scans ?? [])
    .filter((s) => s && Number.isFinite(s.id) && s.id > 0)
    .map((s) => {
      const date = when(s.finished_at || s.created_at) || "at an unrecorded time";
      const here = s.id === current;
      const gaps = typeof s.gaps === "number" && s.gaps > 0 ? `${num(s.gaps)} gap${s.gaps === 1 ? "" : "s"}` : "";
      const marks = [gaps, s.anonymous ? "no token" : ""].filter(Boolean).join(", ");
      const detail = marks ? `<span class="shrink-0 text-ink-soft">${escapeHtml(marks)}</span>` : "";
      if (here) {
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
  // One scan is not a history, and a row saying so adds nothing.
  if (!rows || scans.length < 2) return "";
  return `<h2 id="earlier-title" class="text-sm font-medium">Scans kept of this account</h2>
    <p class="mt-1 text-sm leading-relaxed text-ink-soft">
      ${num(scans.length)} scans are kept here, newest first. Each is the account as it stood on its own
      date, so reading two of them is how this deployment shows change over time.
    </p>
    <ul class="mt-2 border-t border-rule-soft">${rows}</ul>`;
}
