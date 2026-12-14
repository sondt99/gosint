// @vitest-environment happy-dom
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { StoredMissing, fetchPublished, fetchStored } from "./api";
import {
  earlierScans,
  missingNote,
  profileHref,
  publishedList,
  scannedAt,
  setRobots,
  storedAddress,
} from "./stored";
import type { PublishedProfile, Report, StoredScan, StoredScanInfo, StoredScanList } from "./types";

const HOSTILE = '"><img src=x onerror=alert(1)><script>alert(1)</script>';

const REPORT: Report = {
  schema: 2,
  tool: "gosint",
  target: "octocat",
  started_at: "2026-03-04T10:00:00Z",
  finished_at: "2026-03-04T10:02:00Z",
};

function storedScan(over: Partial<StoredScan> = {}): StoredScan {
  return {
    mode: "stored",
    login: "octocat",
    id: 7,
    scanned_at: "2026-03-04T10:02:00Z",
    stored_at: "2026-03-04T10:02:05Z",
    published: true,
    report: REPORT,
    ...over,
  };
}

function profile(over: Partial<PublishedProfile> = {}): PublishedProfile {
  return {
    login: "octocat",
    first_seen: "2026-03-04T10:02:05Z",
    updated_at: "2026-03-04T10:02:05Z",
    last_scanned: "2026-03-04T10:02:00Z",
    scan_count: 1,
    published: true,
    ...over,
  };
}

