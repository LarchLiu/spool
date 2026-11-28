// Match the normalized address limit in the Desktop and Android hosts.
const webPanelURLMaxBytes = 8192;

// Only explicit user actions navigate the Web panel. Never treat input as
// app-relative URLs or executable browser schemes.
export function webPanelURL(value: string): string | null {
  const input = value.trim();
  if (!input || /[\u0000-\u0020\u007f\\]/.test(input)) return null;
  if (input.startsWith("/") && !/^\/\/[^/]/.test(input)) return null;
  if (/^https?:\/\/\//i.test(input)) return null;
  const hostPort =
    /^(?:localhost|[^:/?#]+\.[^:/?#]+|\[[a-f\d:]+\]):\d+(?:[/?#]|$)/i;
  if (
    /^[a-z][a-z\d+.-]*:/i.test(input) &&
    !/^https?:\/\//i.test(input) &&
    !hostPort.test(input)
  )
    return null;
  try {
    const explicit = /^https?:\/\//i.test(input);
    const url = new URL(
      explicit ? input : `https://${input.replace(/^\/\//, "")}`,
    );
    if (
      !url.hostname ||
      url.username ||
      url.password ||
      (url.protocol !== "https:" && url.protocol !== "http:")
    )
      return null;
    if (
      !explicit &&
      /^(?:localhost|127(?:\.\d+){3}|\[::1\])$/i.test(url.hostname)
    )
      url.protocol = "http:";
    const address = url.href;
    // Check the serialization, where non-ASCII path characters can expand
    // into several percent escapes. Reject malformed escapes and control bytes.
    if (
      /%(?:[01][0-9a-f]|7f|(?![0-9a-f]{2}))/i.test(address) ||
      new TextEncoder().encode(address).length > webPanelURLMaxBytes
    )
      return null;
    return address;
  } catch {
    return null;
  }
}

// Message links must already be web URLs; relative paths belong to file preview.
export function webLinkURL(value: string): string | null {
  return /^(?:https?:)?\/\//i.test(value) ? webPanelURL(value) : null;
}
