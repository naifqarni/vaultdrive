#!/usr/bin/env python3
"""Runs the vaultdrive_reach Synapse module against a real Synapse.

Starts a throwaway Synapse (SQLite, no federation) with the module loaded, and
a stand-in for Drive's POST /chat/v1/reach that knows two organizations:
alice and bob in one, carol in the other. Then checks, through the Matrix
client API, that people only reach who Drive lets them reach.

Needs the pinned Synapse in the Python that runs this (not part of `make test`):

    python3 -m venv /tmp/syn && /tmp/syn/bin/pip install matrix-synapse==1.167.0
    /tmp/syn/bin/python deploy/chat/e2e/reach-module-test.py
"""
import hashlib, hmac, json, os, subprocess, sys, tempfile, threading, time, urllib.error, urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
MODULES = os.path.join(HERE, "..", "synapse", "modules")
HOST, PORT, DRIVE_PORT = "chat.test", 18008, 18009
BASE = f"http://127.0.0.1:{PORT}"
TOKEN, SECRET = "reach-token", "registration-secret"
ORG = {"alice": "acme", "bob": "acme", "carol": "initech"}
drive = {"up": True, "asked": []}


class Drive(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
        if not drive["up"]:
            self.send_response(503)
            self.end_headers()
            return
        if self.path != "/chat/v1/reach" or self.headers.get("Authorization") != "Bearer " + TOKEN:
            self.send_response(401)
            self.end_headers()
            return
        local = lambda i: i[1:].split(":")[0]
        a, b = ORG.get(local(body["From"])), ORG.get(local(body["To"]))
        drive["asked"].append((local(body["From"]), local(body["To"])))
        out = json.dumps({"Code": 1000, "Allowed": a is not None and a == b}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)


def call(method, path, body=None, token=None):
    req = urllib.request.Request(BASE + path, method=method, data=json.dumps(body).encode() if body is not None else None)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")


def register(name, admin=False):
    _, n = call("GET", "/_synapse/admin/v1/register")
    mac = hmac.new(SECRET.encode(), digestmod=hashlib.sha1)
    mac.update(b"\x00".join([n["nonce"].encode(), name.encode(), b"password-" + name.encode(), b"admin" if admin else b"notadmin"]))
    status, r = call("POST", "/_synapse/admin/v1/register", {"nonce": n["nonce"], "username": name, "password": "password-" + name, "admin": admin, "mac": mac.hexdigest()})
    assert status == 200, r
    return r["access_token"]


failures = []


def check(what, ok, detail=""):
    print(("ok   " if ok else "FAIL ") + what + ("" if ok else "  " + str(detail)))
    if not ok:
        failures.append(what)


def main():
    work = tempfile.mkdtemp(prefix="reach-")
    cfg = os.path.join(work, "homeserver.yaml")
    with open(cfg, "w") as f:
        f.write(f"""
server_name: "{HOST}"
pid_file: {work}/hs.pid
signing_key_path: {work}/signing.key
media_store_path: {work}/media
report_stats: false
listeners:
  - port: {PORT}
    bind_addresses: ["127.0.0.1"]
    type: http
    tls: false
    resources:
      - names: [client]
database:
  name: sqlite3
  args: {{database: {work}/hs.db}}
log_config: {work}/log.yaml
federation_domain_whitelist: []
trusted_key_servers: []
enable_registration: false
registration_shared_secret: "{SECRET}"
macaroon_secret_key: "m"
form_secret: "f"
rc_message: {{per_second: 1000, burst_count: 1000}}
rc_registration: {{per_second: 1000, burst_count: 1000}}
rc_login: {{address: {{per_second: 1000, burst_count: 1000}}, account: {{per_second: 1000, burst_count: 1000}}}}
rc_joins: {{local: {{per_second: 1000, burst_count: 1000}}}}
rc_invites: {{per_room: {{per_second: 1000, burst_count: 1000}}, per_user: {{per_second: 1000, burst_count: 1000}}, per_issuer: {{per_second: 1000, burst_count: 1000}}}}
room_list_publication_rules:
  - action: deny
modules:
  - module: vaultdrive_reach.VaultdriveReach
    config:
      drive_url: "http://127.0.0.1:{DRIVE_PORT}"
      token: "{TOKEN}"
""")
    with open(os.path.join(work, "log.yaml"), "w") as f:
        f.write("version: 1\nformatters: {p: {format: '%(asctime)s %(name)s %(levelname)s %(message)s'}}\nhandlers: {file: {class: logging.FileHandler, formatter: p, filename: " + work + "/hs.log}}\nroot: {level: INFO, handlers: [file]}\ndisable_existing_loggers: false\n")
    env = dict(os.environ, PYTHONPATH=MODULES)
    subprocess.check_call([sys.executable, "-m", "synapse.app.homeserver", "-c", cfg, "--generate-keys"], env=env)
    threading.Thread(target=ThreadingHTTPServer(("127.0.0.1", DRIVE_PORT), Drive).serve_forever, daemon=True).start()
    hs = subprocess.Popen([sys.executable, "-m", "synapse.app.homeserver", "-c", cfg], env=env)
    try:
        for _ in range(120):
            try:
                if call("GET", "/_matrix/client/versions")[0] == 200:
                    break
            except Exception:
                pass
            if hs.poll() is not None:
                sys.exit("Synapse stopped: see " + work + "/hs.log")
            time.sleep(0.5)
        else:
            sys.exit("Synapse did not start: see " + work + "/hs.log")
        run()
    finally:
        hs.terminate()
        hs.wait(20)
    if failures:
        sys.exit("\n%d failed; Synapse log: %s/hs.log" % (len(failures), work))
    print("\nall passed")


def run():
    uid = lambda n: f"@{n}:{HOST}"
    bot = register("vaultdrive", admin=True)
    alice, bob, carol = register("alice"), register("bob"), register("carol")

    def room(token, **extra):
        status, r = call("POST", "/_matrix/client/v3/createRoom", dict({"preset": "private_chat"}, **extra), token)
        assert status == 200, r
        return r["room_id"]

    def members(token, room_id):
        _, r = call("GET", f"/_matrix/client/v3/rooms/{room_id}/members", token=token)
        return {e["state_key"]: e["content"]["membership"] for e in r.get("chunk", [])}

    invite = lambda token, room_id, who: call("POST", f"/_matrix/client/v3/rooms/{room_id}/invite", {"user_id": uid(who)}, token)
    join = lambda token, room_id: call("POST", f"/_matrix/client/v3/join/{room_id}", {}, token)

    # Invitations.
    r1 = room(alice)
    status, r = invite(alice, r1, "bob")
    check("a colleague can be invited", status == 200, r)
    check("the colleague can accept", join(bob, r1)[0] == 200)
    status, r = invite(alice, r1, "carol")
    check("someone of another organization cannot be invited", status == 403, (status, r))
    check("and is not in the room", uid("carol") not in members(alice, r1))
    status, r = invite(bob, r1, "carol")
    check("nor by another member of the room", status == 403, (status, r))

    # A direct message is a new room with an invitation.
    status, r = call("POST", "/_matrix/client/v3/createRoom", {"preset": "trusted_private_chat", "is_direct": True, "invite": [uid("carol")]}, alice)
    reached = status == 200 and uid("carol") in members(alice, r["room_id"])
    check("a direct message to another organization does not reach them", not reached, (status, r))
    _, sync = call("GET", "/_matrix/client/v3/sync?timeout=0", token=carol)
    check("they got no invitation at all", not sync.get("rooms", {}).get("invite"), sync.get("rooms"))
    status, r = call("POST", "/_matrix/client/v3/createRoom", {"preset": "trusted_private_chat", "is_direct": True, "invite": [uid("bob")]}, alice)
    check("a direct message to a colleague does", status == 200 and members(alice, r["room_id"]).get(uid("bob")) == "invite", (status, r))

    # A public room does not open a door between organizations.
    pub = room(alice, preset="public_chat")
    check("a colleague can join a public room", join(bob, pub)[0] == 200)
    status, r = join(carol, pub)
    check("another organization's person cannot", status == 403, (status, r))
    status, r = call("PUT", f"/_matrix/client/v3/directory/list/room/{pub}", {"visibility": "public"}, alice)
    check("a person cannot list a room in the server's directory", status == 403, (status, r))
    status, r = call("POST", "/_matrix/client/v3/createRoom", {"preset": "public_chat", "visibility": "public"}, alice)
    _, listed = call("GET", "/_matrix/client/v3/publicRooms", token=carol)
    check("nor make one that is listed: the directory stays empty", status == 200 and listed.get("chunk") == [], (status, listed))
    status, r2 = join(carol, r["room_id"])
    check("and such a room is still closed to another organization", status == 403, (status, r2))

    # Knocking (asking to join, with a reason the members read) is a door too.
    knockable = room(alice, initial_state=[{"type": "m.room.join_rules", "state_key": "", "content": {"join_rule": "knock"}}])
    status, r = call("POST", f"/_matrix/client/v3/knock/{knockable}", {"reason": "hi"}, carol)
    check("another organization's person cannot knock", status == 403, (status, r))
    check("and the room sees no knock", uid("carol") not in members(alice, knockable))
    status, r = call("POST", f"/_matrix/client/v3/knock/{knockable}", {"reason": "hi"}, bob)
    check("a colleague can knock", status == 200, (status, r))

    # Drive, through the admin bot, still arranges each organization's rooms.
    org = room(bot, name="general")
    for who in ("alice", "carol"):
        status, r = call("POST", f"/_synapse/admin/v1/join/{org}", {"user_id": uid(who)}, bot)
        check(f"the admin can join {who} to a room it made", status == 200, (status, r))
    status, r = invite(bot, org, "bob")
    check("the admin can invite anyone", status == 200, (status, r))

    # When Drive cannot be asked, nobody new is reached.
    # Answers are remembered per pair for a moment: this pair was not asked about yet.
    drive["up"] = False
    r3 = room(bob)
    status, r = invite(bob, r3, "alice")
    check("with Drive down an invitation is refused", status == 403, (status, r))
    drive["up"] = True
    status, r = invite(bob, r3, "alice")
    check("and goes through once Drive is back (a failure is not remembered)", status == 200, (status, r))
    check("Drive was asked with the chat server's token", ("alice", "bob") in drive["asked"] and ("alice", "carol") in drive["asked"], drive["asked"])


if __name__ == "__main__":
    main()
