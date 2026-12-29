#!/usr/bin/env python3
"""Split the web client sweep into routes a self-hosted Drive must answer and the rest.

Usage: split_web_sweep.py docs/inventory/web-sweep.txt
       split_web_sweep.py --app calendar docs/inventory/web-calendar-sweep.txt
       split_web_sweep.py --app account docs/inventory/web-account-sweep.txt

Reads the output of sweep_web_client.py and rewrites:
  docs/inventory/web-shared-api.txt   routes counted for the Web client by `make coverage`
                                      (everything in scope that web-drive-api.txt and
                                      web-account-api.txt do not already list)
  docs/inventory/web-out-of-scope.md  reachable routes left out on purpose, with the reason

A route is out of scope when it belongs to another Proton product or to a hosted-only
service that the Drive bundle carries code for (mail settings in upsell modals,
organization administration, billing, importers, ...). The rules are in OUT below.
"""
import re
import sys
from collections import defaultdict

OUT = [
    (r"^/mail/", "Mail settings and events (reached through mail upsell and post-subscription modals in the shared payments UI)"),
    (r"^/calendar/", "Calendar (the shared drawer and calendar event loops for other apps)"),
    (r"^/importer/", "Easy Switch importer (mail, calendar, contacts and drive import from other providers)"),
    (r"^/(lumo|meet|ai)/", "Lumo, Meet and the AI assistant"),
    (r"^/domains", "Custom and premium domains (address claiming)"),
    (r"^/permissions/", "Organization roles and permissions"),
    (r"^/core/v4/groups", "Organization user groups"),
    (r"^/core/v4/keys/user/", "Organization member unprivatization"),
    (r"^/core/v4/keys/address/\{[^}]*\}/delete", "Organization member unprivatization"),
    (r"^/core/v4/member/reset", "Organization member reset"),
    (r"^/payments/(v5/(methods|invoices|credit|account|products|tokens)|\{)", "Billing: payment methods, invoices, credits, card tokens"),
    (r"^/core/v4/reports/cancel-plan", "Billing: subscription cancellation"),
    (r"^/core/v4/referrals", "Referral programme"),
    (r"^/account/v4/breaches|^/core/v4/settings/(breachalerts|highsecurity)", "Dark-web breach alerts and Proton Sentinel (Security Center drawer)"),
    (r"^/core/v4/nps", "Net Promoter Score survey"),
    (r"^/inapp/|^/oauth-token/", "In-app campaigns and offers"),
    (r"^/core/v4/connection-information", "VPN drawer"),
    (r"^/core/v4/images/logo", "Mail sender logos"),
    # Contacts (contacts/v4) and contact groups (core/v4/labels) are served: the Contacts panel
    # lists the organization's members and manages groups and teams. Only the v6 sync is not.
    (r"^/contacts/v6/", "Contacts v6 sync"),
    (r"^/core/v4/verification|^/core/v4/users/code", "Human verification by email or SMS (needs a mail or SMS service)"),
    (r"^/core/v4/support/schedulecall", "Support call scheduling"),
    (r"^/data:|^/sw/", "Not an API request (a data: URL or the service-worker stream)"),
]

