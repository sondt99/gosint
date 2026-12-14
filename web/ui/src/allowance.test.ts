import { describe, expect, it } from "vitest";
import { allowanceView, outOfScans, ranOut, ranOutNote, resetOf } from "./allowance";
import type { Allowance, Report, Warning } from "./types";

// What this file is about: a thin report has to say whether there was little
// to find or whether it was not looked for, and a scan that cannot answer
// anything should not be started at all. Both were decided from numbers this
// page already had and did nothing with.

const NOW = Date.parse("2026-12-13T10:02:00Z");

function allowance(over: Partial<Allowance> = {}): Allowance {
  return {
    scans: 0,
    requests: 2,
    limit: 60,
    reset_at: "2026-12-13T10:32:00Z",
    shared: true,
    ...over,
  };
}

function gap(collector: string, message: string): Warning {
  return { collector, kind: "gap", message, at: "2026-12-13T10:02:54Z" };
}

/** A stop as both parties write it: the page in scan.ts, the server in hosted/run.go. */
function stop(done: number, total: number, reason: string): Warning {
  return gap("hosted", `the scan stopped after ${done} of ${total} parts, so the rest is missing. ${reason}`);
}

// The two refusals, quoted from where they are written: explain and admit in
// the hosted package. A reader of a kept scan meets these words and nothing
// else, so the page has to recognise them exactly as they are sent.
const GITHUB_IS_SPENT =
  "GitHub's anonymous allowance for this server is used up. Anonymous requests share 60 per hour across everyone leaving through the same address, and that has run out for now. Add your own token to scan with your own allowance of 5000 per hour.";
const SHARE_IS_SPENT =
  "This server lets each visitor make about 6 scan(s) an hour on its own GitHub allowance, which everyone using it shares, and this address has used that up. It starts again in 58 minute(s). A scan made with your own GitHub token spends your own allowance and is not limited here.";

function report(warnings: Warning[], collectors = 27): Report {
  return {
    schema: 2,
    tool: "gosint",
    target: "octocat",
    started_at: "2026-12-13T10:02:46Z",
    finished_at: "2026-12-13T10:02:50Z",
    plan: { collectors: Array.from({ length: collectors }, (_, i) => `c${i}`) },
    warnings,
  } as Report;
}

/* ------------------------------------------------ what a stop is read as --- */

describe("a scan that stopped short", () => {
  it("counts every part after the stop, and names which allowance it was", () => {
    const out = ranOut(report([stop(1, 27, GITHUB_IS_SPENT)]));
    expect(out).toEqual({ parts: 26, of: 27, limited: false, pace: false });

    const mine = ranOut(report([stop(1, 27, SHARE_IS_SPENT)]));
    expect(mine).toEqual({ parts: 26, of: 27, limited: true, pace: false });
  });

  it("leaves alone a stop that was not about an allowance", () => {
    // The server writes a stop for whatever refused the step. A timeout is
    // not the allowance running out, and a header that said so would be a
    // claim nobody measured.
    expect(ranOut(report([stop(1, 27, "GitHub did not answer in time.")]))).toBeNull();
  });

  it("counts the parts a spent allowance starved, with no stop at all", () => {
    const out = ranOut(
      report([
        gap("commits", "the request allowance ran out before this was read"),
        gap("prs", "rate limit exceeded"),
        gap("stars", "read the newest 100 starred repositories and stopped there"),
      ]),
    );
    expect(out).toEqual({ parts: 2, of: 27, limited: false, pace: false });
  });

  it("is nothing at all for a report whose gaps are the ordinary caps", () => {
    expect(ranOut(report([gap("stars", "read the newest 100 and stopped there")]))).toBeNull();
    expect(ranOut(report([]))).toBeNull();
  });

  it("does not read a stop out of a gap some other collector wrote", () => {
    // The same sentence under a collector's name is that collector saying it,
    // not the scan ending: one part starved, not twenty six missing. Only
    // the server and the page file a stop, and both file it under "hosted".
    const out = ranOut(report([gap("commits", `the scan stopped after 1 of 27 parts, so the rest is missing. ${GITHUB_IS_SPENT}`)]));
    expect(out).toEqual({ parts: 1, of: 27, limited: false, pace: false });
  });
});

/* --------------------------------------------------- the sentence it gets --- */

/* ------------------------------------------ GitHub's other limit --- */

