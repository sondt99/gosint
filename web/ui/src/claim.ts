/**
 * Claiming a page: an account proves it controls a GitHub login, and that
 * proof is the authorisation. There is no sign in here and there is not
 * going to be one.
 *
 * The flow is two requests with a person in between. The server mints a
 * string; the person publishes it on the account, somewhere only somebody
 * who can write to that account could have put it; the server reads it back
 * and then runs the scan itself.
 *
 * Nothing in this file decides anything. The server re-reads the proof on
 * every action, so a page cannot be published or taken down from here by
 * anybody who did not put the string where the server can see it.
 */

import { escapeHtml, when } from "./format";
import { isUsername } from "./scan";

/** What the server answers when a string is asked for. */
export interface ClaimIssued {
  mode: string;
  login: string;
  /** Empty when a claim was already standing: the server mints nothing new. */
  proof?: string;
  live?: boolean;
  verified?: boolean;
  expires_at?: string;
  steps?: string[];
  contact?: string;
}

/** What the server answers when a string is proved. */
export interface ClaimProved {
  mode: string;
  login: string;
  published?: boolean;
  /** The gist the string was read from, so the answer says what was read. */
  proved_by?: string;
  proof_stands_until?: string;
  scan_id?: number;
  scanned_at?: string;
  contact?: string;
  removal?: string;
}

/**
 * The offer on the page of an account this deployment holds nothing for.
 *
 * It is shown only when the deployment says it takes claims at all, which
 * is off unless its owner turned it on and named somewhere to write.
 */
export function claimOffer(login: string, taking: boolean): string {
  if (!taking || !isUsername(login)) return "";
  return `<div class="mark mt-6 max-w-[60ch] py-0.5">
    <p class="text-[0.9375rem] font-medium">Is
      <span class="data"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(login)}</span> you?</p>
    <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">
      You can have a page of your own here. You will be asked to publish a short string on that
      GitHub account, which is how this deployment knows the account is yours: there are no
      passwords here and nothing to sign in to. The scan behind the page is then run by this
      server, not by your browser.
    </p>
    <button id="claim-start" type="button" class="btn mt-3">This is me</button>
  </div>`;
}

/**
 * The string, and what to do with it.
 *
 * The steps come from the server rather than being written here, so a
 * visitor reading the raw JSON and a visitor reading this page are told the
 * same thing by the same words.
 */
export function claimSteps(issued: ClaimIssued): string {
  const proof = (issued?.proof ?? "").trim();
  const standing = !proof && issued?.live;
  const steps = (issued?.steps ?? []).filter((s) => typeof s === "string" && s.trim() !== "");

  // A claim already standing from an earlier visit: the server does not
  // hand the string out twice, so there is nothing to show but how to get
  // past it.
  const head = standing
    ? `<p class="text-[0.9375rem] font-medium">A claim is already open for
         <span class="data">${escapeHtml(issued.login ?? "")}</span></p>
       <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">
         A string was handed out for this account and has not run out yet. The server does not give
         the same one out twice. Publish the one you were given, or wait until it expires
         ${issued.expires_at ? `at ${escapeHtml(when(issued.expires_at))}` : ""} and ask again.
       </p>`
    : `<p class="text-[0.9375rem] font-medium">Publish this string on
         <span class="data">${escapeHtml(issued.login ?? "")}</span></p>
       <p class="mt-2 break-all rounded border border-rule bg-paper-soft px-3 py-2 font-mono text-[0.875rem]"
          data-proof>${escapeHtml(proof)}</p>`;

  const list = steps.length
    ? `<ol class="mt-3 list-decimal space-y-1 pl-5 text-[0.9375rem] leading-relaxed text-ink-soft">
         ${steps.map((s) => `<li>${escapeHtml(s)}</li>`).join("")}
       </ol>`
    : "";

  const expiry =
    !standing && issued.expires_at
      ? `<p class="mt-2 text-sm text-ink-soft">This string stops being accepted at
           ${escapeHtml(when(issued.expires_at))}.</p>`
      : "";

  return `<div class="mark mark-inferred mt-6 max-w-[64ch] py-0.5">
    ${head}
    ${list}
    ${expiry}
    <div class="mt-3 flex flex-wrap gap-2">
      <button id="claim-verify" type="button" class="btn btn-primary">I have published it, check now</button>
      <button id="claim-cancel" type="button" class="btn">Never mind</button>
    </div>
    <p id="claim-error" class="mt-3 hidden text-sm text-alert" role="alert"></p>
  </div>`;
}

/**
 * What the page says once a proof was read and the scan has run.
 *
 * It says what was read, not merely that something was: the gist the string
 * came from is named, so a reader can check the server's working.
 */
export function claimDone(proved: ClaimProved): string {
  const where = (proved?.proved_by ?? "").trim();
  const contact = (proved?.contact ?? "").trim();
  const removal = (proved?.removal ?? "").trim();
  return `<div class="mark mt-6 max-w-[64ch] py-0.5" role="status">
    <p class="text-[0.9375rem] font-medium">The page for
      <span class="data">${escapeHtml(proved.login ?? "")}</span> is yours</p>
    <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">
      ${where ? `The string was read from ${escapeHtml(where)}. ` : ""}A scan was run by this server and
      its result is now at this address. It is the account as it stood just now, not as it is from
      here on: scanning again replaces it.
    </p>
    ${removal ? `<p class="mt-2 text-[0.9375rem] leading-relaxed text-ink-soft">${escapeHtml(removal)}</p>` : ""}
    ${contact ? `<p class="mt-2 text-sm text-ink-soft">${escapeHtml(contact)}</p>` : ""}
  </div>`;
}

/** The sentence a page published this way carries about who to write to. */
export function contactLine(contact: string): string {
  const said = (contact ?? "").trim();
  if (!said) return "";
  return `<p class="mt-2 text-sm leading-relaxed text-ink-soft">${escapeHtml(said)}</p>`;
}
