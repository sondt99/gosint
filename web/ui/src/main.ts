import "./styles.css";
import {
  ScanCancelled,
  StepError,
  StoredMissing,
  downloadHistoryJson,
  downloadJson,
  downloadRendered,
  fetchChanges,
  fetchExistingReport,
  fetchMeta,
  fetchPublished,
  fetchQuota,
  fetchRepoHistory,
  fetchRun,
  fetchRuns,
  claim,
  finishHosted,
  recallRun,
  fetchStored,
  fetchStoredScans,
  loadToken,
  rememberRun,
  scanHosted,
  scanLocal,
  stepHosted,
  storeToken,
} from "./api";
import type { ScanProgress } from "./api";
import { allowanceView, outOfScans, ranOut, ranOutNote, watchAllowance } from "./allowance";
import type { AllowanceState, AllowanceWatch } from "./allowance";
import { avatarSrc, clock, duration, escapeHtml, num, when } from "./format";
import { renderMarkdown } from "./markdown";
import { wireCharts, wireYearPicker } from "./charts";
import { cleanRepoName, isRepoName, isUsername, scanInSteps } from "./scan";
import { claimDone, claimOffer, claimSteps } from "./claim";
import type { ClaimIssued } from "./claim";
import { earlierScans, missingNote, profileHref, publishedList, scannedAt, setRobots, storedAddress } from "./stored";
import {
  applyTheme,
  nextTheme,
  readTheme,
  themeButton,
  themeFace,
  themeSays,
  writeTheme,
} from "./theme";
import { SECTIONS, gapCount, kindOf, renderRepoHistory, renderSection, sectionByKey } from "./views";
import type { Layout } from "./views";
import type { Changes, Meta, QuotaBucket, RepoHistory, Report, StoredScan } from "./types";

interface State {
  meta: Meta;
  report: Report | null;
  /** The repository history on screen, when that is what is on screen. */
  history: RepoHistory | null;
  section: string;
  target: string;
  /** What was typed into the repository form, kept so a failure does not lose it. */
  repo: string;
  repoAuthor: string;
  error: string | null;
  /** Where the error came from, so the cover names it right. */
  errorFrom: "scan" | "repo" | "allowance";
  quota: QuotaBucket[];
  /**
   * What changed since the scan before the one on screen. Null until it is
   * known, and when there is nothing to compare with: a hosted scan, a scan
   * that was not stored, or the first scan of an account.
   */
  changes: Changes | null;
  /**
   * The scan on screen when it came from this deployment's store rather than
   * from a scan run here. It carries the date, which is the whole difference.
   */
  stored: StoredScan | null;
  /** The account asked for at /{login} that this deployment holds nothing for. */
  missing: string;
  /** The address named a reading this deployment does not keep any more. */
  readingGone: boolean;
  /**
   * True when the report on screen was scanned in this browser, just now,
   * with no token of the visitor's own. That scan spent the deployment's
   * allowance, which is the one this page is told about, so only then can the
   * report's header say whose allowance ran out and when it comes back. A
   * report that was kept, or opened again later, leaves it false.
   */
  ranHere: boolean;
}

const state: State = {
  meta: { mode: "local", collectors: [] },
  report: null,
  history: null,
  section: "summary",
  target: "",
  repo: "",
  repoAuthor: "",
  error: null,
  errorFrom: "scan",
  quota: [],
  changes: null,
  stored: null,
  missing: "",
  readingGone: false,
  ranHere: false,
};

/** The key of the pane that shows what changed. It is not a report section. */
const CHANGES = "changes";

const root = document.getElementById("app") as HTMLElement;
const narrow = window.matchMedia("(max-width: 47.99rem)");
const layout = (): Layout => (narrow.matches ? "entries" : "table");

let cancelScan: (() => void) | null = null;
let ticker: number | undefined;

/**
 * What the deployment has left of its own allowance, read again while it is
 * on screen. Null on a local server, which has no allowance of its own to
 * share out, and until the first answer of the meta route is in.
 */
let watch: AllowanceWatch | null = null;

const byId = <T extends HTMLElement>(id: string): T | null =>
  document.getElementById(id) as T | null;

function hosted(): boolean {
  return state.meta.mode === "hosted";
}

/**
 * Every hosted page offers the token field, also one whose deployment has a
 * token of its own. That token's allowance is still one bucket for everybody,
 * and the server tells a visitor who has used their share of it to scan with
 * their own. Without the field that advice led nowhere.
 */
function asksForToken(): boolean {
  return hosted();
}

function modeLine(): string {
  return hosted() ? "Hosted scan, bounded" : "Local scan, full depth";
}

/**
 * On the report, a phone gets New scan in this bar. Three buttons do not fit
 * one row at that width, and the stray third button used to wrap onto a line
 * of its own.
 */
/**
 * The wordmark, which is a link home and reloads the page.
 *
 * A real <a href="/"> and not a button, so it can be opened in a new tab and
 * so its address shows on hover. The click is taken over all the same,
 * because what is wanted is a RELOAD and a plain link does not always give
 * one: from /{login} it does, but from / or from /#repos the browser treats
 * it as the same document and only moves the hash.
 *
 * A scan running when this is clicked is not lost. It is driven step by step
 * against state the server holds, so the place it reached is written down as
 * it goes and picked up when the page comes back: see resumeScan.
 */
function wordmark(): string {
  return `<a id="home" href="/" class="display -my-2 py-2 text-[1.0625rem] leading-none">gosint</a>`;
}

/** Where this page comes from. */
const SOURCE_URL = "https://github.com/sondt99/gosint";

/**
 * The link to the source, in the corner of every screen.
 *
 * What it is for is not the link, it is what having one says. A page that
 * asks a stranger to paste a GitHub token, and that keeps readings of
 * accounts at addresses of its own, is asking to be taken on trust. The
 * answer to that is a reader who can go and check: what the token is used
 * for, what is kept, how long for. So it points at the source itself and not
 * at an about page.
 *
 * Built like the theme button beside it, because it is the same kind of
 * thing: the mark alone on a phone, where three labelled buttons would wrap
 * onto a line of their own, and the word beside it on anything wider. The
 * name is on aria-label either way, so it is never a button with no name.
 *
 * The mark is GitHub's own, drawn at the 16 unit grid the other icons use.
 */
function sourceLink(): string {
  const mark = `<svg class="size-4 shrink-0" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M8 0c4.42 0 8 3.58 8 8a8.013 8.013 0 0 1-5.45 7.59c-.4.08-.55-.17-.55-.38 0-.27.01-1.13.01-2.2 0-.75-.25-1.23-.54-1.48 1.78-.2 3.65-.88 3.65-3.95 0-.88-.31-1.59-.82-2.15.08-.2.36-1.02-.08-2.12 0 0-.67-.22-2.2.82-.64-.18-1.32-.27-2-.27-.68 0-1.36.09-2 .27-1.53-1.03-2.2-.82-2.2-.82-.44 1.1-.16 1.92-.08 2.12-.51.56-.82 1.28-.82 2.15 0 3.06 1.86 3.75 3.64 3.95-.23.2-.44.55-.51 1.07-.46.21-1.61.55-2.33-.66-.15-.24-.6-.83-1.23-.82-.67.01-.27.38.01.53.34.19.73.9.82 1.13.16.45.68 1.31 2.69.94 0 .67.01 1.3.01 1.49 0 .21-.15.45-.55.38A7.995 7.995 0 0 1 0 8c0-4.42 3.58-8 8-8Z"/></svg>`;
  const says = "Read the source on GitHub";
  return `<a id="source" class="btn" href="${SOURCE_URL}" target="_blank" rel="noreferrer noopener" aria-label="${says}" title="${says}">${mark}<span class="hidden sm:inline">GitHub</span></a>`;
}

function topBar(onReport: boolean): string {
  // The right hand side is a group of its own so that the wordmark stays
  // where it is as things are added beside the theme switch.
  const right = onReport
    ? `<span class="hidden text-ink-soft sm:inline">${modeLine()}</span>
       ${sourceLink()}
       ${themeButton(readTheme())}
       <button id="restart-top" type="button" class="btn sm:hidden">New scan</button>`
    : `<span class="text-ink-soft">${modeLine()}</span>${sourceLink()}${themeButton(readTheme())}`;
  return `<div class="flex min-h-9 items-center justify-between gap-4 text-sm">
    ${wordmark()}
    <div class="flex items-center gap-2 sm:gap-3">${right}</div>
  </div>`;
}

/**
 * Goes home and reloads, whatever address the page is at.
 *
 * The address is rewritten first and the reload asked for second, rather
 * than navigating: a navigation from /#repos to / changes nothing but the
 * hash, and the page would not come back at all.
 */
function goHome(event: Event): void {
  event.preventDefault();
  window.history.replaceState(null, "", "/");
  window.location.reload();
}

/**
 * The bottom edge of the cover.
 *
 * A page that asks a stranger for a GitHub token, and that keeps readings of
 * accounts at addresses of its own, ends by saying what it is and where its
 * source is. The top bar carries the same link as a control; this carries it
 * as a sentence, which is what somebody deciding whether to trust the page is
 * reading for.
 */
function pageFoot(width: "74rem" | "100rem" = "74rem"): string {
  return `<footer class="band mt-16 py-7 text-sm text-ink-soft">
    <div class="gutter mx-auto w-full ${width === "100rem" ? "max-w-[100rem]" : "max-w-[74rem]"}">
      <p class="max-w-[40rem] leading-relaxed">
        gosint reads what GitHub already publishes, says where every fact came from, and records what
        it could not read. Nothing is sent anywhere but GitHub.
        <a class="link" href="${SOURCE_URL}" target="_blank" rel="noreferrer noopener">Read the source</a>.
      </p>
    </div>
  </footer>`;
}

