import os, re, sys, json
out=[]
for root in sys.argv[2:]:
    for dp,dn,fn in os.walk(root):
        if re.search(r"/(bin|obj|Tests?|[\w.]*Tests)(/|$)", dp): continue
        for f in fn:
            if not f.endswith(".cs"): continue
            p=os.path.join(dp,f); t=open(p,encoding="utf-8",errors="ignore").read()
            for m in re.finditer(r"\.(Get|Post|Put|Delete|Patch)Async\(\s*\$?\"([^\"]*)\"", t, re.S):
                # enclosing method name
                pre=t[:m.start()]
                mm=re.findall(r"(?:public|internal|private)\s+(?:static\s+)?(?:async\s+)?[\w<>\[\],\s?]+?\s+(\w+)\s*\(", pre)
                out.append(dict(method=m.group(1).upper(), path=m.group(2), file=os.path.relpath(p,root), cls=f[:-3], func=mm[-1] if mm else "?"))
            # other request styles
            for m in re.finditer(r"HttpMethod\.(Get|Post|Put|Delete|Patch)\s*,\s*\$?\"([^\"]*)\"", t):
                out.append(dict(method=m.group(1).upper(), path=m.group(2), file=os.path.relpath(p,root), cls=f[:-3], func="?"))
json.dump(out,open(sys.argv[1],"w"),indent=1)
for o in sorted(out,key=lambda o:(o["cls"],o["path"])): print(o["method"],o["path"],"|",o["cls"]+"."+o["func"])
print(len(out))
