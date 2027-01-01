import DOMPurify from "dompurify";
import { encode } from "html-entities";
import { localFileLinkTarget } from "./filePaths.js";

export function encodeMarkdownHtmlEntries(markdown: string) {
  const parts = markdown.split(
    /(```[\s\S]*?```|`[^`]*`|\$\$[\s\S]*?\$\$|\\\[[\s\S]*?\\\]|\\\([\s\S]*?\\\)|\$[^$\n]*?\$)/g,
  );

  return parts
    .map((part, index) => {
      if (index % 2 === 0) {
        // Keep ">" so quotes still parse. Escaping "<" is enough to show tags as text.
        return encode(part, { mode: "nonAsciiPrintable", level: "html5" })
          .replace(/&gt;/g, ">")
          .replace(/&amp;/g, "&");
      }
      return part;
    })
    .join("");
}

// Use a private sanitizer so other HTML consumers keep their own link policy.
function createFileLinkSanitizer() {
  const sanitizer = DOMPurify(window);
  sanitizer.addHook("beforeSanitizeAttributes", (node) => {
    if (!(node instanceof HTMLAnchorElement)) return;
    // Only a validated href may opt into direct desktop navigation.
    node.removeAttribute("data-local-file-link");
    const href = node.getAttribute("href");
    if (!href) return;
    node.removeAttribute("data-file-link-target");
    node.removeAttribute("data-file-link-literal");
    const target = localFileLinkTarget(href);
    if (!target) return;
    node.removeAttribute("href");
    node.setAttribute("data-local-file-link", "");
    node.dataset["fileLinkTarget"] = encodeURIComponent(target);
  });
  return sanitizer;
}

let fileLinkSanitizer: ReturnType<typeof createFileLinkSanitizer> | undefined;

export function sanitizeMarkdownHtml(html: string, linkFiles = false): string {
  const sanitizer = linkFiles ? (fileLinkSanitizer ??= createFileLinkSanitizer()) : DOMPurify;
  return sanitizer.sanitize(html, {
    FORBID_TAGS: [
      "script",
      "noscript",
      "form",
      "input",
      "textarea",
      "select",
      "option",
      "button",
      "datalist",
      "output",
      "fieldset",
      "object",
      "embed",
      "applet",
      "iframe",
      "frame",
      "frameset",
      "base",
      "meta",
      "link",
      "style",
      "template",
      "slot",
      "canvas",
      "audio",
      "video",
      "track",
      "source",
    ],
    FORBID_ATTR: [
      "onload",
      "onerror",
      "onclick",
      "ondblclick",
      "onmousedown",
      "onmouseup",
      "onmouseover",
      "onmousemove",
      "onmouseout",
      "onmouseenter",
      "onmouseleave",
      "onkeydown",
      "onkeypress",
      "onkeyup",
      "onfocus",
      "onblur",
      "onchange",
      "onsubmit",
      "onreset",
      "onselect",
      "onabort",
      "oncanplay",
      "oncanplaythrough",
      "ondurationchange",
      "onemptied",
      "onended",
      "onloadeddata",
      "onloadedmetadata",
      "onloadstart",
      "onpause",
      "onplay",
      "onplaying",
      "onprogress",
      "onratechange",
      "onseeked",
      "onseeking",
      "onstalled",
      "onsuspend",
      "ontimeupdate",
      "onvolumechange",
      "onwaiting",
      "ontouchstart",
      "ontouchend",
      "ontouchmove",
      "ontouchcancel",
      "onwheel",
      "onscroll",
      "oncopy",
      "oncut",
      "onpaste",
      "oninput",
      "oninvalid",
      "onsearch",
      "ondrag",
      "ondragend",
      "ondragenter",
      "ondragleave",
      "ondragover",
      "ondragstart",
      "ondrop",
      "onanimationend",
      "onanimationiteration",
      "onanimationstart",
      "ontransitionend",
      "action",
      "method",
      "formaction",
      "formmethod",
      "formtarget",
      "autofocus",
      "autocomplete",
      "srcdoc",
      "sandbox",
      "csp",
      "integrity",
      "crossorigin",
    ],
    KEEP_CONTENT: true,
    ALLOWED_URI_REGEXP: /^(?:https?|mailto|data):\/?\/?/i,
    ALLOW_DATA_ATTR: true,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    SAFE_FOR_TEMPLATES: false,
  });
}
