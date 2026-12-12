import { describe, expect, it } from "vitest";
import { claimDone, claimOffer, claimSteps, contactLine } from "./claim";
import type { ClaimIssued, ClaimProved } from "./claim";

/** The rendered words, with the template's line breaks collapsed. */
const words = (html: string): string => html.replace(/\s+/g, " ");

const issued = (over: Partial<ClaimIssued> = {}): ClaimIssued => ({
  mode: "claim",
  login: "octocat",
  proof: "gosint-ABCDEF0123456789",
  expires_at: "2026-12-12T17:00:00Z",
  steps: ["Publish this string on the GitHub account octocat.", "Then come back and press the button."],
  contact: "write to the operator",
  ...over,
});

const proved = (over: Partial<ClaimProved> = {}): ClaimProved => ({
  mode: "claim",
  login: "octocat",
  published: true,
  proved_by: "https://gist.github.com/octocat/abc123",
  contact: "write to the operator",
  removal: "To take this page down, prove control again and ask for it to be removed.",
  ...over,
});

describe("the offer to claim a page", () => {
  // The route is off on most deployments, and a page that offered something
  // the server refuses would be worse than saying nothing.
  it("says nothing at all when the deployment does not take claims", () => {
    expect(claimOffer("octocat", false)).toBe("");
  });

  it("says nothing for a name that cannot be a login", () => {
    for (const bad of ["", "   ", "not a login", "-x", "a--b", "x/y", "a".repeat(40)]) {
      expect(claimOffer(bad, true)).toBe("");
    }
  });

  it("offers it, and says there is nothing to sign in to", () => {
    const html = claimOffer("octocat", true);
    expect(html).toContain("octocat");
    expect(html).toContain("claim-start");
    expect(words(html)).toMatch(/no passwords|nothing to sign in/i);
    // The scan behind the page is the server's, which is the whole reason
    // this route is safe to open.
    expect(words(html)).toMatch(/run by this server/i);
  });

  it("never renders a login as markup", () => {
    // A login that reaches here is already checked, so this is the backstop.
    expect(claimOffer("octocat", true)).not.toContain("<script");
    const html = claimOffer("octocat", true);
    expect(html.includes("<img")).toBe(false);
  });
});

describe("the string and its steps", () => {
  it("shows the string and the server's own words for what to do", () => {
    const html = claimSteps(issued());
    expect(html).toContain("gosint-ABCDEF0123456789");
    expect(html).toContain("Publish this string on the GitHub account octocat.");
    expect(html).toContain("claim-verify");
    expect(html).toContain("claim-cancel");
  });

  it("says when the string stops being accepted", () => {
    expect(words(claimSteps(issued()))).toMatch(/stops being accepted/i);
    // With no expiry stated, nothing is claimed about one.
    expect(words(claimSteps(issued({ expires_at: "" })))).not.toMatch(/stops being accepted/i);
  });

  // The server does not hand the same string out twice, so a second ask
  // returns no string at all and the page must not show an empty box.
  it("explains a claim that is already open instead of showing nothing", () => {
    const html = claimSteps(issued({ proof: "", live: true }));
    expect(words(html)).toMatch(/already open/i);
    expect(words(html)).toMatch(/does not give the same one out twice/i);
    expect(html).not.toContain("data-proof");
  });

  it("renders nothing the server sent as markup", () => {
    const html = claimSteps(
      issued({
        proof: `<img src=x onerror="alert(1)">`,
        login: `<script>alert(1)</script>`,
        steps: [`<b>not bold</b>`, `javascript:alert(1)`],
      }),
    );
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script");
    expect(html).not.toContain("<b>");
    expect(html).toContain("&lt;");
  });

  it("drops a step that is not a sentence", () => {
    const html = claimSteps(issued({ steps: ["", "   ", "a real step"] }));
    expect(html.match(/<li>/g) ?? []).toHaveLength(1);
    expect(html).toContain("a real step");
  });
});

describe("what it says once a proof was read", () => {
  it("names the gist the string was read from, not merely that one was", () => {
    const html = claimDone(proved());
    expect(html).toContain("https://gist.github.com/octocat/abc123");
    expect(html).toContain("octocat");
  });

  it("says the page is a photograph and not a subscription", () => {
    expect(words(claimDone(proved()))).toMatch(/as it stood just now/i);
  });

  it("carries the way to take it down, and who to write to", () => {
    const html = claimDone(proved());
    expect(words(html)).toMatch(/take this page down/i);
    expect(html).toContain("write to the operator");
  });

  it("leaves out what the server did not say", () => {
    const html = claimDone(proved({ proved_by: "", contact: "", removal: "" }));
    expect(words(html)).not.toMatch(/was read from/i);
    expect(html).not.toContain("undefined");
    expect(html).not.toContain("null");
  });

  it("renders nothing the server sent as markup", () => {
    const html = claimDone(
      proved({ proved_by: `<img src=x>`, removal: `<script>alert(1)</script>`, contact: `<b>x</b>` }),
    );
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script");
    expect(html).not.toContain("<b>");
  });
});

describe("the contact line", () => {
  it("is nothing when the deployment named nowhere to write", () => {
    expect(contactLine("")).toBe("");
    expect(contactLine("   ")).toBe("");
  });

  it("is the words the deployment chose, escaped", () => {
    expect(contactLine("write to <someone>")).toContain("&lt;someone&gt;");
    expect(contactLine("write to <someone>")).not.toContain("<someone>");
  });
});
