# UI AGENTS.md

Use existing Svelte and TypeScript patterns. Tests live beside source files.
Prefer focused package commands over whole-workspace checks while iterating.

## Map

| Area | Where |
| --- | --- |
| Shared assistant shell | `ui/packages/assistant/` |
| Shared ACP UI/state | `ui/packages/features/src/acp/` |
| Shared components | `ui/packages/components/` |
| Host/webview RPC | `ui/packages/rpc/` |
| Helper API bindings | `ui/packages/helperapi/` |
| Split-pane tabs (desktop) | `ui/packages/splits/` |
| Desktop host | `ui/apps/desktop-assistant/` |
| Mobile remote host | `ui/apps/mobile-remote/` |
| Remote WebSocket client | `ui/packages/remote-client/` |
| UI automation | `ui/packages/camberqa/` |

## Conventions

- Do not edit generated files in `src/gen` directly; regenerate them.
- Do not assert on CSS properties in tests. Prefer behavior, accessibility state,
  or semantic DOM state over exact declarations and inline-style values.
- For ACP views and event projection, start in `ui/packages/features/src/acp`.
  The helper owns provider connections and the conversation log. See
  [Helper-owned conversations](../docs/thick-helper/README.md).
- For shared chat shell behavior, start in `ui/packages/assistant`.
- For host-specific behavior, use the relevant app under `ui/apps`.
- Use the cursor macOS would show natively. Buttons, rows, disclosures,
  toggles, switches, labels and menu items keep the arrow: never add
  `cursor-pointer` or `cursor: pointer` to them. The pointing hand is only for
  hyperlinks that open a URL, which `<a href>` gets without any styling. The base
  reset in `config/tailwind/src/reset.css` still gives buttons a pointer, so set
  `cursor-default` on new controls until that rule is removed.
- Keep app README files focused on running, building, packaging, and host quirks.
- Verify UI changes in the running app with camberqa and take before/after
  screenshots; see `../docs/coding-with-agents.md`.

## Common Checks

- `pnpm -F <package> test:unit`
- `pnpm -F <package> check:types`
- `pnpm -F <package> check:lint`
