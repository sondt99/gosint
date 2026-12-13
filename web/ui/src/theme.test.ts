// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from "vitest";

import {
  applyTheme,
  nextTheme,
  readTheme,
  themeButton,
  themeFace,
  themeName,
  themeSays,
  writeTheme,
} from "./theme";

/**
 * The switch between the two palettes.
 *
 * Both have been in the stylesheet from the start; what is tested here is the
 * only thing that reaches them, so a fault in it leaves a reader with no way
 * to the other one.
 */

beforeEach(() => {
  localStorage.clear();
  document.documentElement.removeAttribute("data-theme");
  document.head.innerHTML = "";
});

describe("the choice this browser holds", () => {
  it("is nothing until the reader makes one", () => {
    expect(readTheme()).toBe(null);
  });

  it("comes back as it was written", () => {
    writeTheme("dark");
    expect(readTheme()).toBe("dark");
    writeTheme("light");
    expect(readTheme()).toBe("light");
  });

  // Going back to following the machine has to REMOVE the key, not write a
  // third word into it: an older build of this page, or another tab, reads
  // the same key and knows only two words.
  it("is forgotten, and not written as a word, when the reader goes back to the system", () => {
    writeTheme("dark");
    writeTheme(null);
    expect(localStorage.getItem("gosint.theme")).toBe(null);
    expect(readTheme()).toBe(null);
  });

  // The value is a string from storage that another tab, an older version of
  // this page, or the reader with a console open could have put there.
  it("treats anything that is not one of the two as no choice at all", () => {
    for (const junk of ["", "DARK", "system", "true", "1", "<script>", "null"]) {
      localStorage.setItem("gosint.theme", junk);
      expect(readTheme()).toBe(null);
    }
  });
});

// A browser with site data blocked throws on both halves of storage. The
// switch read its own state back out of storage on every click, so every
// click was the first one: system became light, light became light, and dark
// could not be reached at all.
describe("when the browser will not keep anything", () => {
  it("still goes all the way round", () => {
    const real = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
    const refuse = () => {
      throw new Error("site data is blocked");
    };
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      value: { getItem: refuse, setItem: refuse, removeItem: refuse },
    });
    try {
      const seen: (string | null)[] = [];
      for (let i = 0; i < 4; i++) {
        const next = nextTheme(readTheme());
        writeTheme(next);
        seen.push(next);
      }
      expect(seen).toEqual(["light", "dark", null, "light"]);
    } finally {
      if (real) Object.defineProperty(globalThis, "localStorage", real);
      else Reflect.deleteProperty(globalThis, "localStorage");
      // The page that could not keep it must not go on claiming it once a
      // later page can: write through working storage and read it back.
      writeTheme(null);
    }
  });
});

describe("the switch", () => {
  it("goes system, light, dark, and back to system", () => {
    expect(nextTheme(null)).toBe("light");
    expect(nextTheme("light")).toBe("dark");
    expect(nextTheme("dark")).toBe(null);
  });

  it("comes back to where it started in three clicks and no fewer", () => {
    let theme = readTheme();
    const seen = [theme];
    for (let i = 0; i < 3; i++) {
      theme = nextTheme(theme);
      seen.push(theme);
    }
    expect(seen).toEqual([null, "light", "dark", null]);
  });
});

describe("what the button says", () => {
  // A control labelled only with the state it is about to go to is, to a
  // screen reader, a claim about the present that is wrong two thirds of the
  // time. It has to say where it is as well as where the click leads.
  it("names the state it is in and the one the click leads to", () => {
    expect(themeSays(null)).toContain("follow your system");
    expect(themeSays(null)).toContain("Switch to light");
    expect(themeSays("light")).toContain("are light");
    expect(themeSays("light")).toContain("Switch to dark");
    expect(themeSays("dark")).toContain("are dark");
    expect(themeSays("dark")).toContain("Switch to following your system");
  });

  it("has a name for every state and never the same one twice", () => {
    const names = [themeName(null), themeName("light"), themeName("dark")];
    expect(names).toEqual(["System", "Light", "Dark"]);
    expect(new Set(names).size).toBe(3);
  });

  // The word is hidden at phone width, so the icon alone is what is on
  // screen there. A button with nothing but an icon in it has no name unless
  // it is given one.
  it("keeps a name on a phone, where only the icon is shown", () => {
    for (const theme of [null, "light", "dark"] as const) {
      const html = themeButton(theme);
      expect(html).toMatch(/aria-label="[^"]+"/);
      expect(html).toContain(`<span class="hidden sm:inline">`);
      expect(html).toContain("aria-hidden=\"true\"");
    }
  });

  it("draws a different mark for each state", () => {
    const marks = [themeFace(null), themeFace("light"), themeFace("dark")];
    expect(new Set(marks).size).toBe(3);
  });
});

describe("painting the document", () => {
  it("puts the attribute on for a chosen theme and takes it off for the system", () => {
    applyTheme(document, "dark");
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    applyTheme(document, "light");
    expect(document.documentElement.getAttribute("data-theme")).toBe("light");
    applyTheme(document, null);
    expect(document.documentElement.hasAttribute("data-theme")).toBe(false);
  });

  // theme-color is what the browser paints ITS OWN bar with, above the page,
  // and both tags are written as media queries so they follow the machine on
  // their own. A forced theme has to take that decision off them, or a page
  // forced light on a dark phone keeps a dark strip along the top of itself.
  it("takes the machine's answer off the browser's own bar when a theme is forced", () => {
    document.head.innerHTML =
      `<meta name="theme-color" data-theme="light" content="#e9ebee" media="(prefers-color-scheme: light)">` +
      `<meta name="theme-color" data-theme="dark" content="#15171c" media="(prefers-color-scheme: dark)">`;
    const tag = (want: string) =>
      document.querySelector<HTMLMetaElement>(`meta[name="theme-color"][data-theme="${want}"]`);

    applyTheme(document, "light");
    expect(tag("light")?.media).toBe("all");
    expect(tag("dark")?.media).toBe("not all");

    applyTheme(document, "dark");
    expect(tag("dark")?.media).toBe("all");
    expect(tag("light")?.media).toBe("not all");

    // And back: following the machine means the tags decide again.
    applyTheme(document, null);
    expect(tag("light")?.media).toBe("(prefers-color-scheme: light)");
    expect(tag("dark")?.media).toBe("(prefers-color-scheme: dark)");
  });

  it("is no worse than a page with no such tags at all", () => {
    expect(() => applyTheme(document, "dark")).not.toThrow();
  });
});
