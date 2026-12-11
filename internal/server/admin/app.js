"use strict";
// The operator's admin panel. Plain DOM, no dependencies; every text from
// the server is inserted with textContent, never as HTML.

const $ = (id) => document.getElementById(id);
const state = { tab: "users", users: { offset: 0, q: "" }, orgs: { offset: 0, q: "" }, audit: { offset: 0, q: "" }, mail: { offset: 0, q: "", state: "" }, oplog: { offset: 0, q: "" }, open: null, setupCode: "" };
const publicPaths = ["api/login", "api/bootstrap", "api/enroll", "api/enroll/confirm"];

async function api(method, path, body) {
  const opts = { method, headers: { "X-Vaultdrive-Admin": "1" }, credentials: "same-origin" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && !publicPaths.includes(path)) {
    showSignin();
    throw new Error("Signed out");
  }
  if (!res.ok) throw new Error(data.Error || "Request failed (" + res.status + ")");
  return data;
}

function el(tag, attrs, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else e.setAttribute(k, v);
  }
  for (const c of children) if (c !== null && c !== undefined) e.append(c);
  return e;
}

const GiB = 1024 ** 3;
function size(n) {
  if (n < 1024) return n + " B";
  const units = ["KB", "MB", "GB", "TB", "PB"];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return (n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)).replace(/\.0+$/, "") + " " + units[i];
}
const date = (t) => (t ? new Date(t * 1000).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "never");

function error(msg) { $("error").textContent = msg || ""; }
async function run(fn) {
  error("");
  try { await fn(); } catch (e) { if (e.message !== "Signed out") error(e.message); }
}

// The sign-in page has four forms: sign-in, the first operator from the
// shared token, a setup code with a new password, and the authenticator app.
const forms = ["signin-form", "bootstrap-form", "setup-form", "totp-form"];
function showForm(id) {
  for (const f of forms) $(f).hidden = f !== id;
  for (const p of document.querySelectorAll("#signin .error")) p.textContent = "";
  const first = $(id).querySelector("input");
  if (first) first.focus();
}

async function showSignin() {
  $("app").hidden = true;
  $("signin").hidden = false;
  showForm("signin-form");
  const st = await api("GET", "api/state").catch(() => ({}));
  $("to-bootstrap").hidden = !st.Bootstrap;
  $("no-operators").hidden = st.Operators !== false || st.Bootstrap;
}

function formError(id, e) { $(id).textContent = e.message; }

$("signin-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  $("signin-error").textContent = "";
  try {
    await api("POST", "api/login", { Name: $("op-name").value, Password: $("op-password").value, Code: $("op-code").value });
    $("op-password").value = "";
    $("op-code").value = "";
    start();
  } catch (e) {
    $("op-code").value = "";
    formError("signin-error", e);
  }
});

$("to-setup").addEventListener("click", () => showForm("setup-form"));
$("to-bootstrap").addEventListener("click", () => showForm("bootstrap-form"));
for (const b of document.querySelectorAll("#signin .back")) b.addEventListener("click", () => showSignin());

$("bootstrap-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    const res = await api("POST", "api/bootstrap", { Token: $("bs-token").value, Name: $("bs-name").value });
    $("bs-token").value = "";
    showForm("setup-form");
    $("su-code").value = res.SetupCode;
    $("su-password").focus();
  } catch (e) { formError("bootstrap-error", e); }
});

$("setup-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  if ($("su-password").value !== $("su-password2").value) {
    $("setup-error").textContent = "The two passwords are not the same";
    return;
  }
  try {
    const res = await api("POST", "api/enroll", { SetupCode: $("su-code").value, Password: $("su-password").value });
    state.setupCode = $("su-code").value;
    $("su-password").value = $("su-password2").value = "";
    showForm("totp-form");
    $("totp-name").textContent = res.Name;
    $("totp-secret").textContent = res.Secret.replace(/(.{4})/g, "$1 ").trim();
    $("totp-uri").textContent = res.URI;
    $("op-name").value = res.Name;
  } catch (e) { formError("setup-error", e); }
});

$("totp-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await api("POST", "api/enroll/confirm", { SetupCode: state.setupCode, Code: $("totp-code").value });
    state.setupCode = "";
    $("totp-code").value = "";
    $("su-code").value = "";
    $("totp-secret").textContent = $("totp-uri").textContent = "";
    await showSignin();
    $("signin-error").textContent = "Your account is ready. Sign in with it now.";
    $("op-password").focus();
  } catch (e) { formError("totp-error", e); }
});

$("signout").addEventListener("click", async () => {
  await api("POST", "api/logout").catch(() => {});
  showSignin();
});

for (const b of document.querySelectorAll("nav button")) {
  b.addEventListener("click", () => switchTab(b.dataset.tab));
}

function switchTab(tab) {
  state.tab = tab;
  for (const b of document.querySelectorAll("nav button")) b.classList.toggle("on", b.dataset.tab === tab);
  for (const t of ["users", "orgs", "mail", "audit", "signup", "operators", "oplog"]) $("tab-" + t).hidden = t !== tab;
  error("");
  run(load);
}

async function start() {
  $("signin").hidden = true;
  $("app").hidden = false;
  await run(async () => {
    const me = await api("GET", "api/me");
    $("whoami").textContent = "Signed in as " + me.Name;
    await load();
  });
}

async function load() {
  await summary();
  if (state.tab === "users") await loadUsers();
  else if (state.tab === "orgs") await loadOrgs();
  else if (state.tab === "audit") await loadAudit();
  else if (state.tab === "mail") await loadMail();
  else if (state.tab === "operators") await loadOperators();
  else if (state.tab === "oplog") await loadOplog();
  else await loadSignup();
}

