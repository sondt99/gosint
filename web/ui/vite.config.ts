import { defineConfig } from "vite";
import type { Plugin } from "vite";
import tailwindcss from "@tailwindcss/vite";

/**
 * Preloads the two font files every first screen needs: the weight the
 * page is written in and the weight its titles are set in.
 *
 * The fonts are self hosted and declared with font-display: swap, so without
 * this the page paints once in a fallback face and then again when the font
 * arrives. On a fast local server that is invisible; on a real deployment it
 * was plainly visible in a screenshot. The file names carry a content hash,
 * so they are read from the bundle instead of being written down here.
 */
function preloadFonts(): Plugin {
  return {
    name: "preload-fonts",
    transformIndexHtml: {
      order: "post",
      handler(_html, ctx) {
        return Object.keys(ctx.bundle ?? {})
          .filter((file) => /jetbrains-mono-latin-(400|700)-normal-[^/]+\.woff2$/.test(file))
          .sort()
          .map((file) => ({
            tag: "link",
            injectTo: "head" as const,
            attrs: { rel: "preload", as: "font", type: "font/woff2", href: `/${file}`, crossorigin: "" },
          }));
      },
    },
  };
}

// The build output is committed and embedded into the Go binary, so `go build`
// and `go install` keep working with no Node toolchain present. Node is a
// development dependency only.
export default defineConfig({
  plugins: [tailwindcss(), preloadFonts()],
  build: {
    outDir: "../assets",
    emptyOutDir: true,
    assetsDir: "static",
    target: "es2022",
    cssMinify: true,
    // Never inline an asset into the stylesheet. Two of the mono face's
    // smaller subsets fall under the default 4 kB and came back as base64
    // inside the one file that blocks the first paint, which is 18 kB of
    // legacy woff that almost nobody's browser will ever use: the woff2 is
    // what gets taken, and the subsets are Greek and Cyrillic.
    assetsInlineLimit: 0,
  },
  server: {
    proxy: {
      "/api": "http://127.0.0.1:7788",
    },
  },
});