/* ---------------------------------------------------------------- cover --- */

function mountCover(): void {
  window.clearInterval(ticker);
  document.title = state.missing ? `${state.missing} | gosint` : "gosint";
  // The cover is never a published page, whatever the reader came from.
  setRobots(false);
  const saved = loadToken();

  // On a hosted page the token is the ordinary way in and not an extra: the
  // deployment's own allowance was measured at about two scans an hour for
  // everybody together. So the field sits inside the form, ahead of the
  // button, and what the deployment has left is said right above it, where a
  // visitor reads it before they start and not after.
  const tokenHelp = asksForToken()
    ? `<p id="token-help" class="mt-3 text-sm leading-relaxed text-ink-soft">
        ${
          state.meta.server_token
            ? "Without one, a scan runs on this deployment's allowance, which everybody using this page shares."
            : "Without one, a scan runs on what GitHub allows anyone: 60 requests an hour for everybody here together, and no contribution history."
        }
        <a class="link" target="_blank" rel="noreferrer noopener"
          href="https://github.com/settings/tokens/new?description=gosint">Create a token</a>.
      </p>`
    : "";

  const tokenBlock = asksForToken()
    ? `<details id="token-fold" class="fold mt-7 max-w-[38rem]"${saved.token ? " open" : ""}>
        <summary>Scan on your own GitHub allowance</summary>
        <div class="mt-3 grid gap-2.5">
          <label for="pat" class="text-sm text-ink-soft">A token with no scopes ticked is enough. It travels with each
            request and is never stored on the server.</label>
          <input id="pat" type="password" autocomplete="off" autocapitalize="off" spellcheck="false"
            aria-describedby="token-help"
            class="field data w-full" placeholder="Paste a token for a full scan" value="${escapeHtml(saved.token)}">
          <label class="flex items-center gap-2.5 py-1 text-sm text-ink-soft">
            <input id="remember" type="checkbox" class="size-4 accent-signal"${saved.remembered ? " checked" : ""}>
            Keep it on this device
          </label>
          ${tokenHelp}
        </div>
      </details>`
    : "";

  // What happens without a token, said after the button and not in place of
  // it: that way in is still there, and it works while scans are left.
  const depthBlock = hosted()
    ? ""
    : `<label class="mt-5 flex items-center gap-2.5 text-[0.9375rem]">
        <input id="deep" type="checkbox" checked class="size-4 accent-signal">
        Walk commit and pull request history, which takes a few minutes
      </label>`;

  // A second question this tool answers, and a different one: not what an
  // account has left in public, but what one repository's commits say.
  const repoBlock = state.meta.repo_history
    ? `<section class="mt-11 max-w-[40rem] border-t border-rule-soft pt-7" aria-labelledby="repo-title">
        <h2 id="repo-title" class="display text-[1.0625rem]">Or read one repository, instead of one account</h2>
        <p class="mt-2 text-sm leading-relaxed text-ink-soft">
          The scan above follows one account across its repositories. This reads one repository's
          commit log far deeper than a scan ever goes. Leave <span class="font-medium">Account</span>
          empty and the answer is who commits there and how much, counted by account, with nobody's
          address. Fill it in and the answer is that account's commits in that repository, with the
          names and addresses it committed under over the years.
        </p>
        <form id="repo-form" class="mt-5 grid gap-4" novalidate>
          <div class="grid gap-4 sm:grid-cols-2">
            <div class="grid gap-1.5">
              <label for="repo" class="text-sm font-medium">Repository</label>
              <input id="repo" name="repo" type="text" inputmode="text" enterkeyhint="go"
                autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" maxlength="140"
                class="field data w-full" placeholder="owner/name" value="${escapeHtml(state.repo)}">
            </div>
            <div class="grid gap-1.5">
              <label for="repo-author" class="text-sm font-medium">Account <span class="font-normal text-ink-soft">optional</span></label>
              <input id="repo-author" name="author" type="text" inputmode="text" enterkeyhint="go"
                autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" maxlength="39"
                class="field data w-full" placeholder="username" value="${escapeHtml(state.repoAuthor)}">
            </div>
          </div>
          <p id="repo-help" class="min-h-5 text-sm text-alert" role="alert"></p>
          <button type="submit" class="btn justify-self-start px-5">Read history</button>
        </form>
      </section>`
    : "";

  // The cover is the open page of a register: the line you write on, and
  // the lines already written. It was a landing page with a sidebar until
  // this change, which is the shape of every documentation site there is,
  // and no amount of new colour or new type made it read as anything else.
  //
  // So the readings this deployment holds are the body of the page rather
  // than furniture beside it. They are the most useful thing on this screen
  // for anyone who has been here before, and the truest thing about the
  // tool for anyone who has not: this is what it does, twenty four times
  // over, with dates.
  //
  // The token moved into a fold. It is the ordinary way in on a hosted
  // page, but it is a secondary act, and a field for it under the field
  // that matters made the first screen a form to fill in rather than a
  // question to answer. The fold opens itself when the allowance is gone:
  // see drawAllowance.
  root.innerHTML = `<div class="flex min-h-dvh flex-col">
    <header class="band gutter pb-4 pt-4">${topBar(false)}</header>
    <main class="lift flex-1 pb-20">
      <section class="gutter mx-auto w-full max-w-[74rem] pb-10 pt-12 sm:pt-16">
        <h1 class="display max-w-[20ch] text-[2.125rem] leading-[1.06] sm:text-[3rem] lg:text-[3.5rem]">
          Name a GitHub account and read what it has left in public.
        </h1>

        <!-- Wide, because the line you write on is a line of the register
             underneath it and not a form field in a box; stopped short of
             the register's own width so the button that runs it stays
             inside a reach of what you just typed. -->
        <form id="cover-form" class="mt-9 max-w-[64rem] sm:mt-12" novalidate>
          <label for="target" class="sr-only">GitHub username</label>
          <div class="ask">
            <span aria-hidden="true" class="ask-at">@</span>
            <input id="target" name="target" type="text" inputmode="text" enterkeyhint="go"
              autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" maxlength="39"
              aria-describedby="target-help"
              class="ask-field" placeholder="username" value="${escapeHtml(state.target || state.missing || state.meta.target || "")}">
            <button id="start" type="submit" class="btn btn-primary ask-go px-5 text-[0.9375rem]">Start scan</button>
          </div>
          <p id="target-help" class="mt-2.5 min-h-5 text-sm text-alert" role="alert"></p>
          <p class="mt-1 max-w-[40rem] text-[0.9375rem] leading-relaxed text-ink-soft">
            A scan reads its repositories, the organizations it quietly works inside, the advisories that
            credit it, the addresses in its commits, and the people it actually builds with. Wherever it
            cannot see, it writes that down with the rest.
          </p>
          <div id="allowance" class="mt-5 max-w-[40rem]" hidden></div>
          ${tokenBlock}
          ${depthBlock}
        </form>

        ${
          state.error
            ? `<div class="mark mark-blocked mt-9 max-w-[40rem] py-0.5" role="alert">
                 <p class="text-[0.9375rem] font-medium">${
                   state.errorFrom === "repo"
                     ? "The read stopped"
                     : state.errorFrom === "allowance"
                       ? "The scan did not start"
                       : "The scan stopped"
                 }</p>
                 <p class="mt-1 text-[0.9375rem] leading-relaxed text-ink-soft">${escapeHtml(state.error)}</p>
               </div>`
            : ""
        }
        ${state.missing ? missingNote(state.missing, state.readingGone) : ""}
        <section id="claim" class="max-w-[64rem]"></section>
      </section>

      <div class="gutter mx-auto w-full max-w-[74rem]">
        <section id="published" class="pt-4" aria-labelledby="published-title" hidden></section>
        <section id="stored" class="mt-12" aria-labelledby="stored-title" hidden></section>
        ${repoBlock}
      </div>
    </main>
    ${pageFoot()}
  </div>`;

  drawClaim();

  wireTopBar();
  const form = byId<HTMLFormElement>("cover-form");
  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    void startScan();
  });
  const input = byId<HTMLInputElement>("target");
  input?.addEventListener("input", () => {
    const help = byId("target-help");
    if (help) help.textContent = "";
  });
  byId<HTMLFormElement>("repo-form")?.addEventListener("submit", (event) => {
    event.preventDefault();
    void startRepoHistory();
  });
  for (const id of ["repo", "repo-author"]) {
    byId<HTMLInputElement>(id)?.addEventListener("input", () => {
      const help = byId("repo-help");
      if (help) help.textContent = "";
    });
  }
  const pat = byId<HTMLInputElement>("pat");
  // Typing a token, or taking it out again, changes whose allowance a scan
  // would spend, so the line above the field follows every keystroke.
  pat?.addEventListener("input", () => drawAllowance());
  byId("allowance")?.addEventListener("click", (event) => {
    // The line's own words point at the field. Pressed, they take the
    // keyboard there.
    if ((event.target as Element | null)?.closest("[data-token-field]")) pat?.focus();
  });
  // Started before the line is drawn. Coming back to the cover from a report
  // read for ten minutes, the number in hand is ten minutes old, and the
  // watch holds it back for the moment a new reading takes.
  watch?.start();
  const allowance = drawAllowance();

  // Typing a name is the whole point of this screen, so the field takes focus
  // on a device with a keyboard. On a phone that would throw the keyboard up
  // over the page before the visitor has read anything. With a name already
  // there and the deployment out of scans, the next thing to type is a token.
  if (!window.matchMedia("(pointer: coarse)").matches) {
    (allowance === "out" && input?.value ? pat : input)?.focus();
  }
  void showStored();
  void showPublished();
}

/* ------------------------------------------------------------ allowance --- */

