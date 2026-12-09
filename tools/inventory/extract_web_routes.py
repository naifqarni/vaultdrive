#!/usr/bin/env python3
"""Extract "METHOD /path" lines from the web client's API query builders.

Usage: extract_web_routes.py <file.ts>... > routes.txt

The web client describes each call as an object literal with a `method` and a
`url` (a string or template literal). Template expressions become {param}.
Calls whose method or url is computed elsewhere are reported on stderr.
"""
import re
import sys

obj = re.compile(r"(method|url):\s*(`[^`]*`|'[^']*'|\"[^\"]*\")")
routes = set()
for path in sys.argv[1:]:
    src = open(path, encoding="utf-8").read()
    pending = {}
    for m in obj.finditer(src):
        k, v = m.group(1), m.group(2)[1:-1]
        if k in pending:  # a second method/url before the pair completed
            pending = {}
        pending[k] = v
        if len(pending) == 2:
            url = re.sub(r"\$\{[^}]*\}", "{param}", pending["url"]).split("?")[0]
            routes.add(f"{pending['method'].upper()} /{url.lstrip('/')}")
            pending = {}
    n_urls = len(re.findall(r"\burl:", src))
    n_found = len([1 for m in obj.finditer(src) if m.group(1) == "url"])
    if n_urls != n_found:
        print(f"{path}: {n_urls - n_found} url(s) not extracted", file=sys.stderr)
for r in sorted(routes, key=lambda r: (r.split(" ", 1)[1], r)):
    print(r)
