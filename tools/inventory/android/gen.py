#!/usr/bin/env python3
import json, re, os, collections
T="/home/user/tools"; OUT="/home/user/endtoenddrive/docs/inventory"
eps=json.load(open(T+"/eps.json"))
def key(m,p):
    p=p.split("?")[0].strip("/")
    p=re.sub(r"\{[^}]*\}","{}",p)
    return m.upper()+" /"+p.lower()
def readinv(f):
    s=set()
    for l in open(f):
        l=l.strip()
        if l and not l.startswith("#"):
            m,p=l.split(None,1); s.add(key(m,p))
    return s
inv_drive=readinv(OUT+"/drive-api.txt"); inv_acc=readinv(OUT+"/account-api.txt"); inv=inv_drive|inv_acc
ref=json.load(open(T+"/ref.json"))
ref2={}
for k,v in ref.items():
    m,p=k.split(" ",1); p=re.sub(r"(?<=[a-z])\{\}$","",p)
    ref2.setdefault(key(m,p),set()).update(v.keys())
def where(k):
    s=ref2.get(k,set()); out=[]
    if "sdk-cs" in s or "sdk-js" in s: out.append("SDK code")
    if "web" in s: out.append("web code")
    return ", ".join(out)

# ---------- field rendering ----------
BUILTIN={"List","Map","String","Int","Long","Boolean","Double","Float","Set","Any","Unit","JsonElement","JsonObject","Response","ResponseBody","RequestBody","Array","ByteArray","Collection"}
def tname(t):
    for n in re.findall(r"[A-Z]\w+",t or ""):
        if n not in BUILTIN: return n
    return None
def size(ch): return sum(1+size(c["children"]) for c in ch or [])
sig_count=collections.Counter(); sig_name={}; sig_tree={}
def scan(ch,typ,top=False):
    if not ch: return
    s=json.dumps(ch,sort_keys=True)
    if not top:
        sig_count[s]+=1; sig_name.setdefault(s,tname(typ)); sig_tree[s]=ch
    for c in ch: scan(c["children"],c["type"])
SKIP_IF={"CoreExampleApi","MailSettingsApi","MailMessageApi","MetricsApi","FeatureFlagsApi","EventApi","NotificationApi","DnsOverHttpsRetrofitApi","HttpSdkApi","PaymentsUfcApi"}
use=[e for e in eps if e["iface"] not in SKIP_IF]
for e in use:
    scan(e["body_fields"],e["body"],True); scan(e["ret_fields"],e["ret"],True)
shared={s for s,c in sig_count.items() if c>1 and size(sig_tree[s])>=8 and sig_name[s]}
shared_names={}
for s in sorted(shared,key=lambda s:(sig_name[s],s)):
    n=sig_name[s]; base=n; i=2
    while n in shared_names.values(): n=f"{base}#{i}"; i+=1
    shared_names[s]=n
def short(t):
    t=t.replace("?","")
    m={"String":"str","Long":"int","Int":"int","Boolean":"bool","Double":"num","Float":"num"}
    return m.get(t)
def render(ch,expand_shared=True,depth=0):
    parts=[]
    for c in ch or []:
        n=c["name"]+("?" if c["optional"] else "")
        lst="[]" if re.match(r"^(List|Set|Array|Collection)<",c["type"]) else ""
        mp=c["type"].startswith("Map<")
        if c["children"]:
            s=json.dumps(c["children"],sort_keys=True)
            if s in shared_names: parts.append(f"{n}: →{shared_names[s]}{lst}")
            else: parts.append(f"{n}: "+("map of " if mp else "")+"{"+render(c["children"],True,depth+1)+"}"+lst)
        else:
            inner=re.sub(r"^(List|Set|Array|Collection)<(.*)>\??$",r"\2",c["type"])
            st=short(inner) or (("map" if mp else inner.replace("?","")))
            parts.append(f"{n}: {st}{lst}")
    return ", ".join(parts)
def fields(ch,typ):
    if ch is None:
        if not typ: return "–"
        if typ in ("Unit","Response"): return "none read"
        return f"`{typ}` (raw)"
    s=json.dumps(ch,sort_keys=True)
    return "`"+render(ch).replace("|","\\|")+"`"