/** What `write` last put into an element, so the same words are not written twice. */
const written = new WeakMap<HTMLElement, string>();

/**
 * Sets an element's markup, unless it already holds exactly this.
 *
 * The lines about the allowance are drawn again every minute, mostly with the
 * words they already had. Writing those again would drop a selection the
 * reader is making, and take the keyboard off a button inside them, for
 * nothing.
 */
function write(box: HTMLElement, html: string): void {
  if (written.get(box) === html) return;
  written.set(box, html);
  const held = box.contains(document.activeElement);
  box.innerHTML = html;
  box.hidden = html === "";
  // The button the keyboard was on has been replaced by one that says the
  // same. Focus goes to that one, not back to the top of the page.
  if (held) box.querySelector<HTMLElement>("button")?.focus();
}

/**
 * Draws what the deployment has left, right above the token field it points
 * at, and returns which of its states the cover is in.
 *
 * Called when the cover is mounted, on every keystroke in the token field,
 * and by the watch after each reading.
 */
function drawAllowance(): AllowanceState {
  const box = byId("allowance");
  if (!box) return "unknown";
  const pat = byId<HTMLInputElement>("pat");
  const view = allowanceView(watch?.current() ?? null, { token: !!pat?.value.trim(), now: Date.now() });
  write(box, view.html);
  // Out of scans and no token typed: the field is the one way in that works,
  // so it is what the eye is led to, and the button steps back. It stays a
  // button. The number can be a minute old, and the server has the last word.
  const wanted = view.state === "out";
  pat?.classList.toggle("field-wanted", wanted);
  byId("start")?.classList.toggle("btn-primary", !wanted);
  return view.state;
}

/**
 * Draws the sentence a report's header gets when its scan ran out of
 * allowance. The watch draws it again, because for a scan that just ran out
 * here it names the time the allowance comes back, and that counts down.
 */
function drawRanOut(): void {
  const box = byId("ran-out");
  if (!box || !state.report) return;
  // Hidden rather than empty, so the header's spacing does not move for a
  // scan that finished whole.
  const out = ranOut(state.report) !== null;
  box.hidden = !out;
  write(
    box,
    ranOutNote(state.report, { allowance: watch?.current() ?? null, here: state.ranHere, now: Date.now() }),
  );
  // Nothing on a report screen shows the number unless the scan ran out, and
  // then the note counts down to the reset and has to keep moving. The watch
  // was started on the cover and never stopped, so a report left open asked
  // the deployment for a number nobody was looking at, once a minute, for as
  // long as the tab lived. Both calls are no-ops when they are not needed.
  if (out || byId("allowance")) watch?.start();
  else watch?.stop();
}

/**
 * A scan or a read has just ended, whichever way it went. It may have spent
 * from the deployment's allowance, so the number from before it is not the
 * number now, and it is read again at once.
 *
 * Called from every ending that spends it, a scan here, a scan picked up
 * after a reload, a repository history, and from nowhere else. It used to be
 * called from one screen that spends nothing, which left the number the
 * page holds oldest exactly after the event that moves it most: a reader who
 * had just spent the hour's last scan was told, on the cover and in the
 * report's header, how many scans were left before they ran it.
 *
 * The answer lands after the screen is drawn, so the watch redraws both the
 * cover's line and the report's header when it does.
 */
function allowanceMoved(): void {
  watch?.readNow();
}

/**
 * Lists the accounts this deployment publishes, under the scans kept in this
 * browser and clearly apart from them. One is a page anyone can open at its
 * own address; the other is something only this machine has.
 */
async function showPublished(): Promise<void> {
  const profiles = await fetchPublished();
  // The cover may have been replaced while the list was on its way.
  const box = byId("published");
  if (!box || profiles.length === 0) return;
  box.innerHTML = publishedList(profiles);
  box.hidden = box.innerHTML === "";
}

/**
 * The claim, in three states: the offer, the string and its steps, and what
 * it says once a proof was read.
 *
 * Nothing here decides anything. The server re-reads the proof from GitHub
 * on every action, so a page cannot be published or taken down from this
 * page by anybody who did not put the string where the server can see it.
 */
let claiming: ClaimIssued | null = null;

function drawClaim(): void {
  const box = byId("claim");
  if (!box) return;
  // Only on the page of an account nothing is stored for, and only where
  // the deployment says it takes a claim at all.
  if (!state.missing || !state.meta.claim) {
    box.innerHTML = "";
    return;
  }
  write(box, claiming ? claimSteps(claiming) : claimOffer(state.missing, true));

  byId("claim-start")?.addEventListener("click", () => void askForString());
  byId("claim-verify")?.addEventListener("click", () => void proveIt());
  byId("claim-cancel")?.addEventListener("click", () => {
    claiming = null;
    drawClaim();
  });
}

/** Says what went wrong without losing the string already on screen. */
function claimFailed(error: unknown): void {
  const box = byId("claim-error");
  const said = error instanceof Error ? error.message : String(error);
  if (!box) {
    state.error = said;
    state.errorFrom = "scan";
    mountCover();
    return;
  }
  box.textContent = said;
  box.hidden = false;
}

async function askForString(): Promise<void> {
  const login = state.missing;
  if (!login) return;
  const button = byId<HTMLButtonElement>("claim-start");
  if (button) {
    button.disabled = true;
    button.textContent = "Asking...";
  }
  try {
    claiming = await claim(login);
    drawClaim();
  } catch (error) {
    claimFailed(error);
    if (button) {
      button.disabled = false;
      button.textContent = "This is me";
    }
  }
}

async function proveIt(): Promise<void> {
  const login = state.missing;
  const proof = (claiming?.proof ?? "").trim();
  if (!login) return;
  const button = byId<HTMLButtonElement>("claim-verify");
  if (button) {
    button.disabled = true;
    // A successful verify runs a whole scan on the server, so this is a
    // wait of minutes and not of seconds.
    button.textContent = "Checking, then scanning...";
  }
  try {
    const proved = await claim(login, proof);
    claiming = null;
    const box = byId("claim");
    if (box) write(box, claimDone(proved));
    // The page exists now, so it is loaded rather than left as a 404 with
    // a note sitting under it.
    if (proved.published) {
      window.setTimeout(() => void openStoredPage(login), 1500);
    }
  } catch (error) {
    claimFailed(error);
    if (button) {
      button.disabled = false;
      button.textContent = "I have published it, check now";
    }
  }
}

/** How many stored scans the cover lists before pointing at the command line. */
const STORED_SHOWN = 8;

/**
 * Lists the scans kept on this machine under the username field, so an
 * earlier scan can be opened without running it again. A hosted server keeps
 * nothing, and the block stays hidden when there is nothing to list.
 */
async function showStored(): Promise<void> {
  if (hosted()) return;
  // Account scans only. A repository history is kept in the same run history
  // and is a different kind of report, which this list does not open.
  const runs = (await fetchRuns()).filter((r) => r.complete && (r.kind ?? "scan") === "scan");
  // The cover may have been replaced while the list was on its way.
  const box = byId("stored");
  if (!box || runs.length === 0) return;

  const shown = runs.slice(0, STORED_SHOWN);
  box.innerHTML = `<h2 id="stored-title" class="display text-[1.0625rem]">Stored scans</h2>
    <ul class="mt-2 border-t border-rule-soft">${shown
      .map(
        (r) => `<li class="border-b border-rule-soft">
          <button type="button" class="stored-run" data-run="${r.id}">
            <span class="data min-w-0 truncate"><span aria-hidden="true" class="text-ink-faint">@</span>${escapeHtml(r.target)}</span>
            <span class="shrink-0 text-ink-soft">${escapeHtml(when(r.started_at))}</span>
          </button>
        </li>`,
      )
      .join("")}</ul>
    ${
      runs.length > shown.length
        ? `<p class="mt-2 text-xs leading-relaxed text-ink-soft">${num(runs.length - shown.length)} older ${
            runs.length - shown.length === 1 ? "scan is" : "scans are"
          } also stored. <code class="data">gosint runs</code> lists them all.</p>`
        : ""
    }
    <p id="stored-error" class="mt-2 hidden text-sm text-alert" role="alert"></p>`;
  box.hidden = false;

  for (const button of box.querySelectorAll<HTMLButtonElement>("[data-run]")) {
    button.addEventListener("click", () => void openStored(Number(button.dataset["run"]), button));
  }
}

async function openStored(id: number, button: HTMLButtonElement): Promise<void> {
  button.disabled = true;
  try {
    const report = await fetchRun(id);
    state.report = report;
    state.target = report.target;
    state.ranHere = false;
    state.error = null;
    history.replaceState(null, "", "/");
    mountDossier(report);
    drawRanOut();
  } catch (error) {
    button.disabled = false;
    const errorEl = byId("stored-error");
    if (errorEl) {
      errorEl.textContent = `Could not open that scan: ${error instanceof Error ? error.message : String(error)}.`;
      errorEl.classList.remove("hidden");
    }
  }
}

/* ------------------------------------------------------------- scanning --- */

/**
 * The screen a read runs on. The heading is HTML the caller has escaped: a
 * scan is headed by an account, a repository history by a repository, and the
 * two are not written the same way. A read with no steps to report sweeps the
 * bar instead of filling it.
 */
/** An account, written the way this page writes one. */
/**
 * The account's avatar, beside its name.
 *
 * It is fetched by the reader's browser from GitHub, which is the one thing
 * on this page that is: everything else is served from here. That costs
 * something real and the operator chose it knowingly, so it is written down
 * rather than left to be rediscovered. GitHub learns the address of whoever
 * opens a page and which account's page it was, and the image is the one on
 * the account now and not the one at the time of the scan, so it is the only
 * part of a stored page that is not a photograph.
 *
 * Nothing rests on it loading. A referrer policy of no-referrer is already
 * set for the whole document, lazy loading keeps it off the critical path,
 * and an image that fails leaves the heading exactly as it was.
 */
