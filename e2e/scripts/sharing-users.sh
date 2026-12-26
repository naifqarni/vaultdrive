#!/usr/bin/env bash
# Adds the colleagues tests/sharing.spec.ts needs to a server started by start-server.sh:
# bob and carol, with alice's password, and puts the three in one organization ("Acme",
# alice its admin), as an organization admin would in the Account app. Run it before anyone
# of them signs in for the first time. With E2E_OUTSIDER set it also makes that user, the
# administrator of a second organization ("Globex"), for tests that check the two are kept
# apart (tests/shared-drives.spec.ts). Needs psql and the server's database in VAULTDRIVE_DB.
#   E2E_DATA (default /tmp/e2edata), E2E_USERNAME (alice), E2E_PASSWORD (correct horse battery),
#   E2E_VAULTDRIVE_BIN (default $E2E_DATA/vaultdrive)
set -euo pipefail
data="${E2E_DATA:-/tmp/e2edata}"
owner="${E2E_USERNAME:-alice}"
pass="${E2E_PASSWORD:-correct horse battery}"
bin="${E2E_VAULTDRIVE_BIN:-$data/vaultdrive}"
db="${VAULTDRIVE_DB:?set VAULTDRIVE_DB to the postgres:// address of the server database}"
# The password goes to psql in its environment, not on its command line.
if [[ "$db" =~ ^(postgres(ql)?://[^:@/]+):([^@/]*)@(.*)$ ]]; then
  export PGPASSWORD="${BASH_REMATCH[3]}"
  db="${BASH_REMATCH[1]}@${BASH_REMATCH[4]}"
fi
for u in "${E2E_SHARE_MEMBER:-bob}" "${E2E_SHARE_OTHER:-carol}" ${E2E_OUTSIDER:-}; do
  if [ ! -f "$data/.user-$u" ]; then
    VAULTDRIVE_PASSWORD="$pass" "$bin" user add -data "$data" -name "$u" -email "$u@example.test"
    touch "$data/.user-$u"
  fi
done
# member ORG NAME ROLE OWNER: NAME in ORG (and in no other), unless already there.
member() {
  psql -X -q -v ON_ERROR_STOP=1 -d "$db" -v org="$1" -v name="$2" -v role="$3" -v owner="$4" <<'SQL'
DELETE FROM org_members WHERE org_id <> :'org' AND user_id = (SELECT id FROM users WHERE name = :'name');
INSERT INTO org_members(id, org_id, user_id, role, private, owner, created)
  SELECT 'm-' || :'name', :'org', id, :role, 1, :owner, 1 FROM users WHERE name = :'name'
  AND NOT EXISTS (SELECT 1 FROM org_members m WHERE m.org_id = :'org' AND m.user_id = users.id);
SQL
}
psql -X -q -v ON_ERROR_STOP=1 -d "$db" -c "INSERT INTO organizations(id,name,created) VALUES('org-e2e','Acme',1) ON CONFLICT DO NOTHING"
member org-e2e "$owner" 2 1
member org-e2e "${E2E_SHARE_MEMBER:-bob}" 1 0
member org-e2e "${E2E_SHARE_OTHER:-carol}" 1 0
if [ -n "${E2E_OUTSIDER:-}" ]; then
  psql -X -q -v ON_ERROR_STOP=1 -d "$db" -c "INSERT INTO organizations(id,name,created) VALUES('org-e2e-2','Globex',1) ON CONFLICT DO NOTHING"
  member org-e2e-2 "$E2E_OUTSIDER" 2 1
fi
echo "${E2E_OUTSIDER:+E2E_OUTSIDER=$E2E_OUTSIDER }E2E_SHARE_MEMBER=${E2E_SHARE_MEMBER:-bob} E2E_SHARE_OTHER=${E2E_SHARE_OTHER:-carol} E2E_VAULTDRIVE_BIN=$bin E2E_DATA=$data"