const modeNames = { open: "open", invite: "invite only", closed: "closed" };
async function summary() {
  const o = await api("GET", "api/overview");
  state.sso = !!o.SingleSignOnService;
  state.customerDomain = o.CustomerDomain || "";
  const parts = [
    o.Users + (o.Users === 1 ? " user" : " users"),
    o.Organizations + (o.Organizations === 1 ? " organization" : " organizations"),
    size(o.UsedSpace) + " stored of " + size(o.AllocatedSpace) + " allotted",
    "sign-up " + (modeNames[o.SignupMode] || o.SignupMode),
  ];
  if (o.Suspended) parts.splice(1, 0, o.Suspended + " suspended");
  if (!o.MailConfigured) parts.push("no email set up");
  if (o.Mail && o.Mail.failed) parts.push(o.Mail.failed + (o.Mail.failed === 1 ? " email failed" : " emails failed"));
  if (o.Mail && o.Mail.waiting) parts.push(o.Mail.waiting + (o.Mail.waiting === 1 ? " email waiting" : " emails waiting"));
  $("summary").textContent = parts.join(" · ");
  await licenseCard();
}

// The license status card (docs/licensing.md). Shown only when the server
// trusts a license key.
const licenseStates = { active: "active", grace: "expired, in grace period", read_only: "expired, read-only" };
function licenseLine(l, who) {
  const seats = l.Seats ? l.SeatsUsed + " of " + l.Seats + " seats" : l.SeatsUsed + " seats (no limit)";
  const storage = l.Storage ? size(l.StorageUsed) + " of " + size(l.Storage) + " allotted" : null;
  const until = l.Expires ? (l.State === "active" ? "expires " + date(l.Expires) : "read-only from " + date(l.GraceEnds)) : "never expires";
  return el("p", {}, el("b", {}, who + ": "), [l.Customer, seats, storage, until].filter(Boolean).join(" · ") + " ",
    el("span", { class: "tag" + (l.State === "active" ? "" : " bad") }, licenseStates[l.State] || l.State));
}
async function licenseCard() {
  const box = $("license");
  const lic = await api("GET", "api/license");
  box.hidden = !lic.Enabled;
  if (!lic.Enabled) return;
  const lines = [el("strong", {}, "License")];
  lines.push(lic.Server ? licenseLine(lic.Server, "Server") : el("p", {}, "No server license: accounts are not limited by a license."));
  for (const o of lic.Organizations) lines.push(licenseLine(o, o.OrganizationName || o.OrganizationID));
  const text = el("textarea", { rows: "3", placeholder: "Paste a license file" });
  const form = el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
    await api("PUT", "api/license", { License: text.value });
    await summary();
  }); } }, text, el("button", { type: "submit" }, "Install license"));
  lines.push(form);
  box.replaceChildren(...lines);
}

function debounce(fn, ms) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

$("user-search").addEventListener("input", debounce((ev) => {
  state.users = { offset: 0, q: ev.target.value.trim() };
  run(loadUsers);
}, 250));
$("org-search").addEventListener("input", debounce((ev) => {
  state.orgs = { offset: 0, q: ev.target.value.trim() };
  run(loadOrgs);
}, 250));

$("audit-search").addEventListener("input", debounce((ev) => {
  state.audit = { offset: 0, q: ev.target.value.trim() };
  run(loadAudit);
}, 250));

function when(t) {
  return t ? new Date(t * 1000).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "—";
}

// The audit log: security-relevant actions, newest first. It holds IDs and
// addresses, never names of files.
async function loadAudit() {
  const q = new URLSearchParams({ offset: state.audit.offset, q: state.audit.q });
  const res = await api("GET", "api/audit?" + q);
  const body = $("audit");
  body.replaceChildren();
  if (!res.Events.length) body.append(el("tr", {}, el("td", { colspan: 5, class: "sub" }, "No events")));
  for (const e of res.Events) {
    const org = e.TenantID === "operator" ? "server" : (e.Organization || "");
    body.append(el("tr", {},
      el("td", {}, when(e.Time)),
      el("td", {}, e.ActorID === "operator" ? "Operator" : (e.Actor || e.ActorID), org ? el("div", { class: "sub" }, org) : null),
      el("td", {}, e.Action),
      el("td", { class: "wide sub" }, e.Target.replaceAll(",", ", ")),
      el("td", { class: "wide sub" }, e.ClientIP),
    ));
  }
  pager($("audit-pager"), res, state.audit, loadAudit);
}

// The mail outbox (docs/admin.md, "Email"): what the server is sending or
// sent this week, never the text. A failed message can be sent again.
$("mail-search").addEventListener("input", debounce((ev) => {
  state.mail = { offset: 0, q: ev.target.value.trim(), state: state.mail.state };
  run(loadMail);
}, 250));
$("mail-state").addEventListener("change", (ev) => {
  state.mail = { offset: 0, q: state.mail.q, state: ev.target.value };
  run(loadMail);
});
const mailTag = { waiting: ["Waiting", ""], sent: ["Sent", ""], failed: ["Failed", " bad"] };
async function loadMail() {
  const q = new URLSearchParams({ offset: state.mail.offset, q: state.mail.q, state: state.mail.state });
  const res = await api("GET", "api/mail?" + q);
  $("mail-off").hidden = res.MailConfigured;
  const body = $("mail");
  body.replaceChildren();
  if (!res.Messages.length) body.append(el("tr", {}, el("td", { colspan: 5, class: "sub" }, "No messages")));
  for (const m of res.Messages) {
    const [label, cls] = mailTag[m.State] || [m.State, ""];
    let status = el("span", { class: "tag" + cls }, label);
    let detail = m.Attempts + (m.Attempts === 1 ? " try" : " tries");
    if (m.State === "waiting" && m.NextTry) detail += ", next " + when(m.NextTry);
    if (m.State === "sent") detail = "sent " + when(m.FinishTime);
    const actions = el("span", { class: "row" });
    if (m.CanRetry) actions.append(el("button", { onclick: (ev) => run(async () => {
      ev.target.disabled = true;
      const r = await api("POST", "api/mail/" + m.ID + "/retry");
      if (!r.Sent) error("Not sent: " + (r.LastError || "the mail provider refused it") + ". It will be tried again.");
      await load();
    }) }, m.State === "failed" ? "Send again" : "Send now"));
    if (m.State !== "sent") actions.append(el("button", { class: "danger", onclick: () => run(async () => {
      await api("DELETE", "api/mail/" + m.ID);
      await load();
    }) }, "Discard"));
    body.append(el("tr", {},
      el("td", {}, when(m.CreateTime)),
      el("td", {}, m.To),
      el("td", { class: "wide" }, m.Subject, el("div", { class: "sub" }, m.Kind.replaceAll("_", " "))),
      el("td", {}, status, el("div", { class: "sub" }, detail), m.LastError && m.State !== "sent" ? el("div", { class: "sub bad" }, m.LastError) : null),
      el("td", {}, actions),
    ));
  }
  pager($("mail-pager"), res, state.mail, loadMail);
}