# ---------- feature text ----------
F={
"UserInvitationApi.getInvitations":"Shared with me: list pending invitations",
"UserInvitationApi.getInvitation":"Shared with me: load one invitation",
"UserInvitationApi.acceptInvitation":"Accept a share invitation (sends session key signature)",
"UserInvitationApi.rejectInvitation":"Decline a share invitation",
"SharedApi.getSharedWithMeListings":"Shared with me tab listing",
"SharedApi.getSharedByMeListings":"Shared by me tab listing",
"ShareInvitationApi.getInvitations":"Manage access: list invited Proton users",
"ShareInvitationApi.postInvitation":"Invite a Proton user to a share",
"ShareInvitationApi.updateInvitation":"Change permissions of a pending invitation",
"ShareInvitationApi.deleteInvitation":"Cancel a pending invitation",
"ShareInvitationApi.sendEmail":"Resend invitation email",
"ShareExternalInvitationApi.getExternalInvitations":"Manage access: list invited non-Proton emails",
"ShareExternalInvitationApi.postExternalInvitation":"Invite a non-Proton email",
"ShareExternalInvitationApi.updateExternalInvitation":"Change permissions of an external invitation",
"ShareExternalInvitationApi.deleteExternalInvitation":"Cancel an external invitation",
"ShareExternalInvitationApi.sendExternalEmail":"Resend external invitation email",
"ShareMemberApi.getMembers":"Manage access: list members",
"ShareMemberApi.updateMember":"Change a member's permissions",
"ShareMemberApi.deleteMember":"Remove a member, or leave a share (legacy path)",
"ShareApi.getShares":"Bootstrap: list the user's shares (main, photos, devices)",
"ShareApi.getShareBootstrap":"Load a share with its key, passphrase and memberships",
"ShareApi.createShare":"Create a share for a file or folder before sharing it",
"ShareApi.deleteShare":"Stop sharing (delete share)",
"ShareApi.setEditorsCanShare":"Toggle whether editors may re-share",
"ShareApi.getUnmigratedShares":"Key migration: find shares still encrypted to the address key only",
"ShareApi.updateUnmigratedShares":"Key migration: upload passphrase node key packets",
"DocumentApi.createDocument":"Create a new Proton Docs document or sheet",
"PhotoApi.createPhotoShareWithRootLink":"Create the photos share and root (legacy photos setup)",
"PhotoApi.getPhotoListings":"Photos timeline listing, also filtered by tag",
"PhotoApi.findDuplicates":"Camera backup: de-duplicate by name hash and content hash",
"PhotoApi.createAlbum":"Create album","PhotoApi.updateAlbum":"Rename album or set cover",
"PhotoApi.getAlbumListings":"List own albums","PhotoApi.getAlbumSharedWithMeListings":"List albums shared with me",
"PhotoApi.getAlbumPhotoListings":"List photos inside an album","PhotoApi.addToAlbum":"Add photos to an album",
"PhotoApi.removeFromAlbum":"Remove photos from an album","PhotoApi.deleteAlbum":"Delete album",
"PhotoApi.addFavorite":"Mark photo as favorite (legacy path)","PhotoApi.addTags":"Add photo tags (legacy path)",
"PhotoApi.deleteTags":"Remove photo tags (legacy path)","PhotoApi.getTagsMigrationStatus":"Photo tags migration status",
"PhotoApi.postTagsMigrationStatus":"Photo tags migration progress report",
"LinkApi.getLink":"Fetch one link's metadata","LinkApi.checkAvailableHashes":"Name conflict check before upload, move or create (legacy path)",
"LinkApi.moveLink":"Move a file or folder (legacy path)","LinkApi.renameLink":"Rename (legacy path)",
"LinkApi.getLinks":"Batch metadata fetch after events and listings","LinkApi.moveMultipleLinks":"Move several items (legacy path)",
"LinkApi.transferMultipleLinks":"Move photos between volumes or into albums","LinkApi.copyLink":"Copy a file, save a shared photo to own timeline",
"DataApi.pingActiveUser":"Active user ping every 6 hours",
"VolumeApi.getVolumes":"Bootstrap: list volumes","VolumeApi.getVolume":"Load a volume, quota",
"VolumeApi.createVolume":"First run: create main volume, share and root folder",
"VolumeApi.getShareTrashes":"Trash listing","VolumeApi.getShareUrls":"List all public links of a volume",
"VolumeApi.emptyTrash":"Empty trash (legacy path)","VolumeApi.createPhotoVolume":"First run of Photos: create the photos volume",
"FolderApi.getFolderChildren":"Folder listing","FolderApi.createFolder":"Create folder (legacy path)",
"FolderApi.deleteFolderChildren":"Delete drafts and children permanently",
"DriveTrashApi.sendToTrash":"Move to trash (legacy path)","DriveTrashApi.restoreFromTrash":"Restore from trash (legacy path)",
"DriveTrashApi.deleteItemsFromTrash":"Delete permanently from trash (legacy path)",
"DeviceApi.getDevices":"Computers tab (legacy path)","DeviceApi.updateDevice":"Rename a computer (legacy path)","DeviceApi.deleteDevice":"Remove a computer",
"ShareUrlApi.getAllShareUrls":"List public links of a share","ShareUrlApi.createShareUrl":"Create a public link",
"ShareUrlApi.updateShareUrl":"Change public link password, expiry or permissions (four request shapes)",
"ShareUrlApi.deleteShareUrl":"Delete a public link","ShareUrlApi.deleteShareUrls":"Declared as bulk delete of public links, but posts to the create path. Looks like an upstream bug; expect `drive/shares/{id}/urls/delete_multiple` semantics",
"EntitlementsApi.getEntitlements":"Plan entitlements (upload limits, feature gating)",
"VerifierApi.getVerificationData":"Upload block verification code (legacy verifier module)",
}
SDKFLAG={"LinkApi.checkAvailableHashes":"DriveAndroidSDKAvailableName","FolderApi.createFolder":"DriveAndroidSDKCreateFolder",
"LinkApi.moveLink":"DriveAndroidSDKMove","LinkApi.renameLink":"DriveAndroidSDKMove","LinkApi.moveMultipleLinks":"DriveAndroidSDKMove",
"DriveTrashApi.sendToTrash":"DriveAndroidSDKTrashNode","DriveTrashApi.restoreFromTrash":"DriveAndroidSDKTrashOperations",
"DriveTrashApi.deleteItemsFromTrash":"DriveAndroidSDKTrashOperations","VolumeApi.emptyTrash":"DriveAndroidSDKTrashOperations",
"DeviceApi.getDevices":"DriveAndroidSDKDevices","DeviceApi.updateDevice":"DriveAndroidSDKDevices",
"ShareMemberApi.deleteMember":"DriveAndroidSDKLeaveSharedNode","PhotoApi.addFavorite":"DriveAndroidSDKUpdatePhotos",
"PhotoApi.addTags":"DriveAndroidSDKUpdatePhotos","PhotoApi.deleteTags":"DriveAndroidSDKUpdatePhotos"}
CORE_F={"AuthenticationApi":"Sign in, sessions, 2FA, SSO, session fork (auth module)","AuthDeviceApi":"SSO device approval (auth module)",
"UserApi":"User profile, sign up, password scope unlock (user module)","AddressApi":"Addresses and address keys (user module)","DomainApi":"Sign up: available domains",
"KeyApi":"Key salts, public keys of other users, key setup and password change (key module)","KeyTransparencyApi":"Key transparency audit of public keys",
"UserSettingsApi":"Account settings, recovery, password change","OrganizationApi":"Organization info, keys and logo",
"FeaturesApi":"Feature flags: Unleash toggles and legacy core features","EventApi":"Event loop","LabelApi":"Labels (bundled; no Drive screen found using it)",
"ContactApi":"Contacts for share-invite autocomplete","PushApi":"Push records (account recovery notifications)","NotificationApi":"Notifications",
"ObservabilityApi":"Metrics (observability)","TelemetryApi":"Telemetry events","ReportApi":"Bug report form",
"PaymentsApi":"Payments: tokens, methods, status","PlansApi":"Plans and subscription","AccountRecoveryApi":"Account recovery (password reset grace period)",
"PasswordPolicyApi":"Password policy for sign up and change","BaseRetrofitApi":"Connectivity ping"}
def human(fn): return re.sub(r"([a-z])([A-Z])",r"\1 \2",fn).lower()