# Extra rules for the Account app's sweep (--app account): pages and flows it carries code
# for that this server's answers or the web build's patches keep out of reach (see web-gaps.md,
# "The Account and Calendar apps").
ACCOUNT_OUT = [
    (r"^/(pass|vpn|partner)/|^/account/organization/events/(export/)?(pass|vpn)", "Pass, VPN and partner programmes"),
    (r"subsidiaries", "Subsidiary organizations (managed service providers)"),
    (r"^/account/retention/", "Data retention rules (needs Proton's retention flag and plan)"),
    (r"^/account/v1/breaches/", "Dark-web breach alerts (hidden)"),
    (r"^/account/v1/service-accounts/", "Service accounts (needs Proton's flag and entitlement)"),
    (r"^/account/v1/session-verifications/\{[^}]*\}/status|^/auth/v4/sessions/external/", "Sign-in approval and session limits (the server never asks for them)"),
    (r"^/auth/v4/organizations/loginlink/|^/core/v4/invites/check|^/core/v4/org-provisioning/|^/core/v4/trials/|^/account/v1/born-private/", "Proton's own sign-up, referral, sales and joining links"),
    (r"^/auth/v4/recovery/devices|^/core/v4/members/\{[^}]*\}/recovery/devices/reset", "Recovery devices (only after a password reset by email)"),
    (r"^/core/v4/reset$|^/core/v4/reset/\{[^}]*\}/|^/core/v4/keys/reset$|^/core/v4/verify/reauth/", "Password reset by email or text message: not offered (docs/system-map.md, Gaps); forgot password offers the recovery phrase"),
    (r"^/auth/v4/zendesk/|^/core/v4/reports/bug/\{", "Proton's support desk"),
    (r"^/contacts/v4/contacts/emails/\{", "Contacts v6 event loop (the server reports no contact changes there)"),
    (r"^/core/v4/addresses$|^/core/v4/addresses/\{[^}]*\}/(delete|enable|disable|rename|type|encryption)", "Address management (every address here is the account's original address)"),
    (r"^/core/v4/keys/group|^/core/v4/keys/private/upgrade", "Group keys and legacy key upgrades (no groups; every key is version 3)"),
    (r"^/core/v4/labels/(by-ids|order)", "Mail labels and folders"),
    (r"^/core/v4/members/\{[^}]*\}/saml|^/core/v4/saml/(configs/\{|edugain|setup)", "Proton's SAML setup pages (replaced by the server's own single sign-on page, web/scripts/org-sso.mjs)"),
    (r"^/core/v4/organizations/settings/highsecurity", "Proton Sentinel (hidden)"),
    (r"^/core/v4/settings/(news/external|phone|product-disabled)|^/core/v4/verify/(phone|validate)|^/core/v4/users/disable/", "Newsletters, text messages, Wallet and links from Proton's own emails"),
    (r"^/oauth/", "Third-party OAuth clients and partners"),
    (r"^/payments/v5/transactions", "Billing: transactions"),
    (r"/personal-access-token", "Pass personal access tokens"),
    (r"^/core/v4/members/(\{[^}]*\}/)?lumo-api$", "Lumo API keys for members (needs Proton's LumoAPIKeyManagement flag)"),
]

# Routes that match a rule above but that the real client calls while starting up
# (seen in the live run against the e2e rig), so they must be answered.
STARTUP = {
    "GET /importer/v1/importers",  # Easy Switch provider in MainContainer lists importers on load
}

# Generic helpers whose argument is a fixed value in every Drive call site.
LITERAL = {
    # useChecklist.ts only ever asks for the 'get-started' checklist.
    "GET /drive/v2/checklist/{param}": "GET /drive/v2/checklist/get-started",
    "POST /drive/v2/checklist/{param}/seen-completed-list": "POST /drive/v2/checklist/get-started/seen-completed-list",
}


def norm(r):
    return re.sub(r"\{[^}]*\}", "{}", r)


def lines(path):
    return [l.strip() for l in open(path, encoding="utf-8") if l.strip() and not l.startswith("#")]