function pager(box, res, st, reload) {
  box.replaceChildren();
  if (res.Total <= res.PageSize) return;
  const from = res.Offset + 1, to = Math.min(res.Offset + res.PageSize, res.Total);
  box.append(
    el("span", {}, from + "–" + to + " of " + res.Total),
    el("button", { onclick: () => { st.offset = Math.max(0, st.offset - res.PageSize); run(reload); } }, "Previous"),
    el("button", { onclick: () => { st.offset += res.PageSize; run(reload); } }, "Next"),
  );
  box.children[1].disabled = res.Offset === 0;
  box.children[2].disabled = to >= res.Total;
}

function bar(used, max) {
  const pct = max > 0 ? Math.min(100, (used / max) * 100) : 100;
  const i = el("i", { class: pct >= 95 ? "full" : "" });
  i.style.width = pct + "%";
  return el("div", { class: "bar" }, i);
}

async function loadUsers() {
  const q = new URLSearchParams({ offset: state.users.offset, q: state.users.q });
  const res = await api("GET", "api/users?" + q);
  const body = $("users");
  body.replaceChildren();
  if (!res.Users.length) body.append(el("tr", {}, el("td", { colspan: 5, class: "sub" }, "No users")));
  for (const u of res.Users) {
    const status = u.Suspended
      ? el("span", { class: "tag bad" }, "Suspended")
      : el("span", { class: "tag" }, u.Sessions ? "Signed in" : "Active");
    const row = el("tr", { class: "item" },
      el("td", {}, u.Name, el("div", { class: "sub" }, u.Email && u.Email !== u.Name ? u.Email : "")),
      el("td", {}, size(u.UsedSpace) + " of " + size(u.MaxSpace), bar(u.UsedSpace, u.MaxSpace)),
      el("td", { class: "wide" }, u.Organization || (u.OrganizationID ? "(unnamed)" : "—"), u.OrgAdmin ? el("div", { class: "sub" }, "admin") : null),
      el("td", { class: "wide" }, date(u.CreateTime)),
      el("td", {}, status),
    );
    row.addEventListener("click", () => {
      state.open = state.open === u.ID ? null : u.ID;
      run(loadUsers);
    });
    body.append(row);
    if (state.open === u.ID) body.append(userDetail(u));
  }
  pager($("users-pager"), res, state.users, loadUsers);
}

function userDetail(u) {
  const quota = el("input", { type: "number", min: "0", step: "1", value: String(Math.round(u.MaxSpace / GiB)), "aria-label": "Quota in GB" });
  const actions = el("div", { class: "actions" },
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("PUT", "api/users/" + encodeURIComponent(u.ID) + "/quota", { MaxSpace: Math.round(Number(quota.value) * GiB) });
      await load();
    }); } }, quota, el("span", { class: "sub" }, "GB"), el("button", { type: "submit" }, "Set quota")),
    u.Suspended
      ? el("button", { onclick: () => run(async () => { await api("POST", "api/users/" + encodeURIComponent(u.ID) + "/unsuspend"); await load(); }) }, "Unsuspend")
      : el("button", { onclick: () => run(async () => { await api("POST", "api/users/" + encodeURIComponent(u.ID) + "/suspend"); await load(); }) }, "Suspend"),
    deleteControl(u),
  );
  const info = el("div", { class: "sub" },
    "ID " + u.ID + " · last sign-in " + date(u.LastSignIn) + " · " + u.Sessions + (u.Sessions === 1 ? " session" : " sessions") +
    (u.Suspended ? " · suspended " + date(u.Suspended) : ""));
  const td = el("td", { colspan: 5 }, actions, info);
  info.style.marginTop = "10px";
  return el("tr", { class: "detail" }, td);
}

function deleteControl(u) {
  const box = el("span", { class: "row" });
  const ask = el("button", { class: "danger" }, "Delete…");
  ask.addEventListener("click", () => {
    const name = el("input", { placeholder: "Type " + u.Name, "aria-label": "Type the login name to confirm" });
    name.style.width = "180px";
    const go = el("button", { class: "danger", onclick: () => run(async () => {
      await api("DELETE", "api/users/" + encodeURIComponent(u.ID) + "?confirm=" + encodeURIComponent(name.value));
      state.open = null;
      await load();
    }) }, "Delete forever");
    box.replaceChildren(name, go);
    name.focus();
  });
  box.append(ask);
  return box;
}

