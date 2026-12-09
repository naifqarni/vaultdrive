import os, re, sys, json
def norm(method, path):
    p = path.split("?")[0]
    p = re.sub(r"\$\{[^}]*\}", "{}", p)
    p = re.sub(r"\{[^}]*\}", "{}", p)
    p = p.strip("/").lower()
    p = re.sub(r"\{\}$", "{}", p)
    return method.upper() + " " + p
def walk(root, exts):
    for dp, dn, fn in os.walk(root):
        if "node_modules" in dp: continue
        for f in fn:
            if f.endswith(exts) and ".test." not in f and ".spec." not in f:
                yield os.path.join(dp, f)
def balanced(s, i, o, c):
    d = 0
    for j in range(i, len(s)):
        if s[j] == o: d += 1
        elif s[j] == c:
            d -= 1
            if d == 0: return j + 1
    return len(s)
ref = {}  # norm -> set(sources)
def add(src, method, path, where):
    ref.setdefault(norm(method, path), {}).setdefault(src, []).append(where)
# web: { method: 'x', url: `...` }
W = "/home/user/src/WebClients"
for p in walk(W, (".ts", ".tsx")):
    t = open(p, encoding="utf-8", errors="ignore").read()
    for m in re.finditer(r"\burl:\s*([`'\"])((?:\\.|(?!\1).)*)\1", t, re.S):
        url = m.group(2)
        if not re.match(r"^/?(drive|core|auth|payments|docs|data|keys|settings|contacts|feature|kt|account|unleash|tests|reports|photos)\b", url): continue
        # object bounds: search backwards for '{' unmatched
        s = max(0, m.start() - 300); e = min(len(t), m.end() + 300)
        before = t[s:m.start()]; after = t[m.end():e]
        mm = re.findall(r"method:\s*['\"`](\w+)['\"`]", before)
        ma = re.search(r"method:\s*['\"`](\w+)['\"`]", after)
        # choose nearest
        method = None
        if mm and (not ma or (len(before) - before.rfind("method:")) < (after.find("method:") + 1)): method = mm[-1]
        elif ma: method = ma.group(1)
        if not method: method = "get"
        add("web", method, url, os.path.relpath(p, W))
# js sdk
J = "/home/user/src/sdk/client/js/src"
for p in walk(J, (".ts",)):
    t = open(p, encoding="utf-8", errors="ignore").read()
    for m in re.finditer(r"\.\s*(get|post|put|delete)\w*\s*(?=[<(])", t):
        k = m.end()
        if t[k] == "<": k = balanced(t, k, "<", ">")
        mm = re.match(r"\s*\(\s*([`'\"])((?:drive|core|auth)/(?:\\.|(?!\1).)*)\1", t[k:], re.S)
        if mm: add("sdk-js", m.group(1), mm.group(2), os.path.relpath(p, J))
# cs sdk
for o in json.load(open("/home/user/tools/cs_routes.json")):
    path = o["path"]
    if "Proton.Drive.Sdk" in o["file"] and not re.match(r"^(core|auth)/", path): path = "drive/" + path
    add("sdk-cs", o["method"], path, o["cls"] + "." + o["func"])
for mth, pth, w in [("GET", "drive/v2/volumes/{}/files/{}/revisions/{}", "FilesApiClient.GetRevisionAsync"),
                    ("POST", "drive/v2/volumes/{}/files/small", "FilesApiClient.UploadSmallFileAsync"),
                    ("POST", "drive/v2/volumes/{}/files/{}/revisions/small", "FilesApiClient.UploadSmallRevisionAsync")]:
    add("sdk-cs", mth, pth, w)
json.dump(ref, open("/home/user/tools/ref.json", "w"), indent=1, sort_keys=True)
from collections import Counter
c = Counter()
for k, v in ref.items():
    for s in v: c[s] += 1
print(len(ref), c)
print(len([k for k in ref if " drive/" in k]), "drive routes;", len([k for k in ref if " drive/" in k and ("sdk-js" in ref[k] or "sdk-cs" in ref[k])]), "in sdk;", len([k for k in ref if " drive/" in k and "web" in ref[k]]), "in web")
