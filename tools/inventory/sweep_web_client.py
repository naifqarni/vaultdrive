#!/usr/bin/env python3
"""List every API route a Drive web session can call, by following imports.

Usage: sweep_web_client.py <WebClients checkout> [--app drive|calendar|account] [--trace]

Starts from the Drive web app's webpack entry points (the main app, the public
link app, the standalone sign-in page added to development builds, and the
web workers they start) and follows imports through the whole monorepo,
including Proton's shared packages (@proton/shared, @proton/account,
@proton/components, @proton/unleash, @proton/metrics, @proton/payments, ...).

The walk is per exported name, not per file: importing `auth` from
@proton/shared/lib/api/auth reaches only the `auth` helper and whatever it
uses, not the other 40 helpers in that file. Barrel files (`export * from`)
are followed only for the names asked for. This keeps the result close to
what the bundle can actually call, at the cost of being a static
approximation: a route is listed if some reachable code builds it, even if
that code only runs for some accounts or settings.

A route is any object literal with a `url:` key (the shape every
@proton/shared API helper and every direct `api({...})` call uses); a
missing `method:` means GET. Template expressions become {param}. URLs that
are built entirely at run time are reported on stderr for a manual look.

Output, on stdout: "METHOD /path" lines, sorted. With --trace, each line is
followed by "\t<file>:<line> (<symbol>)" for every place that builds it.
"""
import glob
import json
import os
import re
import sys
from collections import defaultdict