async function loadOrgs() {
  const q = new URLSearchParams({ offset: state.orgs.offset, q: state.orgs.q });
  const res = await api("GET", "api/organizations?" + q);
  const body = $("orgs");
  body.replaceChildren();
  if (!res.Organizations.length) body.append(el("tr", {}, el("td", { colspan: 5, class: "sub" }, "No organizations")));
  for (const o of res.Organizations) {
    const row = el("tr", {},
      el("td", {}, o.Name || "(unnamed)",
        o.DeleteTime ? el("span", { class: "tag bad" }, "Deleting on " + date(o.DeleteTime))
          : o.Suspended ? el("span", { class: "tag bad" }, "Suspended") : null,
        el("div", { class: "sub" }, o.ID),
        o.DeleteError ? el("div", { class: "sub bad" }, "Not deleted: " + o.DeleteError) : null),
      el("td", {}, o.Members + " of " + o.MaxMembers, o.Invited ? el("div", { class: "sub" }, o.Invited + " invited") : null),
      el("td", {}, size(o.UsedSpace) + " of " + size(o.MaxSpace), bar(o.UsedSpace, o.MaxSpace),
        el("div", { class: "sub" }, size(o.AllocatedSpace) + " given to users")),
      el("td", { class: "wide" }, o.Owner || "—"),
      el("td", { class: "wide" }, date(o.CreateTime)),
    );
    row.addEventListener("click", () => {
      state.openOrg = state.openOrg === o.ID ? null : o.ID;
      run(loadOrgs);
    });
    row.className = "item";
    body.append(row);
    if (state.openOrg === o.ID) body.append(orgDetail(o));
  }
  pager($("orgs-pager"), res, state.orgs, loadOrgs);
}

// Create organization: the organization, its limits and its first
// administrator in one form. The one-time password is shown once.
function showOrgCreate() {
  const box = $("org-create");
  if (box.firstChild) { box.replaceChildren(); return; }
  const field = (label, attrs) => {
    const input = el("input", Object.assign({ "aria-label": label }, attrs));
    return [el("label", { class: "field" }, el("span", { class: "sub" }, label), input), input];
  };
  const [nameL, name] = field("Organization name", { required: "", maxlength: "40", placeholder: "Acme" });
  const [emailL, email] = field("First administrator's email", { type: "email", required: "", placeholder: "admin@acme.com" });
  const [adminL, admin] = field("Administrator's name (optional)", { maxlength: "100" });
  const [seatsL, seats] = field("Users (seats)", { type: "number", min: "1", step: "1", placeholder: "default" });
  const [spaceL, space] = field("Storage for the organization, GB", { type: "number", min: "1", step: "1", placeholder: "default" });
  const invite = el("input", { type: "checkbox", id: "org-invite", checked: "" });
  const [domainL, domain] = field("Email domain for our sign-in (optional)", { placeholder: "acme.com", maxlength: "253" });
  // The customer's own web address under ours: drive.<name>.<our domain>.
  const [subL, sub] = field("Web address: drive.<name>." + state.customerDomain, { placeholder: "acme", maxlength: "32", pattern: "[a-z0-9]([a-z0-9-]*[a-z0-9])?" });
  let subEdited = false;
  sub.addEventListener("input", () => { subEdited = true; });
  name.addEventListener("input", () => {
    if (!subEdited) sub.value = name.value.toLowerCase().normalize("NFKD").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32).replace(/-+$/, "");
  });
  const form = el("form", { class: "card", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
    const res = await api("POST", "api/organizations", { Name: name.value, AdminEmail: email.value, AdminName: admin.value,
      MaxMembers: Math.round(Number(seats.value || 0)), MaxSpace: Math.round(Number(space.value || 0) * GiB),
      Invite: invite.checked ? undefined : false });
    const steps = (first) => el("ol", {},
      el("li", {}, first),
      el("li", {}, "They open Settings, Multi-user support, and enable it. That makes the organization's key in their browser."),
      el("li", {}, "They add users, or you set up single sign-on for the organization below."));
    const done = el("button", { onclick: () => box.replaceChildren() }, "Done");
    if (res.Invited) {
      box.replaceChildren(el("div", { class: "card" },
        el("strong", {}, res.Name + " is created."),
        el("p", {}, "An email with a link is on its way to ", el("strong", {}, res.AdminEmail), ". The link works for 7 days; you can send a new one from the organization's row."),
        steps("They open the link and choose their own password."),
        done));
    } else {
      const pass = el("code", { class: "secret" }, res.TemporaryPassword);
      box.replaceChildren(el("div", { class: "card" },
        el("strong", {}, res.Name + " is created."),
        res.InviteUnavailable && invite.checked ? el("p", { class: "sub" }, "No invitation was emailed: " + res.InviteUnavailable + ".") : null,
        el("p", {}, "Give ", el("strong", {}, res.AdminEmail), " this one-time password. It is shown only now: ", pass),
        steps("They sign in to the web app with their email and this password, and change the password under Settings."),
        done));
    }
    const card = box.firstChild;
    // Their web address, before the realm, so the realm's sign-in addresses include it.
    if (state.customerDomain && sub.value.trim()) {
      const base = sub.value.trim().toLowerCase() + "." + state.customerDomain;
      const orgPath = "api/organizations/" + encodeURIComponent(res.ID) + "/domain";
      try {
        await api("PUT", orgPath, { Domain: base });
        const d = (await api("POST", orgPath + "/check")).Domain || {};
        card.insertBefore(el("p", {}, d.Verified
          ? el("span", {}, "Their people use ", el("code", {}, "https://drive." + base), " and sign in at ", el("code", {}, "https://account." + base), ".")
          : el("span", { class: "bad" }, "drive." + base + " does not point here yet (" + d.CheckError + "). It is checked again every few minutes.")), done);
      } catch (e) {
        card.insertBefore(el("p", { class: "bad" }, "The web address was not set: " + e.message + ". Set it from the organization's row."), done);
      }
    }
    // Our single sign-on: the customer's realm, made in the same step.
    if (state.sso && domain.value.trim()) {
      try {
        const realm = await api("POST", "api/organizations/" + encodeURIComponent(res.ID) + "/realm",
          { EmailDomain: domain.value.trim(), AdminName: admin.value });
        card.insertBefore(realmCreated(realm), done);
      } catch (e) {
        card.insertBefore(el("p", { class: "bad" }, "The organization is created, but its sign-in realm is not: " + e.message + ". Try again from the organization's row."), done);
      }
    }
    state.openOrg = res.ID;
    await load();
  }); } },
    el("strong", {}, "Create organization"),
    el("div", { class: "row" }, nameL, emailL, adminL),
    el("div", { class: "row" }, seatsL, spaceL),
    el("div", { class: "row" }, state.customerDomain ? subL : null, state.sso ? domainL : null),
    el("label", { class: "row" }, invite, el("span", {}, "Email the administrator a link to choose their own password")),
    state.sso ? el("div", { class: "sub" }, "With an email domain, the organization also gets its own realm in our single sign-on, and its people sign in there.") : null,
    el("div", { class: "sub" }, "Leave users or storage empty to use the server's default. Without the email, or when this server cannot send one, the administrator gets a one-time password, shown after you create."),
    el("div", { class: "row" }, el("button", { type: "submit" }, "Create"), el("button", { type: "button", class: "link", onclick: () => box.replaceChildren() }, "Cancel")));
  box.replaceChildren(form);
  name.focus();
}
$("org-new").addEventListener("click", showOrgCreate);

