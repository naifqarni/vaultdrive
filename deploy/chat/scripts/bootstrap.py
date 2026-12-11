#!/usr/bin/env python3
"""Creates the workspace on a fresh vaultdrive Chat server, once.

- @vaultdrive (a server-side bot, made through the shared-secret admin route; it
  has no password and cannot sign in through Element) owns the rooms.
- #vaultdrive is the workspace: a Matrix space.
- #general is its first channel: end-to-end encrypted, joinable by anyone on
  this server, listed in the space.

Synapse's auto_join_rooms then puts every person who signs in into both.
Safe to run again: it finds what exists and only adds what is missing.

Run inside the Synapse container (stdlib only):
  docker compose exec synapse python3 /scripts/bootstrap.py
Settings come from the environment: CHAT_HOST, REGISTRATION_SECRET,
SYNAPSE_URL (default http://localhost:8008).
"""
import hashlib, hmac, json, os, sys, urllib.error, urllib.parse, urllib.request

HOST = os.environ["CHAT_HOST"]
SECRET = os.environ["REGISTRATION_SECRET"].encode()
BASE = os.environ.get("SYNAPSE_URL", "http://localhost:8008").rstrip("/")
BOT = os.environ.get("CHAT_BOT", "vaultdrive")
WORKSPACE = os.environ.get("CHAT_WORKSPACE_NAME", "vaultdrive")


def call(method, path, body=None, token=None, ok=(200,)):
    req = urllib.request.Request(BASE + path, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    data = json.dumps(body).encode() if body is not None else None
    try:
        with urllib.request.urlopen(req, data) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        payload = json.loads(e.read() or b"{}")
        if e.code in ok:
            return e.code, payload
        sys.exit(f"{method} {path}: {e.code} {payload}")


TOKEN_FILE = os.environ.get("CHAT_BOT_TOKEN_FILE", "/data/bot-token")


def bot_token():
    """Registers the bot as a server admin the first time and keeps its token.

    People cannot sign in with a password on this server, so the token from the
    shared-secret registration is the bot's only way in; it is kept in
    /data/bot-token (mode 600) for later runs and for the org sync job.
    """
    if os.path.exists(TOKEN_FILE):
        token = open(TOKEN_FILE).read().strip()
        status, _ = call("GET", "/_matrix/client/v3/account/whoami", token=token, ok=(200, 401))
        if status == 200:
            return token
    _, n = call("GET", "/_synapse/admin/v1/register")
    nonce = n["nonce"]
    password = os.urandom(24).hex()  # never used: password sign-in is off
    mac = hmac.new(SECRET, digestmod=hashlib.sha1)
    mac.update(b"\x00".join([nonce.encode(), BOT.encode(), password.encode(), b"admin"]))
    status, r = call(
        "POST",
        "/_synapse/admin/v1/register",
        {"nonce": nonce, "username": BOT, "displayname": "vaultdrive", "password": password, "admin": True, "mac": mac.hexdigest()},
        ok=(200, 400),
    )
    if status != 200:
        sys.exit(f"register bot: {r} (if the bot exists but {TOKEN_FILE} is lost, "
                 "deactivate it with the admin API or set CHAT_BOT to a new name)")
    fd = os.open(TOKEN_FILE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(r["access_token"])
    return r["access_token"]


def room_for(alias, token):
    status, r = call("GET", "/_matrix/client/v3/directory/room/" + urllib.parse.quote(alias), token=token, ok=(200, 404))
    return r["room_id"] if status == 200 else None


def main():
    token = bot_token()
    space_alias, general_alias = f"#vaultdrive:{HOST}", f"#general:{HOST}"
    space = room_for(space_alias, token)
    if not space:
        _, r = call("POST", "/_matrix/client/v3/createRoom", {
            "name": WORKSPACE,
            "topic": "Your organization's workspace",
            "room_alias_name": "vaultdrive",
            "preset": "public_chat",
            "visibility": "private",
            "creation_content": {"type": "m.space"},
            "power_level_content_override": {"events_default": 100, "invite": 0},
        }, token=token)
        space = r["room_id"]
        print("created space", space)
    general = room_for(general_alias, token)
    if not general:
        _, r = call("POST", "/_matrix/client/v3/createRoom", {
            "name": "general",
            "topic": "Company-wide announcements and work-based matters",
            "room_alias_name": "general",
            "preset": "public_chat",
            "visibility": "private",
            "initial_state": [
                {"type": "m.room.encryption", "state_key": "", "content": {"algorithm": "m.megolm.v1.aes-sha2"}},
                {"type": "m.room.history_visibility", "state_key": "", "content": {"history_visibility": "shared"}},
                {"type": "m.space.parent", "state_key": space, "content": {"via": [HOST], "canonical": True}},
            ],
        }, token=token)
        general = r["room_id"]
        print("created #general", general)
    call("PUT", f"/_matrix/client/v3/rooms/{urllib.parse.quote(space)}/state/m.space.child/{urllib.parse.quote(general)}",
         {"via": [HOST], "suggested": True, "order": "a"}, token=token)
    set_avatar(space, token)
    print("workspace ready:", space_alias, general_alias)


def set_avatar(room, token):
    """Gives the workspace space the vaultdrive Chat logo, once."""
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "space-avatar.png")
    status, cur = call("GET", f"/_matrix/client/v3/rooms/{urllib.parse.quote(room)}/state/m.room.avatar", token=token, ok=(200, 404))
    if status == 200 and cur.get("url") or not os.path.exists(path):
        return
    req = urllib.request.Request(BASE + "/_matrix/media/v3/upload?filename=vaultdrive.png", method="POST", data=open(path, "rb").read())
    req.add_header("Content-Type", "image/png")
    req.add_header("Authorization", "Bearer " + token)
    with urllib.request.urlopen(req) as r:
        uri = json.loads(r.read())["content_uri"]
    call("PUT", f"/_matrix/client/v3/rooms/{urllib.parse.quote(room)}/state/m.room.avatar", {"url": uri}, token=token)


if __name__ == "__main__":
    main()