function avatarImage(report: Report): string {
  // avatarSrc holds the address to one host, which is the check that matters
  // here: see it for why the content security policy is not relied on alone.
  const src = avatarSrc(report.profile?.avatar_url);
  if (!src) return "";
  return `<img data-avatar src="${escapeHtml(src)}" alt="" width="56" height="56" loading="lazy" decoding="async"
    class="size-12 shrink-0 rounded-full border border-rule-soft bg-paper-sunk object-cover sm:size-14">`;
}

/**
 * Takes the picture out of the page when it cannot be loaded.
 *
 * This was an onerror attribute on the image itself and it never ran once:
 * the page's policy names no 'unsafe-inline' for scripts, and an inline
 * event handler is a script. So an account whose picture had gone kept an
 * empty bordered circle beside its name, and every such page wrote a policy
 * violation into the console. A listener is the same intent, actually
 * carried out.
 */
function wireAvatar(): void {
  const img = root.querySelector<HTMLImageElement>("img[data-avatar]");
  if (!img) return;
  img.addEventListener("error", () => img.remove());
  // A picture from the cache can have failed before this line is reached, in
  // which case no event is coming. complete with no width is what that looks
  // like afterwards.
  if (img.complete && img.naturalWidth === 0) img.remove();
}

function accountHeading(target: string): string {
  return `<span aria-hidden="true" class="font-mono font-normal text-ink-faint">@</span>${escapeHtml(target)}`;
}

/**
 * Puts the address at the account's own page.
 *
 * It is pushed and not replaced, so the browser's back button leaves a scan
 * the way a reader expects: back to wherever they came from, not stuck on a
 * page they cannot leave. Called when a scan starts rather than when it
 * finishes, so the address is worth copying from the first second and a
 * reload lands on the account instead of the cover.
 */
function atAccount(login: string): void {
  const href = profileHref(login);
  if (!href) return;
  if (window.location.pathname !== href) window.history.pushState(null, "", href);
}

/**
 * Copies the address of the account's page, and says so on the button.
 *
 * The address is the one in the bar, which is the account's own page from
 * the moment a scan starts. What is copied is therefore a link somebody else
 * can open, not a link to whatever this tab happens to be showing.
 *
 * The clipboard is refused in plenty of ordinary cases: an insecure origin, a
 * browser that wants a user gesture it did not see, a permission the reader
 * declined. The button says what happened either way rather than appearing to
 * work.
 */
async function copyLink(): Promise<void> {
  const button = byId<HTMLButtonElement>("copy-link");
  if (!button) return;
  const href = profileHref(state.report?.target ?? state.target);
  const link = href ? new URL(href, window.location.origin).href : window.location.href;
  const say = (text: string) => {
    button.textContent = text;
    window.setTimeout(() => {
      button.textContent = "Copy link";
    }, 1800);
  };
  try {
    await navigator.clipboard.writeText(link);
    say("Copied");
  } catch {
    say("Press ctrl C");
    // Left selected, so the keystroke the button just named actually works.
    const field = document.createElement("input");
    field.value = link;
    field.setAttribute("readonly", "");
    field.className = "fixed left-0 top-0 opacity-0";
    document.body.append(field);
    field.select();
    window.setTimeout(() => field.remove(), 12000);
  }
}

/**
 * Wires the bar at the top of every screen.
 *
 * Every screen in this file rebuilds the whole of root, so the bar and its
 * listeners go with it and have to be put back by whatever mounted the
 * screen. One function, so a screen cannot be given half a bar.
 */
function wireTopBar(): void {
  byId("home")?.addEventListener("click", goHome);
  byId("theme")?.addEventListener("click", switchTheme);
}

/**
 * Moves the theme switch on one place.
 *
 * Nothing is re-rendered. Every colour on the page is a custom property that
 * the stylesheet redefines under the attribute this sets, so the repaint is
 * the browser's work: a report scrolled halfway down stays where it was, and
 * a scan in progress is not touched at all.
 */
function switchTheme(): void {
  const button = byId<HTMLButtonElement>("theme");
  if (!button) return;
  const theme = nextTheme(readTheme());
  writeTheme(theme);
  applyTheme(document, theme);
  const says = themeSays(theme);
  button.innerHTML = themeFace(theme);
  button.setAttribute("aria-label", says);
  button.title = says;
}

function mountScanning(opts: { heading: string; note: string; sweep: boolean }): void {
  const { heading, note, sweep } = opts;
  root.innerHTML = `<div class="flex min-h-dvh flex-col">
    <header class="band gutter pb-4 pt-4">${topBar(false)}</header>
    <!-- The entry being written. The account is on the line it was typed
         on, and the rule under that line is the progress of the scan: the
         entry inks itself in as the collectors report. One element, two
         jobs, and no spinner anywhere on the page. -->
    <main class="gutter mx-auto w-full max-w-[60rem] flex-1 pb-16 pt-12">
      <h1 class="font-mono text-[1.75rem] font-medium leading-none tracking-[-0.04em] [overflow-wrap:anywhere] sm:text-[2.5rem]">
        ${heading}
      </h1>
      <div class="mt-4 h-[3px] w-full overflow-hidden bg-rule-soft" role="progressbar" aria-label="Progress"
        aria-valuemin="0" aria-valuemax="100" id="bar-track">
        <div id="bar" class="h-full bg-ink ${sweep ? "sweep w-1/4" : "transition-[width] duration-300"}"${sweep ? "" : ' style="width:0%"'}></div>
      </div>
      <p id="scan-status" class="mt-4 max-w-[40rem] text-[0.9375rem] leading-relaxed text-ink-soft" aria-live="polite">${escapeHtml(note)}</p>
      <ol id="scan-log" class="mt-7 border-t border-rule"></ol>
      <button id="cancel" type="button" class="btn mt-8">Cancel scan</button>
    </main>
  </div>`;
  byId("cancel")?.addEventListener("click", () => cancelScan?.());
  wireTopBar();
}

/**
 * Collectors are named for the code. The log is read by people, so each line
 * is labelled with the same words the report's own sections use.
 */
const STEP_LABELS: Record<string, string> = {
  profile: "Profile",
  orgs: "Organizations",
  repos: "Repositories",
  contribs: "Contributions",
  releases: "Releases",
  commits: "Commits",
  prs: "Pull requests",
  advisories: "Advisories",
  emails: "Email addresses",
  stars: "Starred",
  activity: "Recent activity",
  mentions: "Named by others",
  discussions: "Discussions",
  issues: "Issues",
  removed: "Removed commits",
  unlinked: "Unlinked authors",
  access: "Access",
  footprint: "Deployments",
  circle: "Circle",
  code: "Named in code",
  declared: "Declared links",
  elsewhere: "Elsewhere",
  packages: "Packages",
  web: "On the web",
  relations: "Relationships",
  runner: "Scan",
  scan: "Scan",
};

function logProgress(event: ScanProgress): void {
  const log = byId("scan-log");
  if (log) {
    const item = document.createElement("li");
    item.className = `log-line${event.error ? " text-alert" : ""}`;
    const label = STEP_LABELS[event.collector] ?? event.collector;
    item.innerHTML = `<span class="log-who">${escapeHtml(label)}</span>
      <span class="min-w-0 [overflow-wrap:anywhere]">${escapeHtml(event.message)}</span>`;
    log.append(item);
    while (log.children.length > 12) log.firstElementChild?.remove();
  }
  if (event.total > 0) {
    const pct = Math.round((event.done / event.total) * 100);
    const barEl = byId("bar");
    if (barEl) barEl.style.width = `${pct}%`;
    byId("bar-track")?.setAttribute("aria-valuenow", String(pct));
  }
}

/* -------------------------------------------------------------- dossier --- */

function legend(): string {
  const item = (mark: string, label: string) =>
    `<li class="mark ${mark} flex min-h-5 items-center">${label}</li>`;
  return `<ul class="space-y-1 text-xs leading-snug text-ink-soft">
    ${item("mark-verified", "Stated by GitHub")}
    ${item("mark-inferred", "Inferred by this tool")}
    ${item("mark-blocked", "Could not be read")}
  </ul>`;
}

function navItems(report: Report): string {
  const item = (key: string, title: string, n: number, empty: boolean) =>
    `<li><button type="button" class="nav-item" data-section="${key}" data-empty="${empty}"
      aria-current="${key === state.section}">
      <span>${escapeHtml(title)}</span>
      ${n ? `<span class="nav-n data text-ink-soft">${num(n)}</span>` : ""}
    </button></li>`;

  return SECTIONS.map((s) => {
    const n = s.count(report);
    const row = item(s.key, s.title, n, s.key !== "summary" && n === 0);
    // What changed sits right under the summary: for an account scanned
    // before, it is the first thing worth reading.
    return s.key === "summary" && hasChanges() ? row + item(CHANGES, "Changes", changedParts(), false) : row;
  }).join("");
}

/** True when the scan on screen has an earlier scan to be compared with. */
function hasChanges(): boolean {
  return !!state.changes?.previous && !!state.changes.markdown;
}

/** How many parts of the report came out different from the scan before. */
function changedParts(): number {
  return (state.changes?.diff?.sections ?? []).filter((s) => s.status === "changed").length;
}