# ---------- records ----------
recs=[]  # dict(group, method, path, func, feature, query, headers, req, resp, note)
for e in use:
    path="/"+e["path"].strip("/")
    grp="drive" if e["tag"]=="drive" else "core"
    fq=e["iface"]+"."+e["func"]
    feat=F.get(fq) if grp=="drive" else human(e["func"])
    note=[]
    if fq in SDKFLAG: note.append(f"replaced by SDK when flag `{SDKFLAG[fq]}` is on")
    if e["static_headers"]: note.append("headers: "+"; ".join(e["static_headers"]))
    if e["flags"]: note.append(", ".join(e["flags"]))
    q=", ".join(f"{x['name']}" + ("?" if x["type"].endswith("?") else "") for x in e["query"])
    recs.append(dict(group=grp,iface=e["iface"],method=e["method"],path=path,func=fq,feature=feat or human(e["func"]),query=q,
        req=fields(e["body_fields"],e["body"]) if e["body"] else ("multipart: "+", ".join(p["name"] for p in e["parts"]) if e["parts"] else "–"),
        resp=fields(e["ret_fields"],e["ret"]),note="; ".join(note),file=e["file"]))
EV=[("GET","/drive/volumes/{volumeID}/events/latest","Volume event loop: get starting cursor","–","`Code, EventID`"),
    ("GET","/drive/volumes/{volumeID}/events/{eventID}","Volume event loop: poll changes (own volumes continuously, shared volumes at most every 10 min)","–","`Code, EventID, Refresh: int, More: int, Events[]: {EventType: 0 delete \\| 1 create \\| 2 update content \\| 3 update metadata, Link: →LinkDto (delete: {LinkID}), ContextShareID?, Data?: {DeletedUrlID[]?, ExternalInvitationSignup?}}`"),
    ("GET","/core/v4/events/latest","Account event loop: starting cursor","–","`Code, EventID`"),
    ("GET","/core/v5/events/{eventID}","Account event loop: user, addresses, settings, contacts, labels, pushes, notifications, DriveShareRefresh","–","`Code, EventID, Refresh, More, User?, UserSettings?, Addresses[]?, Contacts[]?, ContactEmails[]?, Labels[]?, Pushes[]?, Notifications[]?, DriveShareRefresh?: {Action}, UsedSpace?, UsedBaseSpace?, UsedDriveSpace?`")]
for m,p,f,q,r in EV:
    recs.append(dict(group="events",iface="EventApi",method=m,path=p,func="EventApi (core event-manager), endpoint built at runtime",feature=f,query="",req="–",resp=r,note="",file="event-manager"))