// Deleting an organization is scheduled: it is suspended for a grace
// period, then deleted (docs/admin.md, "Export and delete an organization").
function deleteOrgControl(o) {
  const path = "api/organizations/" + encodeURIComponent(o.ID);
  const want = o.Name || o.ID;
  const box = el("span", { class: "row" });
  if (o.DeleteTime) {
    box.append(
      el("button", { onclick: () => run(async () => { await api("DELETE", path + "/deletion"); await load(); }) }, "Cancel deletion"),
      el("button", { class: "danger", onclick: () => {
        const name = el("input", { placeholder: "Type " + want, "aria-label": "Type the organization's name to confirm" });
        name.style.width = "180px";
        box.replaceChildren(name, el("button", { class: "danger", onclick: () => run(async () => {
          await api("DELETE", path + "?confirm=" + encodeURIComponent(name.value));
          state.openOrg = null;
          await load();
        }) }, "Delete now, with all " + o.Members + " users"));
        name.focus();
      } }, "Delete now…"));
    return box;
  }
  const ask = el("button", { class: "danger" }, "Delete…");
  ask.addEventListener("click", () => {
    const name = el("input", { placeholder: "Type " + want, "aria-label": "Type the organization's name to confirm" });
    name.style.width = "180px";
    const days = el("input", { type: "number", min: "1", max: "90", value: "7", "aria-label": "Days before it is deleted" });
    days.style.width = "64px";
    const go = el("button", { class: "danger", onclick: () => run(async () => {
      await api("POST", path + "/deletion", { Confirm: name.value, GraceDays: Math.round(Number(days.value || 7)) });
      await load();
    }) }, "Suspend and delete with all " + o.Members + " users");
    box.replaceChildren(name, el("span", { class: "sub" }, "after"), days, el("span", { class: "sub" }, "days"), go);
    name.focus();
  });
  box.append(ask);
  return box;
}

// An organization's limits. An empty field means the server's default.
function orgDetail(o) {
  const space = el("input", { type: "number", min: "1", step: "1", placeholder: "default",
    value: o.CustomLimits.MaxSpace ? String(Math.round(o.MaxSpace / GiB)) : "", "aria-label": "Storage in GB" });
  const seats = el("input", { type: "number", min: "1", step: "1", placeholder: "default",
    value: o.CustomLimits.MaxMembers ? String(o.MaxMembers) : "", "aria-label": "Most users" });
  const actions = el("div", { class: "actions" },
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("PUT", "api/organizations/" + encodeURIComponent(o.ID) + "/limits", {
        MaxSpace: Math.round(Number(space.value || 0) * GiB), MaxMembers: Math.round(Number(seats.value || 0)) });
      await load();
    }); } },
      el("span", { class: "sub" }, "Storage"), space, el("span", { class: "sub" }, "GB"),
      el("span", { class: "sub" }, "Users"), seats,
      el("button", { type: "submit" }, "Set limits")),
    el("button", { onclick: () => {
      state.users = { offset: 0, q: o.ID };
      $("user-search").value = o.ID;
      switchTab("users");
    } }, "Show users"),
    o.DeleteTime ? null : o.Suspended
      ? el("button", { onclick: () => run(async () => { await api("POST", "api/organizations/" + encodeURIComponent(o.ID) + "/unsuspend"); await load(); }) }, "Unsuspend all users")
      : el("button", { onclick: () => run(async () => { await api("POST", "api/organizations/" + encodeURIComponent(o.ID) + "/suspend"); await load(); }) }, "Suspend"),
    o.OwnerPending
      ? el("button", { onclick: (ev) => run(async () => {
          const res = await api("POST", "api/organizations/" + encodeURIComponent(o.ID) + "/invite");
          ev.target.textContent = "A new link was emailed to " + res.AdminEmail;
          ev.target.disabled = true;
        }) }, "Send the administrator's invitation again")
      : null,
    el("a", { class: "button", href: "api/organizations/" + encodeURIComponent(o.ID) + "/export", download: "",
      title: "Everything the server keeps for this organization, still encrypted, as one .tar.gz" }, "Export data"),
    deleteOrgControl(o),
  );
  const info = el("div", { class: "sub" }, "Leave a field empty to use the server's default. Storage is what the organization's admins can share out among its users.");
  info.style.marginTop = "10px";
  const sso = el("div", {});
  sso.style.marginTop = "14px";
  run(() => ssoControl(o, sso));
  const domain = el("div", {});
  domain.style.marginTop = "14px";
  run(() => domainControl(o, domain));
  const realm = el("div", {});
  realm.style.marginTop = "14px";
  run(() => realmControl(o, realm, sso));
  const wm = el("div", {});
  wm.style.marginTop = "14px";
  run(() => watermarkControl(o, wm));
  return el("tr", { class: "detail" }, el("td", { colspan: 5 }, actions, info, realm, sso, domain, wm));
}

