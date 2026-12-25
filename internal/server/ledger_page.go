package server

import "strings"

// The few pages the server renders itself (a failed company sign-in, the
// captcha notice) in Ledger, the FSS design (web/ledger/README.md): ink on
// warm paper, the FSS mark, the page title, and for an error the block with
// Code and Time and Copy for support. Self-contained: one inline stylesheet
// and nothing from another host. The colours are the Ledger light and dark
// palettes.

const ledgerPageStyle = `<style>
:root{--bg:#fff;--panel:#f8f5f1;--line:#e9e6e2;--line-strong:#d8d5d2;--rule:#1b1916;--text:#1b1916;--weak:#62605d;--ink:#1b1916;--on-ink:#fff;--focus:#2f64d6;--danger:#b32926;--tile:#1b1b1a;color-scheme:light}
@media (prefers-color-scheme:dark){:root{--bg:#13110e;--panel:#181613;--line:#2d2b28;--line-strong:#3c3a37;--rule:#a7a4a0;--text:#ece9e5;--weak:#b3b1ad;--ink:#ece9e5;--on-ink:#111;--focus:#8db4ff;--danger:#f2897e;--tile:#2e2e2c;color-scheme:dark}}
*{box-sizing:border-box}html,body{margin:0}
body{font:14px/20px "IBM Plex Sans","IBM Plex Sans Arabic",system-ui,"Segoe UI",Tahoma,sans-serif;color:var(--text);background:var(--panel);-webkit-font-smoothing:antialiased;font-variant-numeric:tabular-nums}
header{display:flex;align-items:center;gap:10px;height:56px;padding:0 16px;border-bottom:1px solid var(--line)}
header b{font-size:16px;font-weight:600;letter-spacing:.04em}
main{display:flex;justify-content:center;padding:72px 24px}
.page{width:100%;max-width:560px}
h1{font-size:32px;line-height:40px;font-weight:600;margin:0 0 12px;letter-spacing:-.01em}
p{margin:0 0 8px;font-size:16px;line-height:24px}
.weak{color:var(--weak)}
dl{display:grid;grid-template-columns:auto 1fr auto;gap:8px 24px;align-items:center;border-block:1px solid var(--rule);padding:12px 0;margin:28px 0 0;font-size:13px}
dt{color:var(--weak)}dd{margin:0;font-family:"IBM Plex Mono",ui-monospace,Consolas,monospace;font-size:12.5px;direction:ltr;unicode-bidi:isolate}
button{grid-row:1/span 2;grid-column:3;align-self:start;font:inherit;font-weight:500;height:30px;padding:0 10px;border:1px solid var(--line-strong);border-radius:4px;background:var(--bg);color:var(--text);cursor:pointer}
button:focus-visible{outline:2px solid var(--focus);outline-offset:2px}
.tile{fill:var(--tile)}
</style>`

const ledgerPageMark = `<svg width="28" height="28" viewBox="0 0 36 36" aria-hidden="true"><rect class="tile" x=".5" y=".5" width="35" height="35" rx="7"/><path d="M10.5 7h8.75L25.5 13.25V29h-15z" fill="#fff"/><path d="M19.25 7v6.25h6.25z" fill="#2F64D6"/></svg>`

func ledgerPage(title, body string) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>`)
	b.WriteString(title)
	b.WriteString(`</title>`)
	b.WriteString(ledgerPageStyle)
	b.WriteString(`</head><body><header>`)
	b.WriteString(ledgerPageMark)
	b.WriteString(`<b dir="ltr">FSS</b></header><main><div class="page">`)
	b.WriteString(body)
	b.WriteString(`</div></main></body></html>`)
	return b.String()
}

// ledgerErrorPage is an error page: the title, the message (already
// escaped), what to do next, and the Code / Time block with Copy for support.
func ledgerErrorPage(title, msg, next, code, when string) string {
	return ledgerPage(title, `<h1>`+title+`</h1><p>`+msg+`</p><p class="weak">`+next+`</p>`+
		`<dl id="ref"><dt>Code</dt><dd>`+code+`</dd><dt>Time</dt><dd>`+when+`</dd>`+
		`<button type="button" id="copy">Copy for support</button></dl>`+
		`<script>document.getElementById("copy").addEventListener("click",function(){`+
		`var t=document.title+"\n"+document.querySelector("p").textContent+"\n"+document.getElementById("ref").innerText.replace("Copy for support","").trim();`+
		`if(navigator.clipboard)navigator.clipboard.writeText(t);this.textContent="Copied"})</script>`)
}