SDK=[
("POST","/drive/v2/volumes/{volumeID}/files","uploader","Upload: create file draft"),
("POST","/drive/v2/volumes/{volumeID}/files/small","uploader","Upload: single-request small file (multipart Metadata, ContentBlock, ThumbnailBlockType_N)"),
("POST","/drive/v2/volumes/{volumeID}/files/{linkID}/revisions","uploader","Upload: new revision draft when replacing"),
("POST","/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/small","uploader","Upload: small revision in one request"),
("POST","/drive/blocks","uploader","Upload: request block and thumbnail upload URLs and tokens"),
("GET","/drive/v2/volumes/{volumeID}/links/{linkID}/revisions/{revisionID}/verification","uploader","Upload: verification code XORed with each encrypted block"),
("PUT","/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}","uploader","Upload: commit revision (manifest signature, block list, XAttr, photo data)"),
("DELETE","/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}","uploader","Upload: discard failed revision draft"),
("POST","/drive/v2/volumes/{volumeID}/delete_multiple","uploader","Upload: delete abandoned file draft"),
("GET","/drive/v2/volumes/{volumeID}/files/{linkID}/revisions/{revisionID}","downloader, uploader","Download: revision with paged block URLs (FromBlockIndex, PageSize, NoBlockUrls); also resume check on upload"),
("POST","/drive/volumes/{volumeID}/thumbnails","enumerateThumbnails","Thumbnails: resolve thumbnail IDs to download URLs"),
("POST","/drive/v2/volumes/{volumeID}/links","getNode and every op needing keys","Node details and key material for parents"),
("POST","/drive/photos/volumes/{volumeID}/links","getNode on the photos client","Photo node details"),
("POST","/drive/v2/volumes/{volumeID}/links/{linkID}/checkAvailableHashes","getAvailableName","Name conflict resolution"),
("POST","/drive/v2/volumes/{volumeID}/folders","createFolder","Create folder"),
("PUT","/drive/volumes/{volumeID}/links/move-multiple","moveNodes","Move and rename (Android renames through moveNodes with a target name)"),
("POST","/drive/v2/volumes/{volumeID}/trash_multiple","trashNodes","Move to trash"),
("PUT","/drive/v2/volumes/{volumeID}/trash/restore_multiple","restoreNodes","Restore from trash"),
("POST","/drive/v2/volumes/{volumeID}/trash/delete_multiple","deleteNodes","Delete permanently"),
("DELETE","/drive/volumes/{volumeID}/trash","emptyTrash","Empty trash"),
("GET","/drive/devices","enumerateDevices","Computers tab"),
("PUT","/drive/devices/{deviceID}","renameDevice","Rename computer: clear legacy device name"),
("PUT","/drive/v2/volumes/{volumeID}/links/{linkID}/rename","renameDevice","Rename computer: rename its root folder"),
("POST","/drive/photos/volumes/{volumeID}/links/{linkID}/favorite","updatePhotos","Favorite a photo"),
("POST","/drive/photos/volumes/{volumeID}/links/{linkID}/tags","updatePhotos","Add photo tags"),
("DELETE","/drive/photos/volumes/{volumeID}/links/{linkID}/tags","updatePhotos","Remove photo tags"),
("POST","/drive/recently-accessed-items","reportRecentlyAccessed","Recents: report opened files (flag DriveMobileRecentlyAccessed)"),
("POST","/drive/photos/recently-accessed-items","reportRecentlyAccessed on the photos client","Recents: report opened photos"),
("DELETE","/drive/v2/shares/{shareID}/members/{memberID}","leaveSharedNode","Leave a shared item"),
("GET","/drive/shares/{shareID}","internal key resolution","Share key and passphrase for decrypting a tree"),
("GET","/drive/volumes/{volumeID}/links/{linkID}/context","internal key resolution","Find the share that gives access to a node"),
("GET","/drive/v2/shares/my-files","internal key resolution","Main share bootstrap"),
("GET","/drive/v2/shares/photos","internal key resolution on the photos client","Photos share bootstrap"),
("POST","/drive/volumes/{volumeID}/photos/duplicates","photos uploader","Photo upload de-duplication"),
]
for m,p,op,f in SDK:
    recs.append(dict(group="sdk",iface="SDK",method=m,path=p,func=op,feature=f,query="",req="see SDK inventory",resp="see SDK inventory",note="",file="sdk"))
for r in recs:
    r["key"]=key(r["method"],r["path"]); r["inv"]=r["key"] in inv; r["code"]=where(r["key"])

def uniq(g): return {r["key"] for r in recs if r["group"] in g}
ALL=uniq({"drive","events","sdk","core"})
D=uniq({"drive"}); S=uniq({"sdk"}); E=uniq({"events"}); C=uniq({"core"})
drive_side={k for k in ALL if k.split(" ")[1].startswith("/drive/")}
acct_side=ALL-drive_side
def cnt(s): return len(s), len(s&inv)
# machine readable
best={}
for r in recs: best.setdefault(r["key"], r["method"]+" "+r["path"])
with open(OUT+"/android-api.txt","w") as f:
    for k in sorted(best, key=lambda k:(k.split(" ")[1],k.split(" ")[0])): f.write(best[k]+"\n")