// Custom domain: the organization's own base domain (drive.<domain>,
// account.<domain>, ...), used once its DNS points here.
async function domainControl(o, box) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/domain";
  const res = await api("GET", path);
  const cur = res.Domain || {};
  const input = el("input", { type: "text", value: cur.Domain || "", placeholder: "acme.com", "aria-label": "Custom domain", size: "28" });
  input.style.width = "16rem";
  const check = () => run(async () => { await api("POST", path + "/check"); await load(); });
  let status = "Not set up. People sign in on this server's own address.";
  if (res.Domain) {
    status = cur.Verified
      ? "Verified · people of this organization sign in at " + cur.SignInURL + ", and only they can sign in there."
      : (cur.CheckTime ? "Not verified: " + cur.CheckError : "Not checked yet.") + " The domain is not used until the check passes.";
  }
  const target = res.Target || "this server's host";
  box.replaceChildren(
    el("div", {}, el("strong", {}, "Custom domain"), " ", el("span", { class: "sub" + (res.Domain && !cur.Verified ? " bad" : "") }, status)),
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => { await api("PUT", path, { Domain: input.value }); await load(); }); } },
      input,
      el("button", { type: "submit" }, "Save"),
      res.Domain ? el("button", { type: "button", onclick: check }, "Check DNS") : null,
      res.Domain ? el("button", { type: "button", class: "danger", onclick: () => run(async () => { await api("DELETE", path); await load(); }) }, "Remove") : null),
    el("div", { class: "sub" },
      "The organization creates CNAME records to ", el("code", {}, target), " for ",
      el("code", {}, (cur.Hosts || ["drive", "account", "docs", "docs-rts"].map((h) => h + ".<domain>")).join(", ")),
      " (or one wildcard record), then Check DNS.",
      res.Domain ? el("span", {}, " With single sign-on, also add the redirect URI ", el("code", {}, cur.SSOCallbackURL), " in the provider.") : null));
}

// Single sign-on: the organization's OpenID Connect provider (Keycloak and
// the like). The secret is never sent back; an empty field keeps it.
async function ssoControl(o, box) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/sso";
  const res = await api("GET", path);
  const cur = res.SSO || {};
  const field = (label, value, placeholder, type) => el("input", { type: type || "text", value: value || "", placeholder, "aria-label": label, size: "28" });
  const domain = field("Email domain", cur.Domain, "example.com");
  const issuer = field("Issuer URL", cur.Issuer, "https://keycloak.example.com/realms/acme");
  issuer.style.minWidth = "22rem";
  const client = field("Client ID", cur.ClientID, "client ID");
  const secret = field("Client secret", "", res.SSO ? "unchanged" : "client secret", "password");
  secret.setAttribute("autocomplete", "off");
  const save = (enabled) => run(async () => {
    await api("PUT", path, { Domain: domain.value, Issuer: issuer.value, ClientID: client.value, ClientSecret: secret.value, Enabled: enabled });
    await load();
  });
  const status = !res.SSO ? "Not set up." : (cur.Enabled ? "On" : "Off") + " for addresses on " + cur.Domain + " · " + cur.Members + " users sign in this way.";
  box.replaceChildren(
    el("div", {}, el("strong", {}, "Single sign-on"), " ", el("span", { class: "sub" }, status)),
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); save(true); } },
      domain, issuer, client, secret,
      el("button", { type: "submit" }, res.SSO && cur.Enabled ? "Save" : "Turn on"),
      res.SSO && cur.Enabled ? el("button", { type: "button", onclick: () => save(false) }, "Turn off") : null,
      res.SSO ? el("button", { type: "button", class: "danger", onclick: () => run(async () => { await api("DELETE", path); await load(); }) }, "Remove") : null),
    el("div", { class: "sub" },
      "In the provider, register a confidential client with the redirect URI ",
      el("code", {}, res.CallbackURL || "https://account.<your domain>" + res.CallbackPath),
      ". New addresses on the domain get an account the first time they sign in; accounts that already have a password keep it.",
      res.Ready ? "" : " An administrator of this organization still has to set up its key and identity in the web app before new users can join."));
}

// What the operator passes on to the customer once their realm is made.
function realmCreated(r) {
  return el("div", { class: "card" },
    el("strong", {}, "Sign-in realm " + r.Realm + " is ready."),
    el("p", {}, "Give ", el("strong", {}, r.AdminEmail), " this temporary password for the realm's console. It is shown only now: ",
      el("code", { class: "secret" }, r.TemporaryPassword)),
    el("ol", {},
      el("li", {}, "They sign in at ", el("code", {}, r.ConsoleURL), ", choose a new password", r.TwoFactor ? " and set up an authenticator app" : "", "."),
      el("li", {}, "In Users, they add their people with addresses on " + r.EmailDomain + ". Each person signs in to Drive with that address."),
      el("li", {}, "Disabling someone there signs them out of Drive within a minute.")));
}

