/** Detects the color scheme published by the app's webview hosts. */
export function detectColorScheme(): "light" | "dark" {
  const root = document.documentElement;
  const body = document.body;
  if (root.classList.contains("vscode-light") || body?.classList.contains("vscode-light")) {
    return "light";
  }
  if (
    root.classList.contains("vscode-dark") ||
    root.classList.contains("dark") ||
    body?.classList.contains("vscode-dark") ||
    body?.classList.contains("dark")
  ) {
    return "dark";
  }

  const colorScheme = getComputedStyle(root).colorScheme;
  if (colorScheme.includes("dark")) return "dark";
  if (colorScheme.includes("light")) return "light";
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}