L=[]; A=L.append
A("# Android client API inventory\n")
A("Every backend call made by the open-source Proton Drive Android app, extracted from source. Machine-readable route list: [android-api.txt](android-api.txt).\n")
A("## Sources and method\n")
A("| Source | Revision | What it gives |\n|---|---|---|")
A("| [ProtonDriveApps/android-drive](https://github.com/ProtonDriveApps/android-drive) | `51fa6fe` (tag 3.4.0, 2026-11-27) | Drive Retrofit interfaces, SDK bridge, network config |")
A("| [ProtonMail/protoncore_android](https://github.com/ProtonMail/protoncore_android) | `1b87f94` (36.3.1) | Account, auth, keys, events, payments, flags. The app pins 36.8.1, which is not published on GitHub yet, so 36.8.1 may have a few routes more or less |")
A("| [ProtonDriveApps/sdk](https://github.com/ProtonDriveApps/sdk) | `f62d643` (2026-12-02) | Routes behind the SDK operations the app calls. The app ships the binary `drive-sdk 0.33.0-rust` |\n")
A("How it was produced: a script parsed every Retrofit interface (`@GET/@POST/@PUT/@DELETE/@HTTP`) and resolved each request and response class down to its `@SerialName` JSON fields, recursively. Nothing in the tables of sections 3 and 6 was typed by hand except the Feature column. Sections 4 and 5 were traced by reading call sites. No traffic was captured from a running app, so runtime-only behaviour (redirects, server-driven URLs) is not verified.\n")
A("Field notation: `Name?` is optional or nullable, `[]` is an array, `→Type` points to section 9 (shared types). `str`, `int`, `bool`, `num` are JSON scalars. Every JSON response also carries `Code` (1000 = success, 1001 = multi-status with per-item codes).\n")
A("## 1. Coverage numbers\n")
A("Counted as unique `METHOD path` routes, path parameters ignored. \"In inventory\" means the route is in `drive-api.txt` or `account-api.txt` (211 routes).\n")
A("| Group | Unique routes | In inventory | Not in inventory |\n|---|---:|---:|---:|")
rows=[("Drive routes called directly (section 3)",D),("Drive and account event polling (section 4)",E),("Drive routes reached through the SDK (section 5)",S),("Account, auth, keys, payments and other non-Drive routes (section 6)",C)]
for n,s in rows:
    a,b=cnt(s); A(f"| {n} | {a} | {b} | {a-b} |")
a,b=cnt(ALL); A(f"| **All Android routes (deduplicated)** | **{a}** | **{b}** | **{a-b}** |")
a,b=cnt(drive_side); A(f"| of which under `/drive/` | {a} | {b} | {a-b} |")
a,b=cnt(acct_side); A(f"| of which outside `/drive/` | {a} | {b} | {a-b} |\n")
A(f"The Drive inventory has {len(inv_drive)} routes; Android uses {len(drive_side&inv_drive)} of them ({100*len(drive_side&inv_drive)//len(inv_drive)}%). The account inventory has {len(inv_acc)} routes; Android uses {len(acct_side&inv_acc)} of them.\n")
A("One naming difference matters for the server: Android signs in through `/auth/v4`, `/auth/v4/info`, `/auth/v4/2fa`, `/auth/v4/modulus` and `/auth/v4/scopes`, while `account-api.txt` lists the same operations under `/core/v4/auth...`. The server needs both spellings.\n")
A("Not counted as routes: block and thumbnail transfer URLs returned by the server (section 5), the closed-source payments library (section 7), DNS-over-HTTPS lookups and web views (section 2).\n")