// Our single sign-on: the organization's own realm in the server's Keycloak.
async function realmControl(o, box, ssoBox) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/realm";
  const res = await api("GET", path);
  if (!res.Available && !res.Realm) { box.replaceChildren(); return; }
  const title = el("strong", {}, "Our sign-in");
  if (!res.Realm) {
    const domain = el("input", { type: "text", placeholder: "acme.com", "aria-label": "Email domain" });
    const realm = el("input", { type: "text", placeholder: "realm name (optional)", "aria-label": "Realm name" });
    const adminEmail = el("input", { type: "email", class: "wide", placeholder: "administrator (default: the owner)", "aria-label": "Realm administrator" });
    const twoFactor = el("input", { type: "checkbox", checked: "" });
    const out = el("div", {});
    box.replaceChildren(
      el("div", {}, title, " ", el("span", { class: "sub" }, "Not set up. Give this organization its own realm in our single sign-on, in one step.")),
      el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
        const r = await api("POST", path, { EmailDomain: domain.value, Realm: realm.value, AdminEmail: adminEmail.value, TwoFactor: twoFactor.checked });
        out.replaceChildren(realmCreated(r));
        run(() => ssoControl(o, ssoBox));
        // Keep the password on screen: redraw only the status line.
        box.firstChild.replaceChildren(title, " ", el("span", { class: "sub" }, "Realm " + r.Realm + " is set up."));
        box.querySelector("form").remove();
      }); } },
        domain, realm, adminEmail,
        el("label", { class: "check" }, twoFactor, el("span", {}, "Two-factor for everyone")),
        el("button", { type: "submit" }, "Create realm")),
      out);
    return;
  }
  const r = res.Realm;
  const synced = r.SyncTime ? "synced " + when(r.SyncTime) : "not synced yet";
  const status = el("span", { class: "sub" + (r.SyncError ? " bad" : "") },
    "Realm " + r.Name + " · " + r.Members + " people signed in through it · " + r.Deactivated + " deactivated · " + synced +
    (r.SyncError ? " · last sync failed: " + r.SyncError : ""));
  const out = el("div", {});
  const resetEmail = el("input", { type: "email", class: "wide", placeholder: "admin@" + ((o.Owner || "").split("@")[1] || "acme.com"), "aria-label": "Administrator's email" });
  const confirm = el("input", { class: "wide", placeholder: "Type " + r.Name + " to delete", "aria-label": "Type the realm's name to confirm" });
  box.replaceChildren(
    el("div", {}, title, " ", status),
    el("div", { class: "row" },
      r.ConsoleURL ? el("a", { href: r.ConsoleURL, target: "_blank", rel: "noopener" }, "Open the realm's console") : null,
      el("button", { type: "button", onclick: () => run(async () => {
        const s = await api("POST", path + "/sync");
        out.replaceChildren(el("p", { class: "sub" }, "Synced: " + s.Deactivated + " deactivated, " + s.Reactivated + " reactivated. Sign-in addresses: " + s.RedirectURIs.join(", ")));
        await realmControl(o, box, ssoBox);
        box.append(out);
      }) }, "Sync now"),
      r.TwoFactor !== undefined
        ? el("button", { type: "button", onclick: () => run(async () => { await api("PUT", path, { TwoFactor: !r.TwoFactor }); await realmControl(o, box, ssoBox); }) },
          r.TwoFactor ? "Stop requiring two-factor" : "Require two-factor")
        : null),
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      const a = await api("POST", path + "/admin", { Email: resetEmail.value });
      out.replaceChildren(el("p", {}, (a.Created ? "New realm administrator " : "New temporary password for ") , el("strong", {}, a.AdminEmail), ": ",
        el("code", { class: "secret" }, a.TemporaryPassword), el("span", { class: "sub" }, " Shown only now.")));
    }); } },
      resetEmail, el("button", { type: "submit" }, "Reset or add a realm administrator")),
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("DELETE", path + "?confirm=" + encodeURIComponent(confirm.value));
      await load();
    }); } },
      confirm, el("button", { type: "submit", class: "danger" }, "Delete the realm and its sign-in")),
    out);
}

// The organization's watermark, as its administrators set it in the web app.
async function watermarkControl(o, box) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/watermark";
  const res = await api("GET", path);
  const p = res.Set ? res.Policy : Object.assign({}, res.Default, { Enabled: false });
  const check = (label, on) => { const i = el("input", { type: "checkbox" }); i.checked = !!on; return [el("label", { class: "check" }, i, el("span", {}, label)), i]; };
  const [enabledL, enabled] = check("On", p.Enabled);
  const [lockedL, locked] = check("Locked (shares cannot turn it off)", p.Locked);
  const [ownerL, owner] = check("Also for the drive's owner", p.IncludeOwner);
  const [previewL, preview] = check("Preview", p.Apply && p.Apply.Preview);
  const [downloadL, download] = check("Download", p.Apply && p.Apply.Download);
  const [printL, print] = check("Print", p.Apply && p.Apply.Print);
  const template = el("input", { type: "text", class: "wide", value: p.Template || "", maxlength: "200", "aria-label": "Watermark text" });
  const opacity = el("input", { type: "number", min: "2", max: "100", step: "1", value: String(Math.round((p.Opacity || 0.18) * 100)), "aria-label": "Opacity in percent" });
  opacity.style.width = "5rem";
  const status = !res.Set || !p.Enabled ? "Off." : "On" + (p.Locked ? ", locked" : "") + ": " + p.Template;
  box.replaceChildren(
    el("div", {}, el("strong", {}, "Watermark"), " ", el("span", { class: "sub" }, status),
      res.ShareOverrides ? el("span", { class: "sub" }, " · " + res.ShareOverrides + " shares have their own setting") : null),
    el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      const policy = Object.assign({}, p, { Enabled: enabled.checked, Locked: locked.checked, IncludeOwner: owner.checked, Template: template.value,
        Opacity: Number(opacity.value) / 100, Apply: { Preview: preview.checked, Download: download.checked, Print: print.checked } });
      await api("PUT", path, { Policy: policy });
      await watermarkControl(o, box);
    }); } },
      enabledL, template, el("span", { class: "sub" }, "Opacity %"), opacity,
      el("span", { class: "sub" }, "Applies to"), previewL, downloadL, printL, ownerL, lockedL,
      el("button", { type: "submit" }, "Save")),
    el("div", { class: "sub" }, "Placeholders: {email} {name} {date} {time} {ip} {file}. The viewer's apps draw it after decrypting; the server never sees the files."));
}

async function loadSignup() {
  const res = await api("GET", "api/signup");
  for (const r of document.querySelectorAll("input[name=mode]")) r.checked = r.value === res.Mode;
  $("verify-note").textContent = res.EmailVerification
    ? ""
    : "Email is not set up on this server, so sign-up cannot check that people own the address they type. With invite only, anyone who knows an invited address could use it.";
  const list = $("invites");
  list.replaceChildren();
  if (!res.Invites.length) list.append(el("li", { class: "sub" }, "No invitations"));
  for (const i of res.Invites) {
    list.append(el("li", {},
      el("span", {}, i.Pattern, el("span", { class: "sub" }, i.Pattern.startsWith("@") ? "  · whole domain" : "  · one account")),
      el("button", { class: "link", onclick: () => run(async () => {
        await api("DELETE", "api/signup/invites/" + encodeURIComponent(i.Pattern));
        await load();
      }) }, "Remove"),
    ));
  }
}