function stubFetch(answer: { ok?: boolean; status?: number; body?: unknown }): string[] {
  const asked: string[] = [];
  vi.stubGlobal("fetch", (url: string) => {
    asked.push(url);
    const { ok = true, status = 200, body = {} } = answer;
    return Promise.resolve({
      ok,
      status,
      json: () =>
        typeof body === "string"
          ? Promise.reject(new SyntaxError("Unexpected token <"))
          : Promise.resolve(body),
    } as Response);
  });
  return asked;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

/* ------------------------------------------------------- the address --- */

describe("the address a stored scan is served at", () => {
  it("reads a login, with no reading named", () => {
    expect(storedAddress("/octocat")).toEqual({ login: "octocat", id: 0 });
    expect(storedAddress("/octocat/")).toEqual({ login: "octocat", id: 0 });
    expect(storedAddress("/a-b-c")).toEqual({ login: "a-b-c", id: 0 });
    expect(storedAddress("/a")).toEqual({ login: "a", id: 0 });
    expect(storedAddress(`/${"a".repeat(39)}`)).toEqual({ login: "a".repeat(39), id: 0 });
  });

  // The second address, /{login}/{id}, is one of the readings kept of that
  // account. It is what makes them reachable at all: without an address of
  // their own they would be rows nothing can link to.
  it("reads the reading a path names", () => {
    expect(storedAddress("/octocat/42")).toEqual({ login: "octocat", id: 42 });
    expect(storedAddress("/octocat/1")).toEqual({ login: "octocat", id: 1 });
    expect(storedAddress("/a-b-c/999999")).toEqual({ login: "a-b-c", id: 999999 });
  });

  // An id goes into a request, so it is read as digits and nothing else.
  // Number(" 12 ") is 12 and Number("0x10") is 16, and either would turn a
  // path nobody wrote into a reading somebody gets.
  it("reads nothing as a reading but digits", () => {
    for (const path of [
      "/octocat/0",
      "/octocat/-1",
      "/octocat/ 42",
      "/octocat/42 ",
      "/octocat/0x10",
      "/octocat/4e2",
      "/octocat/42.0",
      "/octocat/+42",
      "/octocat/42/more",
    ]) {
      expect(storedAddress(path), path).toBeNull();
    }
  });

  // The page's own script runs at every address a deployment hands it, so the
  // API and the assets have to be paths it does not read as an account.
  it.each([
    "/",
    "",
    "/api/stored",
    "/api/scan",
    "/static/main.js",
    "/index.html",
    "/favicon.ico",
    "/.well-known/security.txt",
    "/not--valid",
    "/-leading",
    "/trailing-",
    `/${"a".repeat(40)}`,
    "/octocat/not-a-number",
    `/${HOSTILE}`,
  ])("is not an account at %s", (path) => {
    expect(storedAddress(path)).toBeNull();
  });

  it("builds a link only from a name that can be a login", () => {
    expect(profileHref("octocat")).toBe("/octocat");
    for (const bad of ["", "not--valid", "-leading", "a/b", HOSTILE, "javascript:alert(1)"]) {
      expect(profileHref(bad), bad).toBeNull();
    }
  });
});

/* ------------------------------------------------------ what it shows --- */

describe("a stored scan on the page", () => {
  it("writes the date for that record, as the reader's own clock has it", () => {
    expect(scannedAt(storedScan())).toContain("2026");
  });

  it("says so when the date was never recorded, rather than showing nothing", () => {
    expect(scannedAt(storedScan({ scanned_at: "0001-01-01T00:00:00Z" }))).toContain("unrecorded");
  });

  // Twenty readings were removed from the deployment at once, and every
  // link to one of them said the account had never been scanned, with that
  // account's own page one click away.
  it("says a reading has gone rather than that the account was never read", () => {
    const html = missingNote("octocat", true);
    expect(html).toContain("not kept any more");
    expect(html).not.toContain("Nothing is stored");
    expect(html).toContain('href="/octocat"');
  });

  it("explains an account nothing is stored for, and never renders an empty report", () => {
    const html = missingNote("octocat");
    expect(html).toContain("Nothing is stored for");
    expect(html).toContain("octocat");
    expect(html).toMatch(/not\s+a report of an account with nothing to find/);
  });

  it("escapes a login on its way into the page", () => {
    const html = missingNote(HOSTILE);
    expect(html).not.toContain("<script>");
    expect(html).not.toContain("<img");
    expect(html).toContain("&lt;script&gt;");
  });
});

/* ------------------------------------------------------------ robots --- */

describe("whether a crawler may index the page", () => {
  function robots(): string {
    document.head.innerHTML = `<meta name="robots" content="noindex, nofollow">`;
    return document.querySelector<HTMLMetaElement>('meta[name="robots"]')?.content ?? "";
  }

  it("asks not to be indexed unless the page was published", () => {
    robots();
    setRobots(false);
    expect(document.querySelector<HTMLMetaElement>('meta[name="robots"]')?.content).toBe("noindex, nofollow");
    setRobots(true);
    expect(document.querySelector<HTMLMetaElement>('meta[name="robots"]')?.content).toBe("index, follow");
    // And back again, so leaving a published page for a scan of one's own
    // does not leave the page inviting a crawler.
    setRobots(false);
    expect(document.querySelector<HTMLMetaElement>('meta[name="robots"]')?.content).toBe("noindex, nofollow");
  });

  it("does nothing at all when the document has no robots meta", () => {
    document.head.innerHTML = "";
    expect(() => setRobots(true)).not.toThrow();
  });
});

/* -------------------------------------------------- the published list --- */

describe("the accounts this deployment publishes", () => {
  // The list drops the year from a date of the year being read in, so the
  // clock is held still: read in another year these dates would be written
  // differently and this file would say so only then.
  beforeAll(() => vi.useFakeTimers({ toFake: ["Date"], now: new Date("2026-06-01T09:00:00Z") }));
  afterAll(() => vi.useRealTimers());

  it("lists each one at its own address", () => {
    const html = publishedList([profile(), profile({ login: "a-friend", display_name: "A Friend" })]);
    expect(html).toContain('href="/octocat"');
    expect(html).toContain('href="/a-friend"');
    expect(html).toContain("A Friend");
    // Said as pages on this deployment, not as scans in this browser.
    expect(html).toMatch(/at an address of its own/);
  });

  it("is nothing at all when nothing is published", () => {
    expect(publishedList([])).toBe("");
  });

  // The server sends the newest few and no more, so this list is a sample
  // and must not read as a census. A count here would say how many people
  // this deployment holds, which is the one thing the listing withholds: a
  // directory of people is worth more to somebody collecting them than the
  // sum of its entries.
  it("says nothing about how many accounts are held here", () => {
    for (const n of [1, 3, 10]) {
      const html = publishedList(
        Array.from({ length: n }, (_, i) => profile({ login: `account-${i}` })),
      );
      expect(html).toMatch(/read most recently/);
      // No number in the words that introduce the list, which is the part
      // that used to carry the total. The tag's own classes are not words.
      const intro = html.slice(html.indexOf("<p"), html.indexOf("</p>"));
      expect(intro.slice(intro.indexOf(">") + 1)).not.toMatch(/\d/);
    }
  });

  it("leaves out a row whose login could not be an address", () => {
    const html = publishedList([profile({ login: HOSTILE }), profile()]);
    expect(html).not.toContain("<img");
    expect(html).not.toContain("onerror");
    expect(html).toContain('href="/octocat"');
  });

  // The line above this list says each entry is a scan as it stood on its
  // date. updated_at is when the account's ROW was last written, which moves
  // when a page is published as well, so publishing a scan from the morning
  // in the evening listed it as the evening. Measured on the deployment: an
  // account scanned 10:05 and republished 19:06 was shown as 19:06.
  it("shows when the scan finished, not when the row was last written", () => {
    const html = publishedList([
      profile({ last_scanned: "2026-03-04T10:02:00Z", updated_at: "2026-03-09T19:06:00Z" }),
    ]);
    expect(html).toContain("04 Mar, 10:02");
    expect(html).not.toContain("09 Mar");
  });

  // A deployment answering from a build that predates the field.
  it("falls back to the row's date when the scan's is missing", () => {
    const html = publishedList([profile({ last_scanned: "", updated_at: "2026-03-09T19:06:00Z" })]);
    expect(html).toContain("09 Mar, 19:06");
  });

  // The zone is said once, over the list. Inside it the year is said only
  // when it is not the year the reader is in, which is when it is the thing
  // that tells one row from another.
  it("keeps the year of a scan taken in another one", () => {
    const html = publishedList([profile({ last_scanned: "2024-03-04T10:02:00Z" })]);
    expect(html).toContain("04 Mar 2024, 10:02");
    expect(html).not.toContain("10:02 UTC");
  });

  it("escapes a display name the account chose", () => {
    const html = publishedList([profile({ display_name: HOSTILE })]);
    expect(html).not.toContain("<script>");
    expect(html).toContain("&lt;script&gt;");
  });

  // This list lives in the cover's narrow sidebar. A one line row takes its
  // width from whichever part may truncate, and there that part was the
  // login: "@sondt99" came out "@sondt...", which makes the one thing the
  // row is about unreadable. A date can sit on its own line; an identifier
  // cannot be shortened.
  it("gives the login a line of its own, so it is never shortened", () => {
    const html = publishedList([profile({ login: "sondt99", display_name: "A Long Display Name" })]);
    expect(html).toContain("stored-run-stack");
    // The login carries no truncate of its own that could cut it.
    const row = html.slice(html.indexOf("stored-run-stack"));
    const loginAt = row.indexOf("sondt99");
    const dateAt = row.indexOf("Mar") >= 0 ? row.indexOf("Mar") : row.length;
    expect(loginAt).toBeLessThan(dateAt);
  });
});

/* -------------------------------------------------------- the request --- */

describe("asking the server for a stored scan", () => {
  it("asks for the newest scan of an account", async () => {
    const asked = stubFetch({ body: storedScan() });
    const got = await fetchStored("octocat");
    expect(asked[0]).toBe("/api/stored?login=octocat");
    expect(got.id).toBe(7);
    expect(got.report.target).toBe("octocat");
  });

  it("asks for the account and nothing else: there is only one scan of it", async () => {
    const asked = stubFetch({ body: storedScan() });
    await fetchStored("octocat");
    expect(asked[0]).toBe("/api/stored?login=octocat");
  });

  it("escapes a login on its way into the request", async () => {
    const asked = stubFetch({ body: storedScan() });
    await fetchStored("a b&c=d");
    expect(asked[0]).toBe("/api/stored?login=a%20b%26c%3Dd");
  });

  // The one that matters: an account nothing is stored for is its own answer,
  // and the page shows an explanation rather than an empty report.
  it("tells an account nothing is stored for apart from a failure", async () => {
    stubFetch({ ok: false, status: 404, body: { code: "not_scanned", error: "octocat has not been scanned here." } });
    await expect(fetchStored("octocat")).rejects.toBeInstanceOf(StoredMissing);
  });

  it("treats a 404 with no readable body the same way", async () => {
    stubFetch({ ok: false, status: 404, body: "<html>" });
    await expect(fetchStored("octocat")).rejects.toBeInstanceOf(StoredMissing);
  });

  it("carries the server's own words for anything else", async () => {
    stubFetch({ ok: false, status: 503, body: { error: "the store for kept scans could not be reached" } });
    await expect(fetchStored("octocat")).rejects.toThrow("could not be reached");
  });

  it("refuses an answer with no report in it rather than showing an empty one", async () => {
    stubFetch({ body: { mode: "stored", login: "octocat", id: 7 } });
    await expect(fetchStored("octocat")).rejects.toThrow("no report");
  });

  it("reads the published listing, and makes an empty list of anything else", async () => {
    stubFetch({ body: { mode: "stored", profiles: [profile()] } });
    expect(await fetchPublished()).toHaveLength(1);

    stubFetch({ body: { mode: "stored" } });
    expect(await fetchPublished()).toEqual([]);

    stubFetch({ ok: false, status: 404, body: {} });
    expect(await fetchPublished()).toEqual([]);

    vi.stubGlobal("fetch", () => Promise.reject(new Error("network down")));
    expect(await fetchPublished()).toEqual([]);
  });
});

/* ------------------------------------- the readings kept of an account --- */

function reading(over: Partial<StoredScanInfo> = {}): StoredScanInfo {
  return { id: 9, login: "octocat", finished_at: "2026-03-04T10:02:00Z", published: true, ...over };
}

function held(scans: StoredScanInfo[], over: Partial<StoredScanList> = {}): StoredScanList {
  return { mode: "stored", login: "octocat", scans, limit: 3, used: scans.length, ...over };
}

describe("the readings kept of an account", () => {
  it("links each one at an address of its own", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8 }), reading({ id: 7 })]));
    expect(html).toContain('href="/octocat/8"');
    expect(html).toContain('href="/octocat/7"');
    // The one being read is in the list and marked, not left out: the list
    // is the whole of what is kept, not a list of the others.
    expect(html).not.toContain('href="/octocat/9"');
    expect(html).toContain('aria-current="page"');
    expect(html).toContain("the one shown");
  });

  it("says nothing of a day that holds one reading, because the record already has", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8, finished_at: "2026-03-01T07:30:00Z" })]));
    expect(html).not.toContain("10:02 UTC");
    // Another day is a square: its date is what the square is called, and
    // the square is the way to it.
    expect(html).toContain("1 reading on Sunday, 1 Mar 2026");
    expect(html).toContain('href="/octocat/8"');
  });

  // The list has no ceiling: three readings a day is this deployment's
  // setting, not a law, and the calendar exists so that what is kept cannot
  // run away down the page.
  it("folds the readings of a day that holds more than one, and opens closed", () => {
    const html = earlierScans(
      "octocat",
      9,
      held([
        reading(),
        reading({ id: 8, finished_at: "2026-03-04T07:30:00Z" }),
        reading({ id: 7, finished_at: "2026-03-04T03:00:00Z" }),
      ]),
    );
    expect(html).toContain('<details class="fold mt-4">');
    expect(html).not.toMatch(/<details[^>]*\sopen/);
    // One line says the day, how many it holds and which is on the screen.
    expect(html).toContain("3 readings on Wednesday, 4 Mar 2026, showing 10:02 UTC");
    expect(html).toContain("07:30 UTC");
    expect(html).toContain("03:00 UTC");
    expect(html).toContain('href="/octocat/8"');
    expect(html).toContain('href="/octocat/7"');
  });

  it("draws the readings as a year of days and marks the day on the screen", () => {
    const html = earlierScans(
      "octocat",
      9,
      held([reading(), reading({ id: 8 }), reading({ id: 7, finished_at: "2026-01-02T09:00:00Z" })]),
    );
    expect(html).toContain('aria-current="page"');
    // Two readings on one day: a step darker than the day that holds one.
    expect(html).toContain('aria-label="2 readings on Wednesday, 4 Mar 2026, the day on the screen"');
    expect(html).toMatch(/cal-here" data-l="3"/);
    expect(html).toContain('aria-label="1 reading on Friday, 2 Jan 2026"');
    expect(html).toMatch(/data-l="2"/);
  });

  it("draws a whole year, so two readings a week apart are not the same picture as two a year apart", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8, finished_at: "2026-03-02T09:00:00Z" })]));
    expect((html.match(/<svg/g) ?? []).length).toBe(1);
    for (const month of ["Jan", "Mar", "Jun", "Sep", "Dec"]) expect(html).toContain(`>${month}<`);
    expect(html).toContain("2 readings kept in 2026, one square per day");
  });

  it("draws a grid for every year the readings fall in, behind one picker", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8, finished_at: "2025-12-30T09:00:00Z" })]));
    expect((html.match(/<svg/g) ?? []).length).toBe(2);
    expect(html).toContain("<select class=\"cal-pick\" data-cal-years>");
    expect(html).toContain('<option value="2026" selected>2026</option>');
    expect(html).toContain('<option value="2025">2025</option>');
    expect(html).toContain('aria-label="1 reading on Tuesday, 30 Dec 2025"');
    // A year is written as a year and never as 2,026.
    expect(html).not.toContain("2,026");
  });

  // The calendar is an index of the page it is on, so it opens on the year
  // of the reading being read and not on the newest one kept.
  it("opens on the year of the reading on the screen", () => {
    const html = earlierScans("octocat", 8, held([reading(), reading({ id: 8, finished_at: "2025-12-30T09:00:00Z" })]));
    expect(html).toContain('<option value="2025" selected>2025</option>');
    expect(html).toContain('<div class="cal-panel" data-cal-panel="2025">');
    expect(html).toContain('<div class="cal-panel" data-cal-panel="2026" hidden>');
  });

  it("has nothing to pick between when every reading is of one year", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8 })]));
    expect(html).not.toContain("data-cal-years");
    expect((html.match(/<svg/g) ?? []).length).toBe(1);
  });

  it("names a day by how many readings it holds, so the calendar can be read without colour", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8, finished_at: "2026-02-10T09:00:00Z" })]));
    expect(html).toContain('title="1 reading on Tuesday, 10 Feb 2026"');
  });

  // One reading is not a history, and a list of one is noise on the page.
  it("is nothing at all for a single reading", () => {
    expect(earlierScans("octocat", 9, held([reading()]))).toBe("");
    expect(earlierScans("octocat", 9, held([]))).toBe("");
  });

  // Until an account is near its cap the number is a limit nobody is close
  // to, and counting down from three on every visit makes a rule sound like
  // a warning.
  it("says nothing about the cap until the cap is near", () => {
    expect(earlierScans("octocat", 9, held([reading()], { used: 1 }))).toBe("");
    const two = earlierScans("octocat", 9, held([reading(), reading({ id: 8 })], { used: 1 }));
    expect(two).not.toMatch(/may be taken today/);
  });

  it("says when another reading is possible once there are none left", () => {
    const html = earlierScans(
      "octocat",
      9,
      held([reading(), reading({ id: 8 })], { used: 3, next_at: "2026-03-05T09:00:00Z" }),
    );
    expect(html).toMatch(/3 readings a day/);
    expect(html).toContain("05 Mar 2026, 09:00 UTC");
  });

  it("says how many are left when one is", () => {
    const html = earlierScans("octocat", 9, held([reading(), reading({ id: 8 })], { used: 2 }));
    expect(html).toMatch(/1 more reading of this account may be taken today/);
  });

  // A login that could not be an address must not become one, and a display
  // name an account chose is text.
  it("builds no link from a login that cannot be one", () => {
    const html = earlierScans(HOSTILE, 9, held([reading(), reading({ id: 8 })]));
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script>");
    expect(html).not.toContain("href=\"/" + HOSTILE);
  });

  it("drops a row whose id could not be one", () => {
    const html = earlierScans(
      "octocat",
      9,
      held([reading(), reading({ id: 0 }), reading({ id: -1 }), reading({ id: 8 })]),
    );
    expect(html).toContain('href="/octocat/8"');
    expect(html).not.toContain('href="/octocat/0"');
    expect(html).not.toContain('href="/octocat/-1"');
  });
});