A("## 2. Pointing the app at a custom server\n")
A("""### Hosts

| What | Value in production build | Where it is set |
|---|---|---|
| API base URL | `https://drive-api.proton.me` (`apiPrefix = "drive-api"`, `host = "proton.me"`) | `app/build.gradle.kts` `protonEnvironment { }`; read through `EnvironmentConfiguration.baseUrl` and `ConfigurationProvider.baseUrl` |
| All API paths | relative to the base URL with no extra prefix: `/drive/...`, `/core/v4/...`, `/auth/v4/...`, `/payments/...` | Retrofit interfaces |
| SDK base URL | same base URL plus `/`; the SDK appends `drive/` itself | `AppProtonDriveClientProvider`, `AppProtonPhotosClientProvider` |
| Human verification web view | `https://verify.<host>` | core `hv3Host` |
| Proton Docs web view | `https://docs.<host>`, with session fork via `https://account.<host>` | `GetProtonDocumentUriStringImpl`, `ProtonDocumentPreview` |
| Public link URLs shown to users | `https://drive.<host>/urls/<token>#<password>` | `DriveUrlBuilderImpl` |
| Android App Links | `proton.me` asset links | `setAssetLinksResValue("proton.me")` |
| DNS over HTTPS fallback | `dns11.quad9.net`, `dns.google` | core `Constants.DOH_PROVIDERS_URLS`. Disabled in Drive: `DriveApiClient.shouldUseDoh()` returns false |
| Crash reporting | Sentry DSN from build env `DRIVE_SENTRY_DSN`, `ACCOUNT_SENTRY_DSN` | empty in a source build |
| Metric schema IDs | `https://proton.me/drive_*.schema.json` | names only, never fetched |

The simplest way to retarget: build the `dev` flavor with `HOST=<your domain>` in `private.properties`. The app then calls `https://drive-api.<your domain>`. A host starting with `10.0.2.2` switches to plain `http://<host>` (emulator loopback). Debug builds also have a settings screen that changes host and base URL at runtime (`DebugSettings`). So the server must answer on a `drive-api.` subdomain, or the build must set `baseUrl` explicitly.

### Certificate pinning

- Pins are applied only when the flavor is `prod` (`NetworkModule.provideCertificatePins`). `dev`, `alpha` and `beta` flavors return an empty pin list, which disables pinning.
- Production pins are SPKI SHA-256 hashes for the Proton API hosts (`drtmcR2k…`, `YRGlaY0j…`, `AfMENBVv…`, `CT56BhOT…`, `35Dx28/u…`, `qYIukVc6…`) plus four leaf pins for alternative routing (`EU6TS9MO…`, `iKPIHPnD…`, `MSlVrBCd…`, `C2UxW0T1…`), all in core `network/data/di/Constants.kt`.
- For a custom server either use a non-prod flavor, or replace `Constants.DEFAULT_SPKI_PINS` with the SPKI hash of your own certificate chain. A normal publicly trusted certificate is enough once pinning is off. For plain HTTP the Android network security config must allow cleartext.

### Headers on every request

Added by core `ProtonApiBackend`:

| Header | Value | Server must |
|---|---|---|
| `x-pm-appversion` | `android-drive@3.4.0` (`-dev+<git>`, `-alpha.NN`, `-beta` suffixes per flavor) | accept it. Answering code 5003 or 5005 forces an update screen |
| `x-pm-uid` | session UID | identify the session |
| `Authorization` | `Bearer <access token>` | validate; HTTP 401 triggers `POST /auth/v4/refresh` |
| `x-pm-locale` | device language | ignore or localise errors |
| `User-Agent` | `ProtonDrive/<version> (Android <release>; <brand> <model>)` | ignore |
| `Accept` | `application/vnd.protonmail.v1+json` unless the call sets another | answer JSON |
| `x-pm-human-verification-token`, `x-pm-human-verification-token-type` | after a code 9001 challenge | only if the server issues 9001 |
| `x-pm-dv` | device verification answer after code 9002 | only if the server issues 9002 |
| `x-pm-payment-info-token` | payments flows | optional |
| `X-atlas-secret` | only when a proxy token is built in (Proton test envs) | ignore |

Added by the SDK on its own calls: `x-pm-drive-sdk-version: <stack>@<version>` on every request, and `pm-storage-token: <token>` on block upload and download.

### Error and retry contract the app depends on

- Error body: `{"Code": int, "Error": "text", "Details": {...}}` with a 4xx or 5xx status. Codes the client reacts to: 1000 ok, 1001 multi, 2000/2001/2011/2501 validation and not-found, 2028 banned, 2032 feature disabled, 5003/5005 force update, 8002 wrong password, 9001 human verification, 9002 device verification, 9101/9102 re-authentication for locked and password scopes, 10002/10003 account deleted or disabled.
- HTTP 401 refreshes the session; a failed refresh logs the user out. HTTP 403 with missing scope opens the password prompt.
- HTTP 429 and 503 are retried honouring `Retry-After`; other calls retry up to 10 times (`maxApiAutoRetries`). SDK calls are not retried by the app; the SDK retries 429 and 5xx itself.
- Timeouts: write 90 s, no overall call timeout.
""")
A("## 3. Drive routes called directly\n")
A("Defined in the app's own Retrofit interfaces. \"Legacy path\" rows are still compiled in and used whenever the matching Unleash flag is off, so a compatible server needs both the legacy route and the SDK route.\n")
def table(rs):
    A("| Route | Feature | Query | Request body | Response | In inventory | Notes |\n|---|---|---|---|---|:-:|---|")
    for r in rs:
        inn="yes" if r["inv"] else ("**no**"+(f" ({r['code']})" if r["code"] else ""))
        A(f"| `{r['method']} {r['path']}` | {r['feature']} | {r['query'] or '–'} | {r['req']} | {r['resp']} | {inn} | {('`'+r['func']+'`') + ('; '+r['note'] if r['note'] else '')} |")
    A("")
by=collections.OrderedDict()
for r in recs:
    if r["group"]=="drive": by.setdefault(r["iface"],[]).append(r)
for i,rs in by.items():
    A(f"### {i}\n\n`{rs[0]['file']}`\n"); table(rs)
