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

import { escapeHtml, when } from "./format";
import { isUsername } from "./scan";
import type { PublishedProfile, StoredScan } from "./types";

/**
 * Reads /{login} out of a path, and returns null for every other path.
 *
 * It used to read /{login}/{id} as well, for one particular scan of an
 * account. The store keeps the newest scan of an account and nothing older
 * now, so there is no other scan to address.
 *
 * It is the browser's half of a rule three places apply: the rewrite in
 * vercel.json, loginPath in web/web.go, and this. A path it accepts loads a
 * stored scan instead of showing the cover, so it has to accept exactly what
 * can be a GitHub login and nothing else. "/api/stored", "/index.html" and
 * "/static/main.js" all reach this page's script when a deployment is
 * misconfigured, and none of them is an account.
 */
export function storedAddress(pathname: string): string | null {
  const parts = pathname.split("/").filter((part) => part !== "");
  if (parts.length !== 1) return null;
  const login = parts[0] as string;
  return isUsername(login) ? login : null;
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
