import "#tailwind.css";
import { UserMessageBubble } from "@camber/components/assistant-ui";
import { cleanup, render } from "@testing-library/svelte";
import { page } from "@vitest/browser/context";
import { createRawSnippet } from "svelte";
import { afterEach, expect, it } from "vitest";
import { paintViewport, snapshotViewport } from "../src/acp/owned/viewportPreview";

afterEach(cleanup);

it.each(["default", "steer"] as const)(
  "paints the %s bubble from an earlier build like the live transcript",
  async (variant) => {
    const host = document.createElement("div");
    host.style.cssText =
      "position:relative;width:320px;height:80px;background:white;--psx-bubble-background:blue;--psx-bubble-foreground:white;--psx-focus:blue;--psx-editor-background:white";
    document.body.append(host);
    try {
      const row = document.createElement("div");
      row.className = "virtual-list__row";
      host.append(row);
      render(UserMessageBubble, {
        target: row,
        props: {
          variant,
          children: createRawSnippet(() => ({ render: () => "<span>continue</span>" })),
        },
      });
      const capture = () => page.screenshot({ element: host, save: false });
      const live = await capture();
      const view = snapshotViewport(host, true)!;
      // A persisted row was compiled at a different checkout path. Generated
      // Svelte scope classes in its serialized HTML belong to that build.
      const rows = view.rows.map((r) => ({
        ...r,
        html: r.html.replace(/\bsvelte-[\w-]+/g, "svelte-previous"),
      }));
      const layer = document.createElement("div");
      layer.dataset.viewportPreview = "";
      layer.inert = true;
      host.replaceChildren(layer);
      paintViewport(layer, { ...view, rows });
      expect((await capture()) === live).toBe(true);
    } finally {
      host.remove();
    }
  },
);
