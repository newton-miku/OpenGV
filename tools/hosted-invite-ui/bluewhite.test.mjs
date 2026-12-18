import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
const read = path => readFile(new URL("../../" + path, import.meta.url), "utf8");
const [native, icons, html, css] = await Promise.all([
  "internal/desktopui/app.go", "internal/desktopui/icons.go", "web/hosted-invite/index.html", "web/hosted-invite/style.css",
].map(read));
// Match native palette declarations independently of the Go package alias.
const rgbDeclaration = /^\s*(col\w+)\s*=\s*\w+\.RGB\(\s*0x([\da-f]{2}),\s*0x([\da-f]{2}),\s*0x([\da-f]{2})\s*\)/gim;
const palette = Object.fromEntries([...native.matchAll(rgbDeclaration)].map(m =>
  [m[1], "#" + m.slice(2, 5).join("").toLowerCase()]));
function colour(token) {
  const val = css.match(new RegExp("--ogv-" + token + ":[ ]*(#[a-f0-9]+);", "i"))?.[1]?.toLowerCase();
  assert.ok(val, token); return val.length === 4 ? "#" + [...val.slice(1)].map(x => x+x).join("") : val;
}
function lum(value) { const rgb=value.slice(1).match(/../g).map(s=>parseInt(s,16)/255).map(c=>c<=.04045?c/12.92:((c+.055)/1.055)**2.4); return rgb[0]*.2126+rgb[1]*.7152+rgb[2]*.0722; }
function contrast(a,b) { const v=[lum(a),lum(b)].sort((x,y)=>x-y); return (v[1]+.05)/(v[0]+.05); }
test("public theme preserves actual native colour tokens and the exact OpenGV mark", () => {
  for (const [token, name] of Object.entries({bg:"colBG",side:"colSide",page:"colPage",line:"colLine",ink:"colTxt",text2:"colTxt2",text3:"colTxt3",blue:"colBlue","blue-d":"colBlueD","blue-pale":"colBluePale",field:"colField",selected:"colSel",online:"colGreen",panel:"colWhite"})) {
    assert.ok(Object.hasOwn(palette, name), "missing native RGB declaration for " + name);
    assert.equal(colour(token), palette[name], token);
  }
  const brandLine=icons.split(String.fromCharCode(10)).find(s=>s.includes("iconBrand ")&&s.includes("MustParseSVG"))||""; const brand=brandLine.slice(brandLine.indexOf("<path"),brandLine.indexOf("</svg>"));
  assert.ok(brand?.startsWith("<path")); assert.equal((brand.match(/<path/g)||[]).length,3); assert.ok(html.includes(brand));
  assert.match(css, /button [{][^}]*border-radius: 4px;/);
  assert.ok(css.includes("color-scheme: light;")); assert.doesNotMatch(css,/prefers-color-scheme:[ ]*dark|@import|url[(]/i);
});
test("small text meets AA, and the single native-blue CTA uses large bold white type", () => {
  for (const [fg,bg] of [[colour("ink"),colour("page")],[colour("text2"),colour("panel")],[colour("ink-soft"),colour("page")],[colour("ink-soft"),colour("field")],[colour("link"),colour("blue-pale")],[colour("alert"),colour("panel")],[colour("panel"),"#215eb8"]]) assert.ok(contrast(fg,bg)>=4.5, fg+" on "+bg);
  const primary=/<button[^>]+class="primary"[^>]+id="join"/.test(html); assert.ok(primary); assert.equal((html.match(/class="primary"/g)??[]).length,1);
  const v=contrast(colour("panel"),colour("blue-d")); assert.ok(v>3.80&&v<3.82);
  assert.match(css,/#join [{][^}]*font-size: 19px;[^}]*font-weight: 700;/); // ≥14pt bold qualifies as large text: target 3:1.
  assert.match(css,/button[.]primary:not[(]:disabled[)][^{]*[{][^}]*background: var[(]--ogv-blue-d[)]/); assert.ok(css.includes("prefers-contrast: more"));
});
test("invitation entry has one task and optional local help, not desktop navigation or host controls", () => {
  const at=id=>html.indexOf(`id="${id}"`); assert.ok(0<at("invite-card") && at("invite-card")<at("view-shell") && at("view-shell")<at("invite-guide"));
  assert.match(html,/id="invite-guide" hidden aria-labelledby="guide-title"/); assert.match(html,/id="header-help" aria-expanded="false" aria-controls="invite-guide"/);
  assert.equal((html.match(/<h1[ >]/g)??[]).length,1); assert.match(html,/id="workspace" data-phase="idle" data-view="invite"/);
  assert.doesNotMatch(html,/<nav[ >]|aria-current="page"|(?:id|class)="(?:rail|sidebar|app-layout|brand-bar|display-tab|native-card|guide-card)(?:-|"| )|示例电脑|伙伴的设备ID|允许他人远程协助|复制并分享/);
  assert.doesNotMatch(html,/<a[^>]+href=['"]#/i); // no anchor replaces the invitation fragment before boot
  assert.ok(css.includes("width: min(100%, var(--invite-width))")); assert.ok(css.includes('#workspace[data-view="session"] { width: 100%; }'));
});
test("compact waiting surface permits first-frame presentation, then the fluid stage takes priority", () => {
  assert.ok(css.includes('#workspace:is([data-phase="idle"],[data-phase="error"],[data-phase="closed"]) #view-shell'));
  assert.match(css,/#stage [{][^}]*height: 32px;/); assert.ok(css.split(".stage-empty {")[1]?.split("}")[0]?.includes("pointer-events: none;"));
  assert.ok(css.includes('#screen[data-ready="true"] ~ .stage-empty { display: none; }'));
  const box=css.split("#screen {")[1]?.split("}")[0]; assert.ok(box?.includes("object-fit: contain;")&&box.includes("object-position: center;"));
  assert.ok(css.includes('#workspace[data-view="session"] #stage { height: clamp('));
  assert.match(css, /#tools-shell [{][^}]*position: absolute;[^}]*pointer-events: none;/);
  assert.match(css, /#session-tools, #tools-panel [{][^}]*pointer-events: auto;/);
  assert.match(css, /#tools-panel [{][^}]*overflow: auto;/);
  assert.ok(css.includes('#workspace[data-view="session"]:fullscreen :is(#view-shell, #stage) { height: 100%;'));
  assert.ok(css.includes('#workspace[data-view="session"][data-detail="armed"] #virtual-controls { position: absolute;'));
  const at = id => html.indexOf(`id="${id}"`);
  assert.ok(at("view-shell") < at("tools-shell") && at("session-tools") < at("tools-panel") && at("tools-panel") < at("enable-input") && at("enable-input") < at("stage"));
  const handle = html.match(/<button[^>]+id="session-tools"[^>]*>/)?.[0];
  assert.match(handle, /type="button"/); assert.doesNotMatch(handle, /tabindex="-1"/);
  assert.equal((html.match(/id="disconnect"/g) ?? []).length, 1);
  assert.match(html,/id="end-prompt" role="alertdialog"/); assert.ok(css.includes("[hidden] { display: none !important; }")); assert.ok(css.includes("button:focus-visible"));
});