/** The index is drawn twice, in the sidebar and in the bar a phone gets. */
function drawNav(report: Report): void {
  // Which section the keyboard was on, if it was on one. This list is drawn
  // again when the comparison arrives, which can be seconds after the report,
  // and replacing the buttons under a reader who was tabbing through them
  // dropped focus to the top of the document. The same section is in the new
  // list, so focus goes back to it.
  const held = document.activeElement;
  const was =
    held instanceof HTMLElement && held.dataset["section"] ? held.dataset["section"] : "";
  for (const list of document.querySelectorAll<HTMLElement>("[data-nav]")) {
    list.innerHTML = navItems(report);
  }
  for (const button of document.querySelectorAll<HTMLButtonElement>("[data-section]")) {
    button.addEventListener("click", () =>
      showSection(button.dataset["section"] ?? "summary", narrow.matches),
    );
  }
  if (was) {
    document.querySelector<HTMLButtonElement>(`[data-section="${CSS.escape(was)}"]`)?.focus();
  }
}

/**
 * Asks what changed since the scan before this one, and adds the pane for it
 * once the answer is in. The report is shown first and this arrives after:
 * the comparison reads two stored reports and must not hold the page up.
 */
async function loadChanges(report: Report): Promise<void> {
  state.changes = null;
  if (hosted() || !report.run_id) return;
  const changes = await fetchChanges(report.run_id);
  // The reader may have moved to another scan while this was on its way.
  if (state.report !== report || !byId("pane")) return;
  state.changes = changes;
  if (!hasChanges()) return;
  drawNav(report);
  if (window.location.hash.slice(1) === CHANGES) showSection(CHANGES, false);
}

/** The pane that shows what changed since the scan before. */
function changesPane(): string {
  const changes = state.changes;
  const previous = changes?.previous;
  if (!changes || !previous || !changes.markdown) return "";
  const n = changedParts();
  return `<header class="mb-5">
      <h2 id="pane-title" class="display text-[1.75rem] leading-tight">Changes</h2>
      <p class="mt-2 text-[0.9375rem] leading-relaxed text-ink-soft">
        Compared with the scan of ${escapeHtml(when(previous.started_at))}.
        ${
          n
            ? `${num(n)} ${n === 1 ? "part" : "parts"} of the report came out different.`
            : "Nothing that could be compared came out different."
        }
        A difference between two scans is not always a change in the account, and what follows says where it may not be.
      </p>
    </header>
    <div class="changes">${renderMarkdown(changes.markdown, { dropTitle: true })}</div>`;
}

/**
 * The facts about the reading itself, beside the account it is of.
 *
 * These four were either said in passing inside the account's name, or not
 * said at all: whether a token paid for the scan was only ever visible in the
 * list of readings kept of an account, and never on the reading itself. They
 * are what separates a report from a claim, so they are set as a record and
 * not as a sentence.
 *
 * The gap count keeps its button and its id: it is the one row that is a way
 * into the report rather than a fact about it.
 */
/**
 * The account's name, and the way back to the account.
 *
 * A page of everything an account has left in public had nowhere on it to
 * open the account itself. The name is where a reader looks for that, so the
 * name is the link, kept in the ink of a heading with a rule under it rather
 * than turned blue: the loudest thing on the page should not also be the
 * brightest. A name that could not be a GitHub login is text, as it is
 * everywhere else here.
 */
function subjectName(target: string): string {
  const at = `<span aria-hidden="true" class="font-mono font-normal text-ink-faint">@</span>`;
  const name = escapeHtml(target);
  if (!isUsername(target)) return `${at}${name}`;
  const says = `Open @${target} on GitHub`;
  return `<a class="subject" href="https://github.com/${encodeURIComponent(target)}" target="_blank"
    rel="noreferrer noopener" aria-label="${escapeHtml(says)}" title="${escapeHtml(says)}">${at}${name}</a>`;
}

function recordRows(report: Report, took: string, gaps: number): string {
  const rows: [string, string][] = [];
  const at = state.stored ? scannedAt(state.stored) : when(report.finished_at);
  if (at) rows.push(["Scanned", escapeHtml(at)]);
  if (took) rows.push(["Took", escapeHtml(took)]);
  rows.push([
    "Gaps",
    gaps
      ? `<button id="go-gaps" type="button" class="link">${num(gaps)} recorded</button>`
      : "none recorded",
  ]);
  const anonymous = state.stored ? state.stored.anonymous : report.plan?.anonymous;
  if (anonymous !== undefined) rows.push(["Read", anonymous ? "without a token" : "with a token"]);
  // Said only when it is the answer nobody expects. A page that is published
  // is at an address anybody can open, which the address bar already says.
  if (state.stored && !state.stored.published) rows.push(["Page", "not listed, and asks not to be indexed"]);
  return rows.map(([label, value]) => `<dt>${label}</dt><dd>${value}</dd>`).join("");
}

function mountDossier(report: Report): void {
  window.clearInterval(ticker);
  document.title = `${report.target} | gosint`;
  // A stored page may be indexed only when somebody published it. Every other
  // report on this screen was run in this browser and is nobody's page.
  setRobots(!!state.stored?.published);
  const gaps = gapCount(report);
  const took = duration(report.started_at, report.finished_at);
  const name = report.profile?.name;

  // What Scan again will actually do, said before it is clicked rather than
  // after. The second sentence is the one that matters: one account is one
  // scan, so a run with no token REPLACES a richer scan with a thinner one,
  // and the part that goes is whatever GitHub serves through GraphQL alone.
  const reduced = hosted() && !loadToken().token && !state.meta.server_token;
  const againSays = reduced
    ? "Run this account again and replace the scan kept here. No token in this browser, so it runs on the reduced plan: GitHub gives a caller without one no GraphQL allowance, and the contribution calendar comes from there."
    : "Run this account again and replace the scan kept here.";

  // Only the three API allowances a scan actually spends.
  const quota = state.quota.filter((q) => ["core", "graphql", "search"].includes(q.bucket) && q.limit > 0);
  const quotaBlock =
    !hosted() && quota.length
      ? `<div class="mt-7 border-t border-rule-soft pt-4">
           <p class="mb-2 text-xs text-ink-soft">Requests left this window</p>
           <dl class="grid grid-cols-[1fr_auto] gap-y-0.5 text-xs">
             ${quota
               .map(
                 (q) =>
                   `<dt class="text-ink-soft">${escapeHtml(q.bucket)}</dt><dd class="data text-right">${num(q.remaining)}</dd>`,
               )
               .join("")}
           </dl>
         </div>`
      : "";

  root.innerHTML = `<div class="lift flex min-h-dvh flex-col">
    <header class="band gutter pb-7 pt-4">
      ${topBar(true)}
      <div class="masthead mt-6">
        <div class="flex min-w-0 items-start gap-4">
          ${avatarImage(report)}
          <div class="min-w-0">
            <h1 class="font-mono text-[1.75rem] font-medium leading-none tracking-[-0.04em] [overflow-wrap:anywhere] sm:text-[2.25rem]">
              ${subjectName(report.target)}
            </h1>
            ${name ? `<p class="mt-2.5 text-sm leading-relaxed text-ink-soft">${escapeHtml(name)}</p>` : ""}
          </div>
        </div>
        <div>
          <dl class="record">${recordRows(report, took, gaps)}</dl>
          <div class="mt-4 flex flex-wrap items-center gap-x-1 gap-y-2">
            <button id="copy-link" type="button" class="btn btn-quiet">Copy link</button>
            <button id="dl-report" type="button" class="btn btn-quiet">Download report</button>
            <button id="dl-data" type="button" class="btn btn-quiet">Download data</button>
            <span class="flex gap-2 sm:ml-auto">
              <button id="scan-again" type="button" class="btn" title="${escapeHtml(againSays)}">Scan again</button>
              <button id="restart" type="button" class="btn btn-primary hidden sm:inline-flex">New scan</button>
            </span>
          </div>
        </div>
      </div>
    </header>

    <!-- What the scan has to say about itself: the parts it could not read,
         the other readings kept of this account, and anything a download
         failed at. On the paper, because it is the scan talking and not the
         furniture, and because the calendar below is drawn in the page's own
         ink and would not survive being laid on the band. -->
    <!-- The same measure as a paragraph inside the report, which is what
         these are: notices about the report under them. They used to say so
         with a 64rem of their own, which was that measure when a paragraph
         in the report had one too. Now that a paragraph is as wide as the
         register it sits in, the way to go on meaning it is to stand in the
         register's own column, which is what this grid is: the same two
         columns the report has, with the margin index's width left empty. -->
    <div class="gutter mx-auto grid w-full max-w-[100rem] gap-x-10 pt-6 lg:grid-cols-[14rem_minmax(0,1fr)]">
      <div id="ran-out" class="lg:col-start-2" hidden></div>
      ${state.stored ? `<section id="earlier" class="mt-7 lg:col-start-2" aria-labelledby="earlier-title" hidden></section>` : ""}
      <p id="dl-error" class="mt-3 hidden text-sm text-alert lg:col-start-2" role="alert"></p>
    </div>

    <details id="index" class="index band gutter sticky top-0 z-20 border-b border-rule lg:hidden">
      <summary>
        <span><span id="index-title"></span> <span id="index-count" class="data ml-1 font-normal text-ink-soft"></span></span>
        <svg class="chevron size-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" aria-hidden="true"><path d="M3.5 6l4.5 4.5L12.5 6"/></svg>
      </summary>
      <nav aria-label="Report sections">
        <ul data-nav class="-mx-3 grid grid-cols-2 gap-x-2 pb-2"></ul>
      </nav>
      <div class="border-t border-rule-soft py-4">${legend()}</div>
    </details>

    <!-- The index hangs off a rule that runs the height of the report, and
         its names are set against that rule with their counts in a column of
         their own beyond it. A register is read from its margin inwards, and
         a left aligned list of links beside a white card is the shape of
         every documentation site there is. -->
    <div class="gutter mx-auto grid w-full max-w-[100rem] flex-1 gap-x-10 pb-16 pt-7 lg:grid-cols-[14rem_minmax(0,1fr)] lg:pt-9">
      <aside class="margin-index hidden lg:sticky lg:top-8 lg:block lg:max-h-[calc(100dvh-4rem)] lg:self-start lg:overflow-y-auto">
        <nav aria-label="Report sections"><ul data-nav></ul></nav>
        <div class="mt-7 border-t border-rule-soft pt-4">${legend()}</div>
        ${quotaBlock}
      </aside>
      ${/* main and not section: it is the one landmark a screen reader
            jumps to, and without it the whole report was reachable only by
            walking the page from the top. The aside beside it is already a
            landmark of its own, so there is exactly one. */ ""}
      <main id="pane" tabindex="-1" aria-labelledby="pane-title" class="min-w-0 scroll-mt-16 outline-none"></main>
    </div>
    ${pageFoot("100rem")}
  </div>`;

  const paneEl = byId("pane");
  if (paneEl) wireCharts(paneEl);
  wireTopBar();
  wireAvatar();
  byId("copy-link")?.addEventListener("click", copyLink);
  byId("scan-again")?.addEventListener("click", scanAgain);
  byId("restart")?.addEventListener("click", newScan);
  byId("restart-top")?.addEventListener("click", newScan);
  byId("go-gaps")?.addEventListener("click", () => showSection("warnings", true));
  byId("dl-data")?.addEventListener("click", () => downloadJson(report));
  byId("dl-report")?.addEventListener("click", (event) =>
    void rendered(event.currentTarget as HTMLButtonElement, "md"),
  );
  drawNav(report);

  const fromHash = window.location.hash.slice(1);
  showSection(SECTIONS.some((s) => s.key === fromHash) ? fromHash : "summary", false);
  void loadChanges(report);
}