// GitHub's own words when it asks a caller to slow down, quoted from a 403
// a scan met with thousands of requests still unspent.
const PACE_REFUSED =
  'pull request search page 1 failed (ghclient: 403 from https://api.github.com/search/issues?q=author%3Aoctocat: {"documentation_url": "https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits", "message": "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}), so the list is shorter than planned';

describe("a scan GitHub asked to slow down", () => {
  it("is not counted as an allowance that ran out", () => {
    const out = ranOut(report([gap("prs", PACE_REFUSED)]));
    expect(out).toEqual({ parts: 1, of: 27, limited: false, pace: true });
  });

  it("says the one thing that works, and neither of the two that do not", () => {
    const said = ranOutNote(report([gap("prs", PACE_REFUSED)]), {
      allowance: { scans: 148, requests: 4453, limit: 5000, reset_at: "", shared: true },
      here: true,
      now: Date.parse("2026-12-14T13:50:00Z"),
    });
    expect(said).toContain("asked this scan to slow down");
    expect(said).toContain("clears in a minute");
    // The hour is for an allowance, and this was not one. A token of the
    // reader's own meets the same limit at the same pace.
    expect(said).not.toMatch(/every hour/);
    expect(said).not.toMatch(/token of your own/);
  });

  it("gives way to an allowance that really did run out", () => {
    const both = ranOut(report([gap("prs", PACE_REFUSED), stop(1, 27, GITHUB_IS_SPENT)]));
    expect(both).toEqual({ parts: 26, of: 27, limited: false, pace: false });
  });
});

describe("the note at the top of a thin report", () => {
  const kept = { allowance: null, here: false, now: NOW };

  it("says a kept reading ran on an allowance that was used up", () => {
    const said = ranOutNote(report([stop(1, 27, GITHUB_IS_SPENT)]), kept);
    expect(said).toContain("26 of this scan's 27 parts are missing or cut short");
    expect(said).toContain("the GitHub allowance it ran on was used up");
    expect(said).toContain("not for lack of anything to find");
  });

  it("tells one visitor's share from the whole allowance, on a kept reading too", () => {
    const said = ranOutNote(report([stop(1, 27, SHARE_IS_SPENT)]), kept);
    expect(said).toContain("had used up its share of this deployment's GitHub allowance");
    expect(said).not.toContain("the GitHub allowance it ran on was used up");
  });

  it("names the time it comes back for a scan run here and now", () => {
    const said = ranOutNote(report([stop(1, 27, GITHUB_IS_SPENT)]), {
      allowance: allowance(),
      here: true,
      now: NOW,
    });
    expect(said).toContain("this deployment's GitHub allowance");
    expect(said).toContain("everybody using this page shares");
    expect(said).toContain(resetOf(allowance().reset_at, NOW).clock);
  });

  it("says nothing when no allowance was spent", () => {
    expect(ranOutNote(report([]), kept)).toBe("");
  });
});

/* ------------------------------------------- a scan that must not start --- */

describe("starting a scan on an allowance that is spent", () => {
  it("is refused, in words that say what such a scan would leave behind", () => {
    const said = outOfScans(allowance(), { token: false, now: NOW });
    expect(said).toContain("used up its GitHub allowance for this hour");
    expect(said).toContain("everybody using this page shares");
    expect(said).toContain("10:32");
    expect(said).toContain("A token of your own works right now");
  });

  it("is allowed on anything short of a measured nothing", () => {
    // Scans left, a token of the visitor's own, and a number nobody could
    // measure. The server has the last word on all three.
    expect(outOfScans(allowance({ scans: 1 }), { token: false, now: NOW })).toBe("");
    expect(outOfScans(allowance(), { token: true, now: NOW })).toBe("");
    expect(outOfScans(null, { token: false, now: NOW })).toBe("");
  });

  it("says the allowance refills within the hour when the reset is not a time", () => {
    const said = outOfScans(allowance({ reset_at: "" }), { token: false, now: NOW });
    expect(said).toContain("refills it within the hour");
  });

  it("refuses exactly when the cover says there is nothing left", () => {
    // The line a reader is shown and the rule the button obeys are one
    // decision, so they cannot tell a reader two different things.
    for (const scans of [0, 1, 2]) {
      const view = allowanceView(allowance({ scans }), { token: false, now: NOW });
      expect(outOfScans(allowance({ scans }), { token: false, now: NOW }) !== "").toBe(view.state === "out");
    }
  });
});