ROOT = os.path.abspath(sys.argv[1])
TRACE = "--trace" in sys.argv
APP = sys.argv[sys.argv.index("--app") + 1] if "--app" in sys.argv else "drive"
EXTS = [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"]

# Webpack entries for `proton-pack build --app-mode=standalone` of applications/drive
# (packages/pack/webpack/entries.ts and applications/drive/webpack.config.ts).
# The Calendar and Account entries are those of their own webpack.config.ts
# (Calendar's bookings page is left out: booking pages are not offered here).
APP_ENTRIES = {
    "drive": [
        "applications/drive/src/app/index.tsx",
        "applications/drive/src/app/urls.tsx",
        "packages/components/containers/app/StandaloneApp.tsx",
        "packages/shared/lib/supported/supported.ts",
    ],
    "calendar": [
        "applications/calendar/src/app/index.tsx",
        "packages/components/containers/app/StandaloneApp.tsx",
        "packages/shared/lib/supported/supported.ts",
    ],
    "account": [
        "applications/account/src/app/private-app/index.tsx",
        "applications/account/src/app/public-app/index.tsx",
        "applications/account/src/app/lite-app/index.tsx",
        "applications/account/src/app/hostStorage.ts",
        "packages/shared/lib/supported/supported.ts",
    ],
}
ENTRIES = APP_ENTRIES[APP]

# ---------------------------------------------------------------- packages


def load_packages():
    pkgs = {}
    for pj in glob.glob(os.path.join(ROOT, "**", "package.json"), recursive=True):
        if "/node_modules/" in pj:
            continue
        try:
            d = json.load(open(pj, encoding="utf-8"))
        except Exception:
            continue
        if d.get("name"):
            pkgs.setdefault(d["name"], (os.path.dirname(pj), d))
    return pkgs


PKGS = load_packages()


def with_ext(p):
    if os.path.isfile(p) and os.path.splitext(p)[1] in EXTS:
        return p
    for e in EXTS:
        if os.path.isfile(p + e):
            return p + e
    for e in EXTS:
        q = os.path.join(p, "index" + e)
        if os.path.isfile(q):
            return q
    return None


def export_target(v):
    if isinstance(v, str):
        return v
    if isinstance(v, dict):
        for k in ("source", "development", "import", "default", "require", "types"):
            if k in v:
                t = export_target(v[k])
                if t:
                    return t
        for x in v.values():
            t = export_target(x)
            if t:
                return t
    return None


def resolve(spec, from_file):
    if spec.startswith("."):
        return with_ext(os.path.normpath(os.path.join(os.path.dirname(from_file), spec)))
    parts = spec.split("/")
    name = "/".join(parts[:2]) if spec.startswith("@") else parts[0]
    sub = spec[len(name):].lstrip("/")
    if name not in PKGS:
        return None  # external npm package
    pdir, pj = PKGS[name]
    exports = pj.get("exports")
    key = "./" + sub if sub else "."
    if isinstance(exports, dict) and any(k.startswith(".") for k in exports):
        if key in exports:
            t = export_target(exports[key])
            if t:
                r = with_ext(os.path.normpath(os.path.join(pdir, t)))
                if r:
                    return r
        for k, v in exports.items():
            if "*" in k:
                pre, post = k.split("*", 1)
                if key.startswith(pre) and key.endswith(post) and len(key) >= len(pre) + len(post):
                    star = key[len(pre):len(key) - len(post)]
                    t = export_target(v)
                    if t:
                        r = with_ext(os.path.normpath(os.path.join(pdir, t.replace("*", star))))
                        if r:
                            return r
    if not sub:
        for k in ("source", "module", "main"):
            if isinstance(pj.get(k), str):
                r = with_ext(os.path.normpath(os.path.join(pdir, pj[k])))
                if r:
                    return r
        return with_ext(os.path.join(pdir, "index"))
    return with_ext(os.path.join(pdir, sub))


# ---------------------------------------------------------------- parsing


def strip_comments(src):
    """Blank out comments, keeping strings and line numbers."""
    out, i, n = [], 0, len(src)
    while i < n:
        c = src[i]
        if c in "'\"`":
            j = i + 1
            while j < n and src[j] != c:
                if src[j] == "\\":
                    j += 1
                elif c != "`" and src[j] == "\n":
                    break
                j += 1
            out.append(src[i:j + 1])
            i = j + 1
        elif src.startswith("//", i):
            j = src.find("\n", i)
            j = n if j < 0 else j
            out.append(" " * (j - i))
            i = j
        elif src.startswith("/*", i):
            j = src.find("*/", i + 2)
            j = n if j < 0 else j + 2
            out.append(re.sub(r"[^\n]", " ", src[i:j]))
            i = j
        else:
            out.append(c)
            i += 1
    return "".join(out)


STRING = re.compile(r"'(?:\\.|[^'\\\n])*'|\"(?:\\.|[^\"\\\n])*\"|`(?:\\.|[^`\\])*`")
IDENT = re.compile(r"[A-Za-z_$][\w$]*")

IMPORT = re.compile(
    r"^\s*import\s+(type\s+)?([\w$\s{},*]*?)\s*from\s*['\"]([^'\"]+)['\"]", re.M | re.S)
SIDE_IMPORT = re.compile(r"^\s*import\s*['\"]([^'\"]+)['\"]", re.M)
REEXPORT = re.compile(r"^\s*export\s+(type\s+)?(\*(?:\s+as\s+[\w$]+)?|\{[^}]*\})\s*from\s*['\"]([^'\"]+)['\"]", re.M | re.S)
DYNAMIC = re.compile(r"\b(?:import|require)\s*\(\s*['\"]([^'\"]+)['\"]\s*\)")
WORKER_URL = re.compile(r"new\s+URL\(\s*['\"]([^'\"]+)['\"]\s*,\s*import\.meta\.url")
LOCAL_EXPORT_LIST = re.compile(r"^\s*export\s+(type\s+)?\{([^}]*)\}\s*;?\s*$", re.M)
DECL = re.compile(
    r"^(export\s+)?(default\s+)?(?:declare\s+)?(?:abstract\s+)?(?:async\s+)?"
    r"(const|let|var|function\*?|class|enum|interface|type|namespace)\s+([\w$]+)", re.M)
DEFAULT_EXPR = re.compile(r"^export\s+default\s+(?!(?:async\s+)?(?:function|class)\b)", re.M)


def specifiers(body):
    """Parse `a, b as c, type d` into [(imported, local)]; type-only ones are dropped."""
    out = []
    for s in body.split(","):
        s = s.strip()
        if not s or s.startswith("type "):
            continue
        m = re.match(r"([\w$]+)(?:\s+as\s+([\w$]+))?$", s)
        if m:
            out.append((m.group(1), m.group(2) or m.group(1)))
    return out


class Module:
    def __init__(self, path):
        self.path = path
        raw = open(path, encoding="utf-8", errors="replace").read()
        self.src = strip_comments(raw)
        self.bindings = {}      # local name -> (target, imported name or '*')
        self.side = []          # side-effect / dynamic imports: targets reached with '*'
        self.reexports = {}     # exported name -> (target, imported name)
        self.stars = []         # `export * from` targets
        self.aliases = {}       # exported name -> local chunk name
        self.chunks = []        # (name, start, end, exported)
        self._parse()

    def _parse(self):
        s = self.src
        for m in IMPORT.finditer(s):
            if m.group(1):
                continue
            tgt = resolve(m.group(3), self.path)
            if not tgt:
                continue
            clause = m.group(2).strip()
            braces = re.search(r"\{([^}]*)\}", clause)
            if braces:
                for imp, loc in specifiers(braces.group(1)):
                    self.bindings[loc] = (tgt, imp)
                clause = clause[:braces.start()] + clause[braces.end():]
            ns = re.search(r"\*\s+as\s+([\w$]+)", clause)
            if ns:
                self.bindings[ns.group(1)] = (tgt, "*")
                clause = clause[:ns.start()] + clause[ns.end():]
            d = re.match(r"\s*([\w$]+)", clause)
            if d:
                self.bindings[d.group(1)] = (tgt, "default")
        for m in SIDE_IMPORT.finditer(s):
            tgt = resolve(m.group(1), self.path)
            if tgt:
                self.side.append(tgt)
        for m in REEXPORT.finditer(s):
            if m.group(1):
                continue
            tgt = resolve(m.group(3), self.path)
            if not tgt:
                continue
            what = m.group(2)
            if what.startswith("{"):
                for imp, exp in specifiers(what[1:-1]):
                    self.reexports[exp] = (tgt, imp)
            elif " as " in what:
                self.reexports[what.split()[-1]] = (tgt, "*")
            else:
                self.stars.append(tgt)
        # Import and re-export statements are not code: blank them out (keeping offsets)
        # so that a name only counts as used where a chunk's code mentions it.
        code = list(s)
        for rx in (IMPORT, SIDE_IMPORT, REEXPORT, LOCAL_EXPORT_LIST):
            for m in rx.finditer(s):
                for i in range(m.start(), m.end()):
                    if code[i] != "\n":
                        code[i] = " "
        self.code = "".join(code)
        for m in LOCAL_EXPORT_LIST.finditer(s):
            if not m.group(1):
                for loc, exp in specifiers(m.group(2)):
                    self.aliases[exp] = loc
        # Top-level declarations split the file into chunks. Code before the first
        # declaration, and expression statements between them, belong to "__top__".
        decls = []
        for m in DECL.finditer(s):
            if m.group(3) in ("interface", "type"):
                continue
            name = m.group(4)
            if m.group(2):
                self.aliases["default"] = name
            decls.append((m.start(), name, bool(m.group(1))))
        for m in DEFAULT_EXPR.finditer(s):
            rest = s[m.end():m.end() + 80]
            ident = re.match(r"([\w$]+)\s*;", rest)
            if ident:
                self.aliases["default"] = ident.group(1)
            else:
                decls.append((m.start(), "default", True))
        decls.sort()
        for i, (start, name, exported) in enumerate(decls):
            end = decls[i + 1][0] if i + 1 < len(decls) else len(s)
            self.chunks.append((name, start, end, exported))
        self.top_start = decls[0][0] if decls else len(s)
        for m in DYNAMIC.finditer(s):
            tgt = resolve(m.group(1), self.path)
            if tgt:
                self.dynamic_at(m.start(), tgt)
        for m in WORKER_URL.finditer(s):
            tgt = resolve(m.group(1), self.path)
            if tgt:
                self.dynamic_at(m.start(), tgt)

    def dynamic_at(self, pos, tgt):
        # A dynamic import belongs to the chunk it appears in.
        self.__dict__.setdefault("dyn", []).append((pos, tgt))

    def chunk_names(self):
        return {c[0] for c in self.chunks}

    def chunk_text(self, name):
        if name == "__top__":
            return self.code[:self.top_start]
        return "".join(self.code[a:b] for (n, a, b, _) in self.chunks if n == name)

    def chunk_ranges(self, name):
        if name == "__top__":
            return [(0, self.top_start)]
        return [(a, b) for (n, a, b, _) in self.chunks if n == name]


MODS = {}


def mod(path):
    if path not in MODS:
        MODS[path] = Module(path)
    return MODS[path]


# ---------------------------------------------------------------- the walk

reached = defaultdict(set)   # file -> chunk names reached
seen = set()
work = []


parent = {}
current = [None]


def request(path, name):
    if (path, name) not in seen:
        seen.add((path, name))
        parent[(path, name)] = current[0]
        work.append((path, name))


def chain(path, name):
    """The import chain that first reached (path, name), entry first."""
    out, k = [], (path, name)
    while k:
        out.append(f"{os.path.relpath(k[0], ROOT)}#{k[1]}")
        k = parent.get(k)
    return list(reversed(out))


def reach_chunk(m, name):
    if name in reached[m.path]:
        return
    reached[m.path].add(name)
    if name != "__top__":
        reach_chunk(m, "__top__")
    else:
        for t in m.side:
            request(t, "*")
    text = STRING.sub("''", m.chunk_text(name))
    idents = set(IDENT.findall(text))
    locals_ = m.chunk_names()
    for ident in idents:
        if ident in m.bindings:
            tgt, imp = m.bindings[ident]
            if imp == "*":
                members = set(re.findall(re.escape(ident) + r"\s*\.\s*([\w$]+)", text))
                for mem in members or {"*"}:
                    request(tgt, mem)
            else:
                request(tgt, imp)
        if ident in locals_ and ident != name:
            reach_chunk(m, ident)
    for pos, tgt in getattr(m, "dyn", []):
        if any(a <= pos < b for a, b in m.chunk_ranges(name)):
            request(tgt, "*")


def visit(path, name):
    m = mod(path)
    if name == "*":
        reach_chunk(m, "__top__")
        for c in m.chunk_names():
            reach_chunk(m, c)
        for t, imp in m.reexports.values():
            request(t, imp)
        for t in m.stars:
            request(t, "*")
        return
    local = m.aliases.get(name, name)
    if local in m.chunk_names():
        reach_chunk(m, local)
    elif local in m.bindings:  # `import { x } ...; export { x }`
        t, imp = m.bindings[local]
        reach_chunk(m, "__top__")
        request(t, imp)
    elif name in m.reexports:
        t, imp = m.reexports[name]
        request(t, imp)
    else:
        for t in m.stars:
            request(t, name)


# ---------------------------------------------------------------- routes

URL_KEY = re.compile(r"(?<![\w$.])url\s*:\s*")
METHOD_KEY = re.compile(r"(?<![\w$.])method\s*:\s*('[^']*'|\"[^\"]*\"|`[^`]*`|[\w$.]+)")


def enclosing_object(s, pos):
    depth = 0
    i = pos
    while i > 0:
        i -= 1
        if s[i] in "}])":
            depth += 1
        elif s[i] in "{[(":
            if depth == 0:
                break
            depth -= 1
    start = i
    depth, j = 0, pos
    while j < len(s):
        if s[j] in "{[(":
            depth += 1
        elif s[j] in "}])":
            if depth == 0:
                break
            depth -= 1
        j += 1
    return start, j


def top_level_keys(obj):
    """The object's own text, with nested objects, arrays and calls blanked out."""
    out, depth = [], 0
    for c in obj[1:]:
        if c in "{[(":
            depth += 1
        elif c in "}])":
            depth -= 1
        out.append(c if depth == 0 else " ")
    return "".join(out)


def literal(v):
    v = v.strip()
    m = re.match(r"('[^'\n]*'|\"[^\"\n]*\"|`[^`]*`)", v)
    if not m:
        return None
    return m.group(1)[1:-1]


routes = defaultdict(set)
unresolved = []

# Calls whose method or URL is only known at run time, resolved by hand.
# file:symbol -> routes it can call.
DYNAMIC_ROUTES = {
    # unleash-proxy-client fetches the flags (GET) and posts usage metrics through
    # this wrapper; see the comment on getApiPath in that file.
    "packages/unleash/UnleashFlagProvider.tsx:createCustomFetch": [
        "GET /feature/v2/frontend",
        "POST /feature/v2/frontend/client/metrics",
    ],
}
CONST = re.compile(r"^(?:export\s+)?const\s+([\w$]+)\s*(?::\s*[\w$]+\s*)?=\s*('[^'\n]*'|\"[^\"\n]*\"|`[^`$]*`)\s*;", re.M)


def const_value(m, ident, depth=0):
    """The string value of a top-level constant, looked up through imports."""
    if depth > 5:
        return None
    for c in CONST.finditer(m.src):
        if c.group(1) == ident:
            return c.group(2)[1:-1]
    if ident in m.bindings:
        tgt, imp = m.bindings[ident]
        if imp != "*":
            t = mod(tgt)
            return const_value(t, t.aliases.get(imp, imp), depth + 1) or next(
                (v for st in t.stars for v in [const_value(mod(st), imp, depth + 1)] if v), None)
    return None


def expand(m, url):
    def sub(x):
        v = const_value(m, x.group(1).strip())
        return v if v is not None else "{param}"
    return re.sub(r"\$\{([^}]*)\}", sub, url)


def scan(m, name):
    for a, b in m.chunk_ranges(name):
        for um in URL_KEY.finditer(m.src, a, b):
            start, end = enclosing_object(m.src, um.start())
            if start < 0 or m.src[start] != "{":
                continue
            keys = top_level_keys(m.src[start:end])
            url = literal(m.src[um.end():um.end() + 400])
            line = m.src.count("\n", 0, um.start()) + 1
            where = f"{os.path.relpath(m.path, ROOT)}:{line} ({name})"
            if url is None:
                unresolved.append(where + " url: " + m.src[um.end():um.end() + 60].split("\n")[0])
                continue
            mm = METHOD_KEY.search(keys)
            method = "get"
            dyn = DYNAMIC_ROUTES.get(f"{os.path.relpath(m.path, ROOT)}:{name}")
            if dyn:
                for r in dyn:
                    routes[r].add(where)
                continue
            if mm:
                method = literal(mm.group(1)) if literal(mm.group(1)) is not None else "?" + mm.group(1)
            path = expand(m, url).split("?")[0]
            if path.startswith("{param}") or "://" in path or not path.strip("/"):
                unresolved.append(where + " url: " + url)
                continue
            routes[f"{method.upper()} /{path.lstrip('/')}"].add(where)


def main():
    for e in ENTRIES:
        request(os.path.join(ROOT, e), "*")
    while work:
        item = work.pop(0)
        current[0] = item
        visit(*item)
    first = {}
    for path, names in reached.items():
        m = MODS[path]
        for n in names:
            before = {r: set(w) for r, w in routes.items()}
            scan(m, n)
            for r in routes:
                if r not in first and routes[r] - before.get(r, set()):
                    first[r] = (path, n)
    why = os.environ.get("SWEEP_WHY")
    files = len(reached)
    print(f"# {files} files reached, {len(routes)} routes", file=sys.stderr)
    for u in sorted(unresolved):
        print("unresolved: " + u, file=sys.stderr)
    for r in sorted(routes, key=lambda r: (r.split(" ", 1)[1], r)):
        print(r)
        if TRACE:
            for w in sorted(routes[r]):
                print("\t" + w)
        if why and (why == "ALL" or why in r):
            p, n = first[r]
            key = (p, n) if (p, n) in parent else next(((p, x) for x in ("*", n) if (p, x) in parent), None)
            for c in chain(*key) if key else []:
                print("\t<- " + c)


main()