/** Swaps the pane only, so keyboard focus and scroll position survive. */
/**
 * Makes a box that scrolls sideways reachable without a mouse.
 *
 * A table wider than the page scrolls inside its own box so that the page
 * does not, which is the right way round, but a box that cannot take focus
 * cannot be scrolled from a keyboard at all: every column past its right
 * edge was unreachable, and on the commits table at tablet width that is
 * most of them.
 *
 * Only a box that actually overflows is given a tab stop, so a table that
 * fits adds nothing to the tab order, and whether one overflows depends on
 * the window, which is why this runs again when the window changes. The
 * group is named after the heading it sits under, because a tab stop that
 * announces nothing is barely better than no tab stop.
 */
function wireScrollBoxes(root: ParentNode): void {
  for (const box of root.querySelectorAll<HTMLElement>(".overflow-x-auto")) {
    if (box.scrollWidth <= box.clientWidth + 1) {
      box.removeAttribute("tabindex");
      box.removeAttribute("role");
      box.removeAttribute("aria-label");
      continue;
    }
    const named = box.closest("section, figure, [data-cal-panel]");
    const heading = named?.querySelector("h2, h3, figcaption .display");
    const name = (heading?.textContent ?? byId("pane-title")?.textContent ?? "").replace(/\s+/g, " ").trim();
    box.tabIndex = 0;
    box.setAttribute("role", "group");
    box.setAttribute("aria-label", `${name || "These records"}: wider than the page, scroll it sideways`);
  }
}

/** Re-reads the pane's scrolling boxes, after a render or a resize. */
function refreshScrollBoxes(): void {
  const pane = byId("pane");
  if (pane) wireScrollBoxes(pane);
}

function showSection(key: string, moveFocus: boolean): void {
  const report = state.report;
  const pane = byId("pane");
  if (!report || !pane) return;
  // Asked for before the comparison has arrived, or when there is none.
  if (key === CHANGES && !hasChanges()) key = "summary";
  // A redraw of the section already on screen keeps what the reader typed
  // into the filter box. Turning a phone sideways crosses the layout
  // breakpoint and redraws this pane, and that used to empty the box and
  // bring every hidden row back with nothing on screen to say why.
  const typed = state.section === key ? (byId<HTMLInputElement>("filter")?.value ?? "") : "";
  state.section = key;
  const comparing = key === CHANGES;
  const section = comparing ? { key: CHANGES, title: "Changes", count: changedParts } : sectionByKey(key);
  const rows = comparing ? 0 : section.count(report);
  const html = comparing ? changesPane() : renderSection(key, report, layout());
  // What the filter will actually hide. A section can be counted in one thing
  // and list another: the calendar is counted in days and lists a row per
  // year, and a box offering to filter a thousand rows of three would lie.
  const listed = (html.match(/ data-row[ =>]/g) ?? []).length;

  const tools =
    listed > 8 || section.csv
      ? `<div class="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2">
           ${
             listed > 8
               ? `<input id="filter" type="search" class="field w-full text-sm sm:w-64" placeholder="Filter ${num(listed)} rows" aria-label="Filter rows in this section">`
               : ""
           }
           ${section.csv && rows > 0 ? `<button id="dl-table" type="button" class="btn">Download table</button>` : ""}
         </div>`
      : "";

  const split = html.indexOf("</header>");
  pane.innerHTML =
    split > 0 && tools
      ? `${html.slice(0, split + 9)}${tools}${html.slice(split + 9)}`
      : html;
  pane.insertAdjacentHTML(
    "beforeend",
    `<p id="no-match" class="mark mark-blocked mt-2 hidden py-0.5 text-[0.9375rem] text-ink-soft">No row in this section matches that filter.</p>`,
  );

  refreshScrollBoxes();

  for (const button of document.querySelectorAll<HTMLButtonElement>("[data-section]")) {
    button.setAttribute("aria-current", String(button.dataset["section"] === key));
  }
  const title = byId("index-title");
  if (title) title.textContent = section.title;
  const countEl = byId("index-count");
  if (countEl) countEl.textContent = rows ? num(rows) : "";
  byId<HTMLDetailsElement>("index")?.removeAttribute("open");

  const filter = byId<HTMLInputElement>("filter");
  filter?.addEventListener("input", () => applyFilter(filter.value));
  if (filter && typed) {
    filter.value = typed;
    applyFilter(typed);
  }
  byId("dl-table")?.addEventListener("click", (event) =>
    void rendered(event.currentTarget as HTMLButtonElement, "csv", section.csv),
  );

  // pushState, not replaceState: each section is a step the back button can
  // return to. Guarded so re-rendering the current section adds no entry.
  const address = key === "summary" ? window.location.pathname : `#${key}`;
  const current = window.location.hash ? window.location.hash : window.location.pathname;
  if (current !== address) history.pushState(null, "", address);
  if (moveFocus) {
    pane.focus({ preventScroll: true });
    pane.scrollIntoView({ block: "start" });
  }
}

function applyFilter(value: string): void {
  const query = value.trim().toLowerCase();
  let shown = 0;
  const rows = document.querySelectorAll<HTMLElement>("#pane [data-row]");
  for (const row of rows) {
    const hit = !query || (row.textContent ?? "").toLowerCase().includes(query);
    row.hidden = !hit;
    if (hit) shown++;
  }
  byId("no-match")?.classList.toggle("hidden", shown > 0 || rows.length === 0);
}

async function rendered(button: HTMLButtonElement, format: "md" | "csv", section?: string): Promise<void> {
  const report = state.report;
  const errorEl = byId("dl-error");
  if (!report) return;
  const label = button.textContent ?? "";
  button.disabled = true;
  button.textContent = "Preparing file";
  errorEl?.classList.add("hidden");
  try {
    await downloadRendered(report, format, section);
  } catch (error) {
    if (errorEl) {
      errorEl.textContent = `Could not build that file: ${error instanceof Error ? error.message : String(error)}. Download data still works, since it needs no server.`;
      errorEl.classList.remove("hidden");
    }
  } finally {
    button.disabled = false;
    button.textContent = label;
  }
}

/**
 * Runs the account this report is about again.
 *
 * The question it answers is the one a stored page provokes: the page says it
 * is a scan as it stood on its date, and the reader wants to know what is
 * there now. Without this the only way to ask was to go back to the cover and
 * type the login again, which is the same scan with extra steps.
 *
 * What comes back replaces what this deployment kept, because one account is
 * one scan. That is the same thing any scan of the account does, from the
 * cover or from here, and it is why the card a link unfurls into comes back
 * fresh as well: its address carries the scan's id.
 *
 * The token is whichever one the reader gave on the cover, if the browser
 * still holds it. There is no field for one on this screen, and a rescan that
 * silently dropped it would come back thinner than the report it replaces and
 * look like the account had lost something.
 */
function scanAgain(): void {
  const target = state.report?.target ?? state.target;
  if (!isUsername(target)) return;
  void scanFor(target, loadToken().token, true);
}

function newScan(): void {
  shownPath = "";
  state.error = null;
  state.target = "";
  state.history = null;
  state.stored = null;
  state.missing = "";
  state.report = null;
  // Back to the root, not to the address of the stored page the reader came
  // from: a new scan is not that page, and reloading there would show it again.
  history.replaceState(null, "", "/");
  mountCover();
}

/* ------------------------------------------------- one repository's past --- */

/**
 * Reads one repository's commit history and shows it.
 *
 * One request, with nothing to show until it returns: there are no collectors
 * to report in, only commits being paged through. So this screen is the clock
 * and the cancel button, and the answer is a page of its own.
 */