A("## 4. Event polling\n")
A("The app does not use the SDK for events. It uses the core event manager, which builds the URL at runtime as `<endpoint>/latest` and `<endpoint>/<eventID>`. For Drive the endpoint is `drive/volumes/{volumeID}/events` (the v1 volume events route; the SDK uses `drive/v2/volumes/{id}/events/{id}`). A per-share variant `drive/shares/{shareID}/events` exists in core but the Drive app only starts volume loops.\n")
table([r for r in recs if r["group"]=="events"])
A("## 5. Drive routes reached through the SDK\n")
A("""All file upload, file download and thumbnail traffic goes through `drive-sdk`. The SDK does not open its own connections: every request is handed back to the app through `CoreSdkHttpClient` and sent with the same OkHttp client, session, pins and headers as section 3 (`HttpSdkApi`, five generic methods taking a full URL and a header map). On Android the SDK also does not fetch user or address keys itself; the app supplies them through `CoreUserAddressResolver` and `DrivePublicAddressResolver`, which use the core routes in section 6.

SDK operations the app calls: `uploader` (files and photos), `downloader` (files and photos), `enumerateThumbnails`, `getNode`, `getAvailableName`, `createFolder`, `moveNodes`, `trashNodes`, `restoreNodes`, `deleteNodes`, `emptyTrash`, `enumerateDevices`, `renameDevice`, `updatePhotos`, `reportRecentlyAccessed`, `leaveSharedNode`. Upload and download are SDK-only. The others are behind `DriveAndroidSDK*` Unleash flags with the legacy route from section 3 as fallback.

The route mapping below was traced in the public C# SDK source, which is newer than the 0.33.0 binary in the app, so treat it as the expected set. Request and response fields are the SDK's and are covered by the SDK inventory.
""")
A("| Route | SDK operation | Feature | In inventory |\n|---|---|---|:-:|")
for r in recs:
    if r["group"]=="sdk": A(f"| `{r['method']} {r['path']}` | {r['func']} | {r['feature']} | {'yes' if r['inv'] else '**no**'} |")
A("""
Block transfer, not counted as routes because the URL comes from the server:

| Call | Details |
|---|---|
| `POST <BareURL from POST /drive/blocks>` | multipart form, one part named `Block` (filename `blob`, `application/octet-stream`), header `pm-storage-token`. Streamed, not buffered |
| `GET <block or thumbnail BareURL>` | header `pm-storage-token`, streamed response. The URL is whatever the revision or thumbnail response returns, so the server can keep it on the same host |
""")
A("## 6. Account, auth, keys, payments and other non-Drive routes\n")
A("From the Proton core modules the app bundles (`libs.bundles.core`). These are compiled into the app; the app reaches most of them through core's own login, sign-up, settings and payment screens. Routes marked with a module only (no Drive screen) may never fire in normal use, but the first-run path needs at least: auth info, auth, 2FA, refresh, users, addresses, keys/salts, settings, feature flags, events, plus sign-up routes if accounts are created in-app.\n")
byc=collections.OrderedDict()
order=["AuthenticationApi","AuthDeviceApi","UserApi","AddressApi","DomainApi","KeyApi","KeyTransparencyApi","UserSettingsApi","OrganizationApi","FeaturesApi","ContactApi","LabelApi","PushApi","ObservabilityApi","TelemetryApi","ReportApi","PlansApi","PaymentsApi","AccountRecoveryApi","PasswordPolicyApi","BaseRetrofitApi"]
for r in recs:
    if r["group"]=="core": byc.setdefault(r["iface"],[]).append(r)
for i in order+[x for x in byc if x not in order]:
    if i not in byc: continue
    A(f"### {i}\n\n{CORE_F.get(i,'')}. `{byc[i][0]['file']}`\n"); table(byc[i])