for (const r of document.querySelectorAll("input[name=mode]")) {
  r.addEventListener("change", () => run(async () => {
    await api("PUT", "api/signup", { Mode: r.value });
    await load();
  }));
}

$("invite-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  run(async () => {
    await api("POST", "api/signup/invites", { Pattern: $("invite").value });
    $("invite").value = "";
    await load();
  });
});

// Operators and their API tokens.
function showOnce(box, title, secret, note) {
  box.replaceChildren(el("div", { class: "card" },
    el("p", {}, title),
    el("code", { class: "secret" }, secret),
    el("p", { class: "sub" }, note),
    el("button", { class: "link", onclick: () => box.replaceChildren() }, "Done"),
  ));
}

const statusTag = {
  active: () => el("span", { class: "tag" }, "Active"),
  pending: (o) => el("span", { class: "tag" }, "Waiting for setup", o.SetupExpires ? el("span", {}, " until " + when(o.SetupExpires)) : null),
  disabled: () => el("span", { class: "tag bad" }, "Disabled"),
};

async function loadOperators() {
  const me = await api("GET", "api/me");
  const res = await api("GET", "api/operators");
  const body = $("operators");
  body.replaceChildren();
  for (const o of res.Operators) {
    const acts = el("td", { class: "actions" });
    if (o.ID !== me.ID) {
      const act = (label, path, confirmText, cls) => el("button", { class: cls || "link", onclick: () => run(async () => {
        if (confirmText && !confirm(confirmText)) return;
        const r = await api("POST", "api/operators/" + encodeURIComponent(o.ID) + "/" + path);
        if (r.SetupCode) showOnce($("operator-code"), "New setup code for " + o.Name + ":", r.SetupCode,
          "It works once, until " + when(r.Expires) + ". Their old password, app, sessions and tokens no longer work.");
        await loadOperators();
      }) }, label);
      if (o.Status === "disabled") acts.append(act("Enable", "enable"));
      else acts.append(act("Disable", "disable", "Disable " + o.Name + "? They are signed out and their tokens stop working.", "link danger"));
      acts.append(act("Reset password and app", "reset", "Reset " + o.Name + "? Their password and authenticator app stop working, and they get a new setup code."));
    } else {
      acts.append(el("span", { class: "sub" }, "you"));
    }
    body.append(el("tr", {},
      el("td", {}, o.Name, o.CreatedBy ? el("div", { class: "sub" }, "added by " + o.CreatedBy) : null),
      el("td", {}, (statusTag[o.Status] || statusTag.disabled)(o)),
      el("td", { class: "wide" }, date(o.Created)),
      el("td", { class: "wide" }, o.LastSignIn ? when(o.LastSignIn) : "never"),
      acts,
    ));
  }
  const tokens = await api("GET", "api/tokens");
  const tb = $("tokens");
  tb.replaceChildren();
  if (!tokens.Tokens.length) tb.append(el("tr", {}, el("td", { colspan: 5, class: "sub" }, "No tokens")));
  for (const t of tokens.Tokens) {
    tb.append(el("tr", {},
      el("td", {}, t.Label || "(no label)", el("div", { class: "sub" }, t.ID)),
      el("td", { class: "wide" }, date(t.Created)),
      el("td", {}, date(t.Expires)),
      el("td", { class: "wide" }, t.LastUsed ? when(t.LastUsed) : "never"),
      el("td", {}, el("button", { class: "link danger", onclick: () => run(async () => {
        await api("DELETE", "api/tokens/" + encodeURIComponent(t.ID));
        await loadOperators();
      }) }, "Revoke")),
    ));
  }
}

$("operator-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  run(async () => {
    const r = await api("POST", "api/operators", { Name: $("operator-new").value });
    $("operator-new").value = "";
    showOnce($("operator-code"), "Setup code for " + r.Name + ":", r.SetupCode,
      "Give it to them. It works once, until " + when(r.Expires) + ": they open this panel, choose Set up an account, and add an authenticator app.");
    await loadOperators();
  });
});

$("token-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  run(async () => {
    const r = await api("POST", "api/tokens", { Label: $("token-label").value, Days: Number($("token-days").value) || 90 });
    $("token-label").value = "";
    showOnce($("token-new"), "Your new API token:", r.Token, "It is shown once. It works until " + date(r.Expires) + ".");
    await loadOperators();
  });
});

// The operator log: what each operator did, numbered, with its chain check.
$("oplog-search").addEventListener("input", debounce((ev) => {
  state.oplog = { offset: 0, q: ev.target.value.trim() };
  run(loadOplog);
}, 250));

async function loadOplog() {
  const q = new URLSearchParams({ offset: state.oplog.offset, q: state.oplog.q });
  const [res, check] = await Promise.all([api("GET", "api/operator-log?" + q), api("GET", "api/operator-log/verify")]);
  const c = $("oplog-check");
  c.classList.toggle("bad", !check.Intact);
  c.textContent = check.Intact
    ? "Chain intact: " + check.Entries + " entries. Latest hash " + check.HeadHash.slice(0, 16) + "… (keep it elsewhere now and then to check later)."
    : "The operator log does not check out: " + check.Problem + ".";
  const body = $("oplog");
  body.replaceChildren();
  if (!res.Entries.length) body.append(el("tr", {}, el("td", { colspan: 6, class: "sub" }, "No entries")));
  for (const e of res.Entries) {
    body.append(el("tr", {},
      el("td", { class: "sub" }, String(e.Seq)),
      el("td", {}, when(e.Time)),
      el("td", {}, e.Operator),
      el("td", {}, e.Action),
      el("td", { class: "wide sub" }, e.Target.replaceAll(",", ", ")),
      el("td", { class: "wide sub" }, e.ClientIP),
    ));
  }
  pager($("oplog-pager"), res, state.oplog, loadOplog);
}

// Signed in already (a cookie from earlier)?
api("GET", "api/state").then((st) => (st.SignedIn ? start() : showSignin()), () => showSignin());