async function startRepoHistory(): Promise<void> {
  const repoInput = byId<HTMLInputElement>("repo");
  const authorInput = byId<HTMLInputElement>("repo-author");
  const help = byId("repo-help");
  const repo = cleanRepoName(repoInput?.value ?? "");
  const author = (authorInput?.value ?? "").trim().replace(/^@/, "");

  const complain = (message: string, field: HTMLInputElement | null) => {
    if (help) help.textContent = message;
    field?.focus();
  };
  if (!repo) return complain("Type the repository to read, as owner/name.", repoInput);
  if (!isRepoName(repo)) {
    return complain(
      "A repository is written owner/name, the way it appears in its address on GitHub.",
      repoInput,
    );
  }
  if (author && !isUsername(author)) {
    return complain(
      "A GitHub username has only letters, digits and single hyphens, and is at most 39 characters. Leave it empty to read every author.",
      authorInput,
    );
  }

  const token = byId<HTMLInputElement>("pat")?.value.trim() ?? "";
  const remember = byId<HTMLInputElement>("remember")?.checked ?? false;
  if (asksForToken()) storeToken(token, remember);

  state.repo = repo;
  state.repoAuthor = author;
  state.error = null;
  state.errorFrom = "repo";
  state.report = null;
  state.stored = null;
  state.missing = "";

  const started = Date.now();
  const line = (seconds: number) =>
    `Reading the commits of ${repo}${author ? ` by ${author}` : ""}, a hundred at a time. There is no progress to show until it returns. ${clock(seconds)} so far.`;
  mountScanning({ heading: escapeHtml(repo), note: line(0), sweep: true });
  ticker = window.setInterval(() => {
    const status = byId("scan-status");
    if (status) status.textContent = line(Math.round((Date.now() - started) / 1000));
  }, 1000);
  const abort = new AbortController();
  cancelScan = () => abort.abort();

  try {
    const read = await fetchRepoHistory(repo, author, token, abort.signal);
    state.history = read;
    history.replaceState(null, "", "/");
    mountHistory(read);
  } catch (error) {
    window.clearInterval(ticker);
    state.error =
      error instanceof ScanCancelled ? null : error instanceof Error ? error.message : String(error);
    mountCover();
  } finally {
    window.clearInterval(ticker);
    cancelScan = null;
    // However it ended, it may have spent from the deployment's allowance.
    allowanceMoved();
  }
}

/** How many of a history's own remarks mean it may be missing something. */
function historyGaps(read: RepoHistory): number {
  return (read.warnings ?? []).filter((w) => kindOf(w) === "gap").length;
}

function mountHistory(read: RepoHistory): void {
  window.clearInterval(ticker);
  document.title = `${read.repo} | gosint`;
  // Read in this browser, at nobody's address: not a page to index.
  setRobots(false);
  const gaps = historyGaps(read);
  const took = duration(read.started_at, read.finished_at);

  root.innerHTML = `<div class="lift flex min-h-dvh flex-col">
    <header class="band gutter pb-7 pt-4">
      ${topBar(true)}
      <div class="mt-6 flex flex-wrap items-end justify-between gap-x-10 gap-y-5">
        <div class="min-w-0">
          <h1 class="font-mono text-[1.75rem] font-medium leading-none tracking-[-0.04em] [overflow-wrap:anywhere] sm:text-[2.25rem]">${escapeHtml(read.repo)}</h1>
          <p class="mt-2.5 text-sm leading-relaxed text-ink-soft">
            ${num(read.commits_read)} ${read.commits_read === 1 ? "commit" : "commits"} read${took ? ` in ${escapeHtml(took)}` : ""}${
              gaps
                ? `, with ${num(gaps)} recorded ${gaps === 1 ? "gap" : "gaps"}`
                : ", with no gaps"
            }.
          </p>
        </div>
        <div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto">
          <button id="dl-history" type="button" class="btn">Download data</button>
          <button id="restart" type="button" class="btn btn-primary hidden sm:inline-flex">New scan</button>
        </div>
      </div>
    </header>

    <div class="gutter mx-auto w-full max-w-[100rem] flex-1 pb-16 pt-7 lg:pt-9">
      <main id="pane" tabindex="-1" aria-labelledby="pane-title" class="min-w-0 max-w-[90rem] outline-none">${renderRepoHistory(read, layout())}</main>
    </div>
  </div>`;

  wireTopBar();
  refreshScrollBoxes();
  byId("restart")?.addEventListener("click", newScan);
  byId("restart-top")?.addEventListener("click", newScan);
  byId("dl-history")?.addEventListener("click", () => downloadHistoryJson(read));
}

/* ----------------------------------------------------------------- scan --- */

async function startScan(): Promise<void> {
  const input = byId<HTMLInputElement>("target");
  const help = byId("target-help");
  const target = (input?.value ?? "").trim().replace(/^@/, "");

  const complain = (message: string) => {
    if (help) help.textContent = message;
    input?.focus();
  };
  if (!target) return complain("Type the username of the account to scan.");
  if (!isUsername(target)) {
    return complain("A GitHub username has only letters, digits and single hyphens, and is at most 39 characters.");
  }

  const token = byId<HTMLInputElement>("pat")?.value.trim() ?? "";
  const remember = byId<HTMLInputElement>("remember")?.checked ?? false;
  const deep = byId<HTMLInputElement>("deep")?.checked ?? true;
  if (asksForToken()) storeToken(token, remember);
  await scanFor(target, token, deep);
}

/**
 * Runs one account and shows the report.
 *
 * Apart from startScan because a scan is started from two places now: the
 * field on the cover, and Scan again on a report. Everything above this is
 * reading the form; everything below it is the scan, and the two callers must
 * not become two implementations of one scan that drift apart.
 */
async function scanFor(target: string, token: string, deep: boolean): Promise<void> {
  // A scan is not started on an allowance the server has just measured at
  // nothing left. What such a scan comes back as was read off this
  // deployment: the profile, and twenty six parts refused one after another,
  // kept as one of the three readings of that account this deployment holds
  // in a day, and shown at its page as the newest. The cover has printed the
  // number all along; this is the page acting on it.
  const spent = hosted() ? outOfScans(watch?.current() ?? null, { token: !!token, now: Date.now() }) : "";
  if (spent) {
    // Said where the reader is standing. On a report that is the line the
    // header keeps for a refusal, and the report stays where it is: nothing
    // has gone wrong with the one they are reading.
    const inPlace = state.report ? byId("dl-error") : null;
    if (inPlace) {
      inPlace.textContent = spent;
      inPlace.classList.remove("hidden");
      return;
    }
    state.error = spent;
    state.errorFrom = "allowance";
    mountCover();
    return;
  }
  state.target = target;
  state.error = null;
  state.errorFrom = "scan";
  state.history = null;
  state.report = null;
  // Whatever is about to be shown was run here and now, so it is not the
  // stored page the reader may have arrived on.
  state.stored = null;
  state.missing = "";
  // The address becomes the account's the moment the scan starts, not when
  // it finishes. It is the address the report will live at once the scan is
  // kept, so it is worth copying and sending from the first second, and a
  // reload lands somewhere that means something instead of on the cover.
  atAccount(target);
  // Run here, now, and on the deployment's own allowance rather than on one
  // the reader brought. The second half is the part that was missing: it was
  // set true whatever token was given, and the note it decides then told a
  // reader who had just used a token of their own that a token of their own
  // would work. See ranOutNote.
  state.ranHere = !token;

  try {
    let report: Report;
    if (hosted() && state.meta.steps) {
      report = await runStepScan(target, token);
    } else if (hosted()) {
      const anonymous = !token && !state.meta.server_token;
      const started = Date.now();
      const line = (seconds: number) =>
        `${anonymous ? "Scanning without a token, on a reduced plan. " : ""}This is one request with no progress to show until it returns. ${clock(seconds)} so far${anonymous ? "." : "; a large account can take a few minutes."}`;
      mountScanning({ heading: accountHeading(target), note: line(0), sweep: true });
      ticker = window.setInterval(() => {
        const status = byId("scan-status");
        if (status) status.textContent = line(Math.round((Date.now() - started) / 1000));
      }, 1000);
      const abort = new AbortController();
      cancelScan = () => abort.abort();
      report = await scanHosted(target, token, abort.signal);
    } else {
      mountScanning({
        heading: accountHeading(target),
        note: "Collectors run in order. Each line below is one of them reporting in.",
        sweep: false,
      });
      const run = scanLocal(target, deep, {
        onProgress: logProgress,
        onQuota(buckets) {
          state.quota = buckets;
        },
      });
      cancelScan = run.abort;
      report = await run.done;
    }
    state.report = report;
    state.section = "summary";
    atAccount(report.target || target);
    mountDossier(report);
    drawRanOut();
  } catch (error) {
    window.clearInterval(ticker);
    // The deployment holds every reading of this account it keeps today. The
    // readings themselves are the answer to what the reader wanted, and they
    // are on that account's page, with the line that says when another is
    // possible. Landing them on the cover instead would be a refusal and
    // nothing else.
    if (error instanceof StepError && error.code === "account_limit") {
      cancelScan = null;
      await openStoredPage(target);
      return;
    }
    state.error =
      error instanceof ScanCancelled
        ? null
        : error instanceof Error
          ? error.message
          : String(error);
    mountCover();
  } finally {
    window.clearInterval(ticker);
    cancelScan = null;
    // However it ended, it may have spent from the deployment's allowance.
    allowanceMoved();
  }
}

/**
 * Shows a hosted scan that runs one collector at a time.
 *
 * The loop itself is scanInSteps in scan.ts, which knows nothing of the page
 * so that it can be tested. What stays here is what the page adds to it: the
 * scan screen, the status line with its clock, and the cancel button.
 */