def main():
    args = sys.argv[1:]
    app = "drive"
    if args[0] == "--app":
        app, args = args[1], args[2:]
    sweep = [LITERAL.get(r, r) for r in lines(args[0])]
    lists = ["docs/inventory/web-drive-api.txt", "docs/inventory/web-account-api.txt",
             "docs/inventory/web-organizations-api.txt"]
    rules = OUT
    if app == "calendar":
        # The Calendar app's own routes are in scope; already listed ones are in web-calendar-api.txt.
        lists = ["docs/inventory/web-calendar-api.txt"]
        rules = [(rx, w) for rx, w in OUT if rx != r"^/calendar/"] + ACCOUNT_OUT
    elif app == "account":
        lists += ["docs/inventory/web-shared-api.txt"]
        rules = OUT + ACCOUNT_OUT
    if app != "drive":
        return split_app(app, sweep, lists, rules)
    known = {norm(r) for f in lists for r in lines(f)}
    keep, out = [], defaultdict(list)
    for r in sweep:
        path = r.split(" ", 1)[1]
        if norm(r) in known:
            continue  # listed for the Web client already, so in scope
        why = None if r in STARTUP else next((w for rx, w in OUT if re.search(rx, path)), None)
        if why:
            out[why].append(r)
        else:
            keep.append(r)
    with open("docs/inventory/web-shared-api.txt", "w", encoding="utf-8") as f:
        f.write(
            "# Routes the Drive web app calls through Proton's shared packages (@proton/shared,\n"
            "# @proton/account, @proton/components, @proton/payments, @proton/unleash, ...) and\n"
            "# its own code, found by tools/inventory/sweep_web_client.py following imports from\n"
            "# the Drive web entry points. Routes already in web-drive-api.txt,\n"
            "# web-account-api.txt or web-organizations-api.txt are left out. Generated by\n"
            "# tools/inventory/split_web_sweep.py; see web-gaps.md. Out-of-scope routes are in\n"
            "# web-out-of-scope.md.\n")
        for r in sorted(keep, key=lambda r: (r.split(" ", 1)[1], r)):
            f.write(r + "\n")
    with open("docs/inventory/web-out-of-scope.md", "w", encoding="utf-8") as f:
        f.write("# Web routes left out of the coverage count\n\n"
                "Generated by `tools/inventory/split_web_sweep.py`. Do not edit by hand.\n\n"
                "The Drive web bundle contains code that can reach these routes, but they belong to other "
                "Proton products or to hosted-only services (billing, organizations, importers, ...). "
                "A self-hosted Drive server does not need to answer them for Drive to work, so they are not "
                "counted in `coverage.md`. Each one is reached through a shared screen, modal or drawer, "
                "not through Drive's own file, folder, sharing or photos flows.\n\n"
                f"{sum(len(v) for v in out.values())} routes in {len(out)} groups.\n")
        for why in sorted(out):
            f.write(f"\n## {why}\n\n")
            for r in sorted(out[why], key=lambda r: (r.split(' ', 1)[1], r)):
                f.write(f"- `{r}`\n")
    print(f"web-shared-api.txt: {len(keep)} routes; out of scope: {sum(len(v) for v in out.values())}")


def split_app(app, sweep, lists, rules):
    """The Calendar or Account app's sweep: web-<app>-shared-api.txt and web-<app>-out-of-scope.md."""
    known = {norm(r) for f in lists for r in lines(f)}
    keep, out = [], defaultdict(list)
    for r in sweep:
        if norm(r) in known:
            continue
        why = next((w for rx, w in rules if re.search(rx, r.split(" ", 1)[1])), None)
        if why:
            out[why].append(r)
        else:
            keep.append(r)
    name = {"calendar": "Calendar", "account": "Account"}[app]
    with open(f"docs/inventory/web-{app}-shared-api.txt", "w", encoding="utf-8") as f:
        f.write(
            f"# Routes the {name} web app can call that no other web list has, found by\n"
            f"# tools/inventory/sweep_web_client.py --app {app} following imports from the app's\n"
            "# webpack entry points through Proton's shared packages. Generated by\n"
            f"# tools/inventory/split_web_sweep.py --app {app}; see web-gaps.md. Out-of-scope\n"
            f"# routes are in web-{app}-out-of-scope.md.\n")
        for r in sorted(keep, key=lambda r: (r.split(" ", 1)[1], r)):
            f.write(r + "\n")
    with open(f"docs/inventory/web-{app}-out-of-scope.md", "w", encoding="utf-8") as f:
        f.write(f"# {name} web routes left out of the coverage count\n\n"
                f"Generated by `tools/inventory/split_web_sweep.py --app {app}`. Do not edit by hand.\n\n"
                f"The {name} web app's code can reach these routes, but they belong to other Proton products, "
                "to hosted-only services, or to pages and flows that this server's answers or the web build's "
                "patches keep out of reach, so they are not counted in `coverage.md`.\n\n"
                f"{sum(len(v) for v in out.values())} routes in {len(out)} groups.\n")
        for why in sorted(out):
            f.write(f"\n## {why}\n\n")
            for r in sorted(out[why], key=lambda r: (r.split(' ', 1)[1], r)):
                f.write(f"- `{r}`\n")
    print(f"web-{app}-shared-api.txt: {len(keep)} routes; out of scope: {sum(len(v) for v in out.values())}")


main()
