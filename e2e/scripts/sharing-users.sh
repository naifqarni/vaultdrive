#!/usr/bin/env bash
# Adds the colleagues tests/sharing.spec.ts needs to a server started by start-server.sh:
# bob and carol, with alice's password, and puts the three in one organization ("Acme",
# alice its admin), as an organization admin would in the Account app. Run it before anyone
# of them signs in for the first time. With E2E_OUTSIDER set it also makes that user, the
# administrator of a second organization ("Globex"), for tests that check the two are kept
# apart (tests/shared-drives.spec.ts). Needs python3 (sqlite3 module); SQLite data dir only.
#   E2E_DATA (default /tmp/e2edata), E2E_USERNAME (alice), E2E_PASSWORD (correct horse battery),
#   E2E_VAULTDRIVE_BIN (default $E2E_DATA/vaultdrive)
set -euo pipefail
data="${E2E_DATA:-/tmp/e2edata}"
owner="${E2E_USERNAME:-alice}"
pass="${E2E_PASSWORD:-correct horse battery}"
bin="${E2E_VAULTDRIVE_BIN:-$data/vaultdrive}"
for u in "${E2E_SHARE_MEMBER:-bob}" "${E2E_SHARE_OTHER:-carol}" ${E2E_OUTSIDER:-}; do
  if [ ! -f "$data/.user-$u" ]; then
    VAULTDRIVE_PASSWORD="$pass" "$bin" user add -data "$data" -name "$u" -email "$u@example.test"
    touch "$data/.user-$u"
  fi
done
python3 - "$data/drive.db" "$owner" "${E2E_SHARE_MEMBER:-bob}" "${E2E_SHARE_OTHER:-carol}" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.execute("INSERT OR IGNORE INTO organizations(id,name,created) VALUES('org-e2e','Acme',1)")
for i, name in enumerate(sys.argv[2:]):
    (uid,) = db.execute("SELECT id FROM users WHERE name=?", (name,)).fetchone()
    if db.execute("SELECT 1 FROM org_members WHERE user_id=? AND org_id='org-e2e'", (uid,)).fetchone():
        continue
    db.execute("DELETE FROM org_members WHERE user_id=?", (uid,))
    db.execute("INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES(?,?,?,?,1,?,1)",
               ("m-" + name, "org-e2e", uid, 2 if i == 0 else 1, 1 if i == 0 else 0))
db.commit()
PY
if [ -n "${E2E_OUTSIDER:-}" ]; then
python3 - "$data/drive.db" "$E2E_OUTSIDER" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.execute("INSERT OR IGNORE INTO organizations(id,name,created) VALUES('org-e2e-2','Globex',1)")
(uid,) = db.execute("SELECT id FROM users WHERE name=?", (sys.argv[2],)).fetchone()
if not db.execute("SELECT 1 FROM org_members WHERE user_id=? AND org_id='org-e2e-2'", (uid,)).fetchone():
    db.execute("DELETE FROM org_members WHERE user_id=?", (uid,))
    db.execute("INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES(?,?,?,2,1,1,1)",
               ("m-" + sys.argv[2], "org-e2e-2", uid))
db.commit()
PY
fi
echo "${E2E_OUTSIDER:+E2E_OUTSIDER=$E2E_OUTSIDER }E2E_SHARE_MEMBER=${E2E_SHARE_MEMBER:-bob} E2E_SHARE_OTHER=${E2E_SHARE_OTHER:-carol} E2E_VAULTDRIVE_BIN=$bin E2E_DATA=$data"
