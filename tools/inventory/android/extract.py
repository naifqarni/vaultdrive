#!/usr/bin/env python3
"""Mechanical extractor for Retrofit interfaces + kotlinx.serialization DTOs."""
import os, re, sys, json

HTTP = ("GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "HTTP")
SKIP_DIR = re.compile(r"/(test|androidTest|testFixtures|sharedTest|build)/")

def strip_comments(s):
    s = re.sub(r"/\*.*?\*/", "", s, flags=re.S)
    out = []
    for line in s.split("\n"):
        # naive // removal outside strings
        i = 0; instr = False; res = line
        while i < len(line) - 1:
            c = line[i]
            if c == '"' and (i == 0 or line[i-1] != '\\'): instr = not instr
            if not instr and line[i:i+2] == "//":
                res = line[:i]; break
            i += 1
        out.append(res)
    return "\n".join(out)

def balanced(s, i, o="(", c=")"):
    """s[i] == o; return index after matching close."""
    d = 0; instr = False
    j = i
    while j < len(s):
        ch = s[j]
        if ch == '"' and s[j-1] != '\\': instr = not instr
        elif not instr:
            if ch == o: d += 1
            elif ch == c:
                d -= 1
                if d == 0: return j + 1
        j += 1
    return len(s)

def split_top(s, sep=","):
    parts = []; d = 0; cur = []; instr = False
    for k, ch in enumerate(s):
        if ch == '"' and (k == 0 or s[k-1] != '\\'): instr = not instr
        if not instr:
            if ch in "(<[{": d += 1
            elif ch in ")>]}": d -= 1
            elif ch == sep and d == 0:
                parts.append("".join(cur)); cur = []; continue
        cur.append(ch)
    if "".join(cur).strip(): parts.append("".join(cur))
    return parts

class Repo:
    def __init__(self):
        self.files = {}      # path -> dict(pkg, imports, text)
        self.classes = {}    # fqn -> dict(file, params_text, kind)
        self.by_simple = {}  # simple -> [fqn]
        self.consts = {}     # simple const name -> value
        self.consts_fq = {}

    def load(self, root, tag):
        for dp, dn, fn in os.walk(root):
            if SKIP_DIR.search(dp + "/"): continue
            for f in fn:
                if not f.endswith(".kt"): continue
                p = os.path.join(dp, f)
                try: raw = open(p, encoding="utf-8").read()
                except Exception: continue
                txt = strip_comments(raw)
                m = re.search(r"^package\s+([\w.]+)", txt, re.M)
                pkg = m.group(1) if m else ""
                imports = {}
                for im in re.finditer(r"^import\s+([\w.]+)(?:\s+as\s+(\w+))?", txt, re.M):
                    fq = im.group(1); imports[im.group(2) or fq.split(".")[-1]] = fq
                self.files[p] = dict(pkg=pkg, imports=imports, text=txt, tag=tag, root=root)
                for cm in re.finditer(r'const\s+val\s+(\w+)\s*(?::\s*String)?\s*=\s*"([^"]*)"', txt):
                    self.consts.setdefault(cm.group(1), cm.group(2))
                    self.consts_fq.setdefault(pkg + "." + cm.group(1), cm.group(2))
                    objs = re.findall(r"\bobject\s+(\w+)", txt[:cm.start()])
                    for o in objs: self.consts_fq.setdefault(pkg + "." + o + "." + cm.group(1), cm.group(2))
                for cm in re.finditer(r"\b(enum\s+class|data\s+class|sealed\s+class|sealed\s+interface|value\s+class|class|object)\s+(\w+)", txt):
                    kind, name = cm.group(1), cm.group(2)
                    end = cm.end()
                    k = end
                    # skip generics
                    while k < len(txt) and txt[k] in " \n\t": k += 1
                    if k < len(txt) and txt[k] == "<":
                        k = balanced(txt, k, "<", ">")
                        while k < len(txt) and txt[k] in " \n\t": k += 1
                    # optional annotations/constructor keyword
                    mm = re.match(r"(?:\s*@\w+(?:\([^)]*\))?)*\s*(?:internal\s+|private\s+)?(?:constructor)?\s*", txt[k:])
                    k2 = k + (mm.end() if mm else 0)
                    params = None
                    if k2 < len(txt) and txt[k2] == "(" and "enum" not in kind:
                        e = balanced(txt, k2); params = txt[k2+1:e-1]
                    fqn = pkg + "." + name
                    if fqn not in self.classes or (params and not self.classes[fqn]["params"]):
                        self.classes[fqn] = dict(file=p, params=params, kind=kind, name=name)
                    self.by_simple.setdefault(name, [])
                    if fqn not in self.by_simple[name]: self.by_simple[name].append(fqn)

    def const(self, ref, file):
        f = self.files[file]; parts = ref.split("."); head = parts[0]
        cands = []
        if head in f["imports"]: cands.append(f["imports"][head] + ("." + ".".join(parts[1:]) if len(parts) > 1 else ""))
        cands.append(f["pkg"] + "." + ref)
        for fq in f["imports"].values():
            if fq.endswith(".*"): cands.append(fq[:-1] + ref)
        for c in cands:
            if c in self.consts_fq: return self.consts_fq[c]
        # enclosing class companion in same file
        m = re.search(r'const\s+val\s+%s\s*(?::\s*String)?\s*=\s*"([^"]*)"' % re.escape(parts[-1]), f["text"])
        if m: return m.group(1)
        v = self.consts.get(parts[-1])
        return v if v is not None else "<" + ref + ">"

    def resolve(self, simple, file):
        f = self.files[file]
        if simple in f["imports"]:
            fq = f["imports"][simple]
            if fq in self.classes: return fq
        fq = f["pkg"] + "." + simple
        if fq in self.classes: return fq
        c = self.by_simple.get(simple, [])
        if len(c) == 1: return c[0]
        if c:
            # prefer same tag + longest common package prefix
            def score(x):
                a = x.split("."); b = f["pkg"].split("."); n = 0
                for u, v in zip(a, b):
                    if u != v: break
                    n += 1
                return n
            return sorted(c, key=score, reverse=True)[0]
        return None

    def fields(self, fqn):
        c = self.classes.get(fqn)
        if not c or c["params"] is None: return None
        out = []
        for part in split_top(c["params"]):
            part = part.strip()
            if not part: continue
            sn = re.search(r'@(?:field:)?SerialName\(\s*(?:value\s*=\s*)?("([^"]*)"|[\w.]+)\s*\)', part)
            m = re.search(r"\b(?:val|var)\s+(\w+)\s*:\s*(.+)$", part, re.S)
            if not m: continue
            prop, rest = m.group(1), m.group(2)
            tparts = split_top(rest, "=")
            typ = re.sub(r"\s+", " ", tparts[0].strip())
            default = tparts[1].strip() if len(tparts) > 1 else None
            if sn:
                name = sn.group(2) if sn.group(2) is not None else self.const(sn.group(1), c["file"])
            else:
                name = prop
            if "@Transient" in part: continue
            out.append(dict(name=name, prop=prop, type=typ, optional=(default is not None) or typ.endswith("?"), file=c["file"]))
        return out

    def tree(self, typ, file, depth=0, seen=()):
        """Return (type string, children or None)."""
        t = typ.strip()
        names = re.findall(r"[A-Z]\w+", t)
        for n in names:
            if n in ("List", "Map", "String", "Int", "Long", "Boolean", "Double", "Float", "Set", "Any", "Unit",
                     "JsonElement", "JsonObject", "Response", "ResponseBody", "RequestBody", "Array", "ByteArray", "Collection"): continue
            fq = self.resolve(n, file)
            if not fq: continue
            if fq in seen or depth > 5: return [dict(name="…", type=n, optional=False, children=None)]
            fl = self.fields(fq)
            if fl is None: continue
            res = []
            for fld in fl:
                ch = self.tree(fld["type"], fld["file"], depth + 1, seen + (fq,))
                res.append(dict(name=fld["name"], type=fld["type"], optional=fld["optional"], children=ch))
            return res
        return None

def parse_apis(repo, tagfilter):
    eps = []
    for p, f in repo.files.items():
        if f["tag"] != tagfilter: continue
        txt = f["text"]
        if not re.search(r"@(%s)\b" % "|".join(HTTP), txt): continue
        if "retrofit2" not in txt: continue
        for im in re.finditer(r"\binterface\s+(\w+)[^{]*\{", txt):
            iname = im.group(1)
            bstart = im.end() - 1
            bend = balanced(txt, bstart, "{", "}")
            body = txt[bstart+1:bend-1]
            pos = 0; prev_end = 0
            for fm in re.finditer(r"\bfun\s+(?:<[^>]*>\s*)?(\w+)\s*\(", body):
                if fm.start() < prev_end: continue
                ann = body[prev_end:fm.start()]
                pe = balanced(body, fm.end() - 1)
                params = body[fm.end():pe-1]
                rm = re.match(r"\s*:\s*([^\n=]+)", body[pe:])
                ret = rm.group(1).strip() if rm else "Unit"
                prev_end = pe + (rm.end() if rm else 0)
                hm = re.search(r"@(GET|POST|PUT|DELETE|PATCH|HEAD)\s*(?:\(\s*(?:value\s*=\s*)?([^)]*)\))?", ann)
                method = path = None
                if hm:
                    method = hm.group(1); arg = (hm.group(2) or "").strip()
                else:
                    hm2 = re.search(r'@HTTP\(([^)]*)\)', ann)
                    if not hm2: continue
                    a = hm2.group(1)
                    method = re.search(r'method\s*=\s*"(\w+)"', a).group(1)
                    pm = re.search(r'path\s*=\s*("[^"]*"|[\w.]+)', a); arg = pm.group(1) if pm else ""
                if arg.startswith('"'):
                    path = arg.strip('"')
                elif arg:
                    path = repo.consts.get(arg.split(".")[-1], "<" + arg + ">")
                else:
                    path = ""
                # string templates
                path = re.sub(r"\$\{?(\w+)\}?", lambda m_: repo.consts.get(m_.group(1), m_.group(0)), path)
                hdrs = re.findall(r'@Headers\(([^)]*)\)', ann)
                static_headers = []
                for h in hdrs: static_headers += re.findall(r'"([^"]*)"', h)
                flags = [a for a in ("Streaming", "Multipart", "FormUrlEncoded", "TimeoutOverride") if "@" + a in ann]
                to = re.search(r"@TimeoutOverride\(([^)]*)\)", ann)
                ep = dict(tag=f["tag"], file=os.path.relpath(p, f["root"]), iface=iname, func=fm.group(1), method=method,
                          path=path, static_headers=static_headers, flags=flags, timeout=to.group(1) if to else None,
                          path_params=[], query=[], headers=[], body=None, parts=[], ret=re.sub(r"\s+", " ", ret), url_param=False, tags=[])
                for prm in split_top(params):
                    prm = prm.strip()
                    if not prm: continue
                    m = re.search(r"(\w+)\s*:\s*(.+)$", re.sub(r"@\w+(\([^)]*\))?", "", prm).strip(), re.S)
                    pname = m.group(1) if m else "?"
                    ptype = re.sub(r"\s+", " ", split_top(m.group(2), "=")[0].strip()) if m else "?"
                    def annarg(a):
                        mm = re.search(r'@%s\(\s*(?:value\s*=\s*)?("([^"]*)"|[\w.]+)' % a, prm)
                        if not mm: return None
                        return mm.group(2) if mm.group(2) is not None else repo.consts.get(mm.group(1).split(".")[-1], mm.group(1))
                    if "@Path" in prm: ep["path_params"].append(dict(name=annarg("Path"), type=ptype))
                    elif "@QueryMap" in prm: ep["query"].append(dict(name="*(map)", type=ptype))
                    elif "@Query" in prm: ep["query"].append(dict(name=annarg("Query"), type=ptype))
                    elif "@HeaderMap" in prm: ep["headers"].append(dict(name="*(map)", type=ptype))
                    elif "@Header" in prm: ep["headers"].append(dict(name=annarg("Header"), type=ptype))
                    elif "@Body" in prm: ep["body"] = ptype
                    elif "@Part" in prm: ep["parts"].append(dict(name=annarg("Part") or pname, type=ptype))
                    elif "@Field" in prm: ep["parts"].append(dict(name=annarg("Field") or pname, type=ptype))
                    elif "@Url" in prm: ep["url_param"] = True
                    elif "@Tag" in prm: ep["tags"].append(ptype)
                ep["body_fields"] = repo.tree(ep["body"], p) if ep["body"] else None
                ep["ret_fields"] = repo.tree(ep["ret"], p)
                eps.append(ep)
    return eps

if __name__ == "__main__":
    repo = Repo()
    roots = dict(a.split("=", 1) for a in sys.argv[2:])
    for tag, root in roots.items(): repo.load(root, tag)
    out = []
    for tag in roots: out += parse_apis(repo, tag)
    json.dump(out, open(sys.argv[1], "w"), indent=1)
    from collections import Counter
    print(len(out), Counter(e["tag"] for e in out))
    print("unresolved body:", [(e["iface"], e["func"], e["body"]) for e in out if e["body"] and e["body_fields"] is None])
    print("unresolved ret:", [(e["iface"], e["func"], e["ret"]) for e in out if e["ret_fields"] is None])
    print("odd paths:", [(e["iface"], e["func"], e["path"]) for e in out if "<" in e["path"] or "$" in e["path"] or (not e["path"] and not e["url_param"])])