A("""Also in core but without a usable route in the public source: `NotificationApi.getAllNotifications` is declared with the placeholder path `TBD`, so notifications arrive only through the account event loop.

## 7. Calls that cannot be listed from open source

| Call | Why | Impact on a custom server |
|---|---|---|
| `PaymentsUfcApi.get(url)` and `.post(url, body)` | The URL is supplied at runtime by the closed library `me.proton.android.payment:payment:1.2.0` (plus `payment-billing-google`, `payment-ui`). The app only provides the HTTP transport (`HttpCapabilityImpl`) | Upgrade and subscription screens will call unknown `/payments/...` routes. Returning errors there only breaks in-app purchase |
| Google Play Billing | Google service, not Proton API | none |
| Unleash flags | `GET /feature/v2/frontend` returns all toggles; the app reads about 30 `Drive*` flags, listed in `FeatureFlagId.kt` | The server chooses legacy or SDK paths per operation by turning `DriveAndroidSDK*` flags on or off. With an empty toggle list the app uses the legacy routes for those operations |

## 8. Crypto and protocol details

Everything is OpenPGP through gopenpgp (the repo carries a combined `gopenpgp-v2-v3` build); the SDK binary uses the Rust crypto build. The server never needs to decrypt, but it must store and return these values unchanged and enforce the same shapes.

| Item | Android behaviour |
|---|---|
| Node keys | New OpenPGP key per file, folder, share and volume root, generated with user ID `Drive key <no-reply@proton.me>`, locked with a random 32-byte passphrase (base64). The passphrase is encrypted to the parent node key (or share key, or address key for a share) and signed with the user's address key: `NodeKey`, `NodePassphrase`, `NodePassphraseSignature`, `SignatureAddress` |
| Names | Encrypted to the parent key and signed (`Name`, `NameSignatureEmail`). Lookup hash `Hash` = HMAC-SHA256(parent `NodeHashKey`, clear name), hex. Max name length 255 |
| Hash key | Each folder and album has a `NodeHashKey`, random, encrypted and signed with the node key |
| File content | `ContentKeyPacket` (session key encrypted to node key) with `ContentKeyPacketSignature`. Content split in 4 MiB blocks, each block encrypted with the session key and carrying an encrypted signature; each block is identified by the SHA-256 of its encrypted bytes; the revision commit carries a `ManifestSignature` over the block hashes. Block-level details now live in the SDK, see the SDK inventory |
| Upload verification | Verification code from the `/verification` route is XORed with the start of each encrypted block to produce the per-block `Verifier.Token`. Can be turned off with flag `DriveUploadVerificationDisabled` |
| Extended attributes | `XAttr` is an encrypted, signed JSON: `Common{ModificationTime, Size, BlockSizes[], Digests{SHA1}}`, `Media{Width, Height, Duration}`, `Location{Latitude, Longitude}`, `Camera{CaptureTime, Device, Orientation, SubjectCoordinates{Top, Left, Bottom, Right}}` |
| Thumbnails | Type 1 default: max 512x512, 64 KiB. Type 2 photo: max 1920x1920, 1 MiB. Encrypted like a content block. WebP behind flag `DriveThumbnailWebP` |
| Photos | `ContentHash` is an HMAC-SHA256 with the parent hash key over the content SHA-1 digest (`GetContentHash`). Duplicate check sends name hashes. Tags are integers |
| Public links | Random URL password: 12 chars (base64 of 9 random bytes), optionally followed by a custom password (`Flags` bit 0 = custom, bit 1 = random; max custom length 50; max expiry 90 days). The share session key is encrypted with a bcrypt-salted form of the password (`SharePassphraseKeyPacket`, `SharePasswordSalt`), the password itself is encrypted to the creator's address key (`Password`), and an SRP verifier is uploaded (`SRPVerifier`, `SRPModulusID`, `UrlPasswordSalt`). Needs `GET /auth/v4/modulus` returning a modulus signed by the key the client trusts |
| Invitations | The share session key is re-encrypted to the invitee's public key (`KeyPacket`) and signed with signature context `drive.share-member.inviter` (critical). Accepting signs with `drive.share-member.member`; external invitations use `drive.share-member.external-invitation` |
| Login | SRP-6a with the Proton modulus (`/auth/v4/info`, `/auth/v4`), bcrypt key salts from `/core/v4/keys/salts` to derive the mailbox passphrase that unlocks user keys, then address keys through tokens. The SRP modulus must carry a valid signature from the modulus key hardcoded in the crypto library; a custom server must reuse Proton's published signed moduli or the library must be rebuilt with another key |
| Key transparency | The core key-transparency module is bundled. When it runs the client expects `/kt/v1/*` and signed key lists. I did not trace what activates it in Drive; a custom server should plan either to keep it inactive or to serve those five routes |
| Paging constants | API page size 150, listing page size 500, block page size 50, batch size 100, album add/remove batch 10 |
| Parallelism | 4 uploads per volume, 4 blocks per upload, 4 downloads, 6 blocks per download |
| Session identity | Sessions are per user; the SDK gets a persistent client UID from the app |
""")
A("## 9. Shared types\n")
for s,n in sorted(shared_names.items(), key=lambda x:x[1]):
    A(f"**{n}**: `"+render(sig_tree[s]).replace("|","\\|")+"`\n")
A("## 10. Routes not in the SDK and web inventory\n")
missing=sorted(ALL-inv, key=lambda k:(k.split(" ")[1],k))
A(f"{len(missing)} of the {len(ALL)} Android routes are missing from `drive-api.txt` and `account-api.txt`. The last column says whether my own scan of the SDK source (C# and JS) or the web client source found the same route, which separates Android-only routes from routes the inventory simply has not picked up yet.\n")
A("| Route | Used for | Section | Also seen in |\n|---|---|---|---|")
first={}
for r in recs: first.setdefault(r["key"],r)
for k in missing:
    r=first[k]; sec={"drive":"3","events":"4","sdk":"5","core":"6"}[r["group"]]
    A(f"| `{r['method']} {r['path']}` | {r['feature']} | {sec} | {r['code'] or 'Android only'} |")
A("")
open(OUT+"/android.md","w").write("\n".join(L)+"\n")
print("ALL",cnt(ALL),"drive-side",cnt(drive_side),"acct",cnt(acct_side),"D",cnt(D),"E",cnt(E),"S",cnt(S),"C",cnt(C))
print("inv drive used",len(drive_side&inv_drive),"/",len(inv_drive),"shared types",sorted(shared_names.values()))
print("drive features missing:",[r["func"] for r in recs if r["group"]=="drive" and r["func"] not in F])
