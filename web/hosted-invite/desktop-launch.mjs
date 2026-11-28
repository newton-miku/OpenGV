// Opening the local window is independent of the invitation and the device form.
// In particular, never build this URL from location, form fields or configuration.
export function bindDesktopLaunch({ win, doc }) {
  const button = doc.getElementById("open-desktop"), help = doc.getElementById("desktop-launch-help");
  if (!button || !help || !win.isSecureContext || win.top !== win.self) return;
  button.addEventListener("click", e => {
    if (!e.isTrusted || button.disabled) return;
    // Browsers cannot reliably report an installed handler or a cancelled prompt.
    // Show the recovery steps in both cases, before asking the OS to open the app.
    help.hidden = false;
    // The viewer holds a one-use invitation only in memory after the URL scrub.
    // A browser that shows an unknown-protocol error page must not replace that tab.
    try { win.open("opengv://open", "_blank", "noopener,noreferrer"); } catch { /* guidance stays visible */ }
  });
  button.disabled = false;
}