async function runStepScan(target: string, token: string, resume?: { run: string; at: number }): Promise<Report> {
  const names = state.meta.collectors;
  const anonymous = !token && !state.meta.server_token;
  const started = Date.now();
  let step = 0;
  const line = (at: number) =>
    `${anonymous ? "Scanning without a token, on a reduced plan. " : ""}Step ${Math.min(at + 1, names.length)} of ${names.length}. ${clock(Math.round((Date.now() - started) / 1000))} so far.`;
  // Called by the clock and again the moment a step returns, so the count
  // never lags a second behind the log line that just appeared.
  const refreshStatus = (at: number) => {
    const status = byId("scan-status");
    if (status) status.textContent = line(at);
  };

  mountScanning({ heading: accountHeading(target), note: line(0), sweep: false });
  ticker = window.setInterval(() => refreshStatus(step), 1000);

  const abort = new AbortController();
  cancelScan = () => abort.abort();

  return scanInSteps({
    target,
    token,
    collectors: names,
    anonymous,
    resume,
    // Written down as the scan moves, so clicking the wordmark by mistake,
    // or a reload for any other reason, does not throw the scan away: the
    // report is on the server and this is the note of where to pick it up.
    onPlace(place) {
      rememberRun(place ? { run: place.run, target, at: place.at } : null);
    },
    step: stepHosted,
    // Passing it is what lets the loop ask the server to keep this scan's
    // state, and so what lets the finished scan be stored at /{login}. A
    // deployment that keeps nothing simply answers with no run.
    finish: finishHosted,
    onProgress(event) {
      logProgress(event);
      // The count the clock reads. It is the number of steps over with, which
      // is also the place in the list of the step now running.
      step = event.done;
      // Redrawn at once, whether the step returned or failed: the log has
      // just gained a line for it, and a status that still names the step
      // before contradicts the log until the clock catches up.
      refreshStatus(step);
    },
    signal: abort.signal,
  });
}

/* ----------------------------------------------------------------- boot --- */

/**
 * Shows the scan this deployment kept for the account in the address.
 *
 * Nothing runs: the report comes from the store and is rendered by the same
 * code a live scan is, so there is one renderer and not two. An account
 * nothing is stored for gets the cover with an explanation, never an empty
 * report, which a reader would take for an account with nothing to find.
 */
/**
 * The address a stored page is being shown at, lower cased.
 *
 * Kept because popstate fires for a hash moving as well as for the path, and
 * a page that refetched itself every time a section changed would throw away
 * the pane the reader was on. Comparing the address rather than the id is
 * what makes /{login} and /{login}/{newest id} tell themselves apart: they
 * are the same reading at two addresses, and stepping between them is a
 * move the reader made.
 */
let shownPath = "";

function atPath(at: { login: string; id: number }): string {
  return (at.id > 0 ? `/${at.login}/${at.id}` : `/${at.login}`).toLowerCase();
}

async function openStoredPage(login: string, id = 0): Promise<void> {
  try {
    const scan = await fetchStored(login, id);
    shownPath = atPath({ login, id });
    state.stored = scan;
    // Read from the store, not run here, whatever a previous screen in this
    // tab was.
    state.ranHere = false;
    state.report = scan.report;
    state.target = scan.report.target || login;
    state.section = "summary";
    mountDossier(scan.report);
    drawRanOut();
    // After the page is up. The list decorates a page that already works, so
    // it must never hold it back and must never break it.
    void showEarlierScans(login, scan.id);
  } catch (error) {
    state.stored = null;
    if (error instanceof StoredMissing) {
      state.missing = login;
      state.readingGone = error.gone;
    } else {
      state.error = error instanceof Error ? error.message : String(error);
      state.errorFrom = "scan";
      state.target = login;
    }
    mountCover();
  }
}

/**
 * Lists the readings of this account kept here, under the report.
 *
 * Asked for after the page is up, and every failure is an empty list: this
 * decorates a page that already works, so it must never hold the page back
 * and must never be the reason one does not appear.
 */
async function showEarlierScans(login: string, current: number): Promise<void> {
  const held = await fetchStoredScans(login);
  const box = byId("earlier");
  // The reader may have gone back to the cover while this was on its way.
  if (!box || !state.stored) return;
  box.innerHTML = earlierScans(login, current, held);
  box.hidden = box.innerHTML === "";
  // The readings are a calendar with a year to choose, and they are in the
  // report's header rather than in the pane the charts are wired in.
  wireYearPicker(box);
}

/**
 * Picks up a scan this tab was driving when the page went away.
 *
 * Only a hosted scan with run state can be picked up, and that is not a
 * shortcoming of this function: the server holds the report for one of
 * those, so there is something to carry on from. A scan on the local server
 * runs inside the request the browser opened, so closing that request ends
 * it, and what it had collected is in the local store and listed on the
 * cover rather than resumed here.
 *
 * Anything that goes wrong is answered by forgetting the run and showing the
 * cover. A run the server has given up on answers 410, which the loop turns
 * into carrying the report itself, and there is no report to carry here.
 */
async function resumeScan(): Promise<boolean> {
  const place = recallRun();
  if (!place || !hosted() || !state.meta.steps) return false;
  const names = state.meta.collectors;
  if (place.at <= 0 || place.at > names.length) {
    rememberRun(null);
    return false;
  }
  state.target = place.target;
  atAccount(place.target);
  const token = loadToken().token;
  // Picked up where it left off is still run here: the same scan, on the same
  // allowance, and it must not be described differently for having survived
  // a reload.
  state.ranHere = !token;
  try {
    const report = await runStepScan(place.target, token, { run: place.run, at: place.at });
    state.report = report;
    state.section = "summary";
    atAccount(report.target || place.target);
    mountDossier(report);
    drawRanOut();
  } catch (error) {
    rememberRun(null);
    window.clearInterval(ticker);
    state.error = error instanceof ScanCancelled ? null : error instanceof Error ? error.message : String(error);
    mountCover();
  } finally {
    window.clearInterval(ticker);
    cancelScan = null;
    // However it ended, it may have spent from the deployment's allowance.
    allowanceMoved();
  }
  return true;
}

async function boot(): Promise<void> {
  // The attribute is already on the document: the inline script in the page's
  // head put it there before anything was painted, which is the whole reason
  // that script exists. This is the rest of applying a theme, which can wait
  // for the bundle because it is about the browser's own bar and not about
  // the page: the theme-color tags still have the machine's answer in them.
  applyTheme(document, readTheme());
  try {
    state.meta = await fetchMeta();
    // Built from the first answer, and reading again only while the page is
    // on screen: a tab left open for an hour would otherwise ask sixty
    // times for a number nobody is looking at.
    watch = watchAllowance({
      first: state.meta,
      read: fetchMeta,
      redraw: () => {
        drawAllowance();
        drawRanOut();
      },
      page: document,
    });
  } catch {
    state.meta = { mode: "local", collectors: [] };
  }
  // A scan this tab was driving comes first, before the address is read: the
  // page may have been reloaded from under one, and the server is still
  // holding everything it had collected.
  if (await resumeScan()) return;

  // The address decides first. /{login} is a page of its own on a deployment
  // that keeps scans, /{login}/{id} is one of the readings it kept, and on a
  // deployment that keeps nothing either is the cover saying so.
  const at = storedAddress(window.location.pathname);
  if (at) {
    await openStoredPage(at.login, at.id);
    return;
  }
  if (!hosted()) {
    state.quota = await fetchQuota();
    const existing = await fetchExistingReport();
    if (existing) {
      state.report = existing;
      state.target = existing.target;
      mountDossier(existing);
      drawRanOut();
      return;
    }
  }
  mountCover();
}

narrow.addEventListener("change", () => {
  const pane = byId("pane");
  if (!pane) return;
  // The same records are set differently at phone width, so the pane on
  // screen is drawn again rather than left in the other shape.
  if (state.report) showSection(state.section, false);
  else if (state.history) {
    pane.innerHTML = renderRepoHistory(state.history, layout());
    refreshScrollBoxes();
  }
});

// A table starts and stops overflowing at any width, not only at the one
// breakpoint the layout turns on, so the tab stops are read again whenever
// the window settles.
let scrollBoxTimer = 0;
window.addEventListener("resize", () => {
  window.clearTimeout(scrollBoxTimer);
  scrollBoxTimer = window.setTimeout(refreshScrollBoxes, 150);
});

/**
 * Shows whatever the address names, without touching the address itself.
 *
 * This is the half of boot that is about the path, pulled out so that the
 * back button can use it: boot also fetches the meta, which is already held
 * by the time anybody can press anything.
 */
async function showAddress(): Promise<void> {
  const at = storedAddress(window.location.pathname);
  if (at) {
    // Already showing it: a hash moving under us is not a reason to fetch
    // the page again. The reading has to match as well as the account, or
    // stepping back from one reading to another would do nothing.
    if (state.stored && shownPath === atPath(at)) return;
    await openStoredPage(at.login, at.id);
    return;
  }
  // The root. Nothing of the report that was on screen survives, or the
  // cover would be drawn over the top of state that says a report is open.
  shownPath = "";
  state.report = null;
  state.stored = null;
  state.history = null;
  state.missing = "";
  state.error = null;
  mountCover();
}

/**
 * The browser's back and forward buttons, for the path.
 *
 * A scan pushes /{login} when it starts, which is the entry there is to go
 * back from, and nothing listened for the move: Back changed the address bar
 * and left the report on screen, so the page said one thing and showed
 * another until the reader pressed Back a second time and left the site
 * altogether. The hashchange listener below does not cover it, because
 * hashchange does not fire when the path is what changed.
 */
window.addEventListener("popstate", () => {
  // A scan in flight owns the address, having pushed it a moment ago. The
  // reader asked to go back a page, not to throw a scan away, and this page
  // cannot do the first without the second.
  if (cancelScan) return;
  void showAddress();
});

// Sections live in the address, so the browser's back and forward buttons,
// and a link someone pasted, all land on the right one.
window.addEventListener("hashchange", () => {
  const key = window.location.hash.slice(1) || "summary";
  const known = SECTIONS.some((s) => s.key === key) || (key === CHANGES && hasChanges());
  if (state.report && byId("pane") && key !== state.section && known) showSection(key, false);
});

void boot();
