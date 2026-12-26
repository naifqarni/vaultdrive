#!/usr/bin/env bash
# Runs browser specs the way CI does: each one against a fresh server with its own data
# directory, the accounts and settings it needs, and its results kept apart.
#
#   e2e/scripts/ci-run.sh drive-flows activity 'multi-user+org-admin'
#
# Each argument is a spec name (tests/<name>.spec.ts). Names joined with + run one after the
# other on the same server (org-admin carries on where multi-user left the admin).
#
# Output, per argument, in $E2E_OUT (default e2e/ci-out)/<argument>/: the server log, the
# rig's results/ (flows.md and the specs' own reports and screenshots), test-results/
# (failure screenshots, traces), junit.xml and a Playwright HTML report. The exit status is
# non-zero when any spec failed; all of them run regardless.
#
# Needs: a client build in e2e/.cache (npm run build:client, see the README), Go, Node 22+,
# npm ci and a Playwright Chromium. Everything listens on 127.0.0.1 only.
#
#   E2E_SERVER_BIN   a built cmd/vaultdrive to use instead of building it here
#   E2E_RETRIES      Playwright --retries (default 0)
#   E2E_BROWSER      chromium (default), firefox, webkit or msedge (playwright.config.ts)
#   E2E_DB           sqlite (default), postgres (each spec on an empty Postgres database), or
#                    moved (the accounts are made on SQLite, then moved to Postgres the way
#                    docs/storage.md does it: backup -database-only, restore, start on Postgres)
#   E2E_POSTGRES_URL the server's address for postgres and moved, as an ordinary user that owns
#                    its database (deploy/postgres-init). Each spec starts on an empty schema:
#   E2E_POSTGRES_RESET  a command that empties it (drops and recreates schema public as the
#                    superuser), run before each spec
#
# On GitHub Actions, Playwright's github reporter also turns each failed test into an
# annotation (its title, file, line and error), readable without the job's log.
set -uo pipefail

e2e="$(cd "$(dirname "$0")/.." && pwd)"
repo="$(cd "$e2e/.." && pwd)"
out="${E2E_OUT:-$e2e/ci-out}"
work="${E2E_WORK:-${RUNNER_TEMP:-/tmp}/vaultdrive-e2e}"
port=8080
pass='correct horse battery'
mkdir -p "$out" "$work"
out="$(cd "$out" && pwd)"

db_mode="${E2E_DB:-sqlite}"
case "$db_mode" in
sqlite) ;;
postgres | moved)
    [ -n "${E2E_POSTGRES_URL:-}" ] && [ -n "${E2E_POSTGRES_RESET:-}" ] ||
        { echo "ci-run: E2E_DB=$db_mode needs E2E_POSTGRES_URL and E2E_POSTGRES_RESET" >&2; exit 1; } ;;
*) echo "ci-run: E2E_DB is sqlite, postgres or moved, not $db_mode" >&2; exit 1 ;;
esac
unset VAULTDRIVE_DB

bin="${E2E_SERVER_BIN:-$work/vaultdrive}"
if [ -z "${E2E_SERVER_BIN:-}" ]; then
    (cd "$repo" && go build -o "$bin" ./cmd/vaultdrive) || exit 1
fi

# --- per-spec settings ----------------------------------------------------------------------
# scenario NAME sets: users (accounts to create), org (1: put alice, bob and carol in one
# organization, dave in another), server_args, server_env (VAR=value words) and spec_env.
scenario() {
    users="alice"
    org=0
    server_args=()
    # One log line per request, so a failure shows which calls the server refused.
    server_env=(VAULTDRIVE_ACCESS_LOG=1)
    spec_env=()
    operator_bootstrap="" # the shared admin token: mint an operator API token once the server runs
    kt=0                  # 1: a test certificate authority (Pebble) for key transparency epochs
    # Where specs that write test rows straight into the database find it (tests/helpers.ts sqlRun).
    local sqldb="$data/drive.db"
    [ "$db_mode" = sqlite ] || sqldb="$E2E_POSTGRES_URL"
    case "$1" in
    drive-flows)
        # New accounts get an address on this domain; with no public URL the server has none.
        server_args+=(-allow-signup -domain vaultdrive.localhost) ;;
    signup-recovery)
        # Sign-up's recovery step with the defaults (email and text-message reset off).
        server_args+=(-allow-signup -domain vaultdrive.localhost) ;;
    signup-recovery-sms)
        # The same with text-message reset on. No text is sent: the webhook only has to be set.
        server_args+=(-allow-signup -domain vaultdrive.localhost)
        server_env+=(VAULTDRIVE_SMS_PROVIDER=webhook VAULTDRIVE_SMS_WEBHOOK_URL=http://127.0.0.1:9/sms
            VAULTDRIVE_SMS_WEBHOOK_SECRET=e2e-webhook-secret-0123456789abcdef VAULTDRIVE_SMS_PASSWORD_RESET=true) ;;
    photos)
        users="alice bob" ;;
    trash-links)
        # A throwaway server: "Empty trash" may empty the whole account's trash.
        spec_env+=(E2E_EMPTY_TRASH=1) ;;
    key-transparency)
        # Epoch certificates from Pebble, Let's Encrypt's test authority, which validates the
        # KT domain's names against this server (start_pebble); short epochs so that new key
        # lists get in while the spec runs.
        users="alice bob carol dave"; org=1; kt=1
        server_env+=(VAULTDRIVE_KT_DOMAIN=kt.vaultdrive.localhost VAULTDRIVE_KT_ACME_DIRECTORY=https://127.0.0.1:14000/dir
            "SSL_CERT_FILE=$work/pebble/pebble.minica.pem" VAULTDRIVE_KT_EPOCH_INTERVAL=15s VAULTDRIVE_KT_CLIENTS=warn)
        spec_env+=(E2E_SHARE_MEMBER=bob "KT_TEST_ROOTS=$work/pebble/root.pem") ;;
    sharing | contacts-teams | shared-drives | concurrency)
        users="alice bob carol dave"; org=1
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol E2E_TEAM_MEMBER=bob E2E_TEAM_OTHER=carol E2E_OUTSIDER=dave) ;;
    guests-orgs)
        users="alice bob carol dave"; org=1
        server_env+=(VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2588 VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost)
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_OUTSIDER=dave E2E_SMTP_PORT=2588) ;;
    accessibility)
        # alice administers an organization, for the organization users page.
        users="alice bob carol"; org=1 ;;
    member-2fa-reset)
        # alice owns the organization, bob and carol are members.
        users="alice bob carol"; org=1
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol) ;;
    watermark)
        users="alice bob carol"; org=1
        spec_env+=(E2E_WM_MEMBER=bob) ;;
    password-reset-email)
        # Changes alice's password: a server of its own. The spec writes the recovery email
        # into the database (the address needs its mailbox to be verified).
        server_env+=(VAULTDRIVE_EMAIL_PASSWORD_RESET=true VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2527 VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@example.test)
        spec_env+=(E2E_SMTP_PORT=2527 "E2E_RESET_SQL_DB=$sqldb") ;;
    link-email-codes | multi-user | org-admin)
        server_env+=(VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2525 VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@example.test)
        spec_env+=(E2E_SMTP_PORT=2525) ;;
    org-onboarding)
        local token=ci-admin-token-0123456789abcdef
        users=""
        server_args+=(-admin-addr 127.0.0.1:8097 -public-url http://drive.vaultdrive.localhost:4173)
        server_env+=(VAULTDRIVE_ADMIN_TOKEN=$token VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2526 VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost)
        operator_bootstrap=$token
        spec_env+=(E2E_ADMIN_URL=http://127.0.0.1:8097 E2E_SMTP_PORT=2526) ;;
    outside-sharing)
        users="alice mallory"
        spec_env+=(E2E_PEER_USERNAME=mallory "E2E_PEER_PASSWORD=$pass" "E2E_GUEST_SQL_DB=$sqldb") ;;
    nextcloud-migration)
        users="alice bob"
        server_env+=(VAULTDRIVE_NEXTCLOUD_URL=${NC_URL:-http://127.0.0.1:8081})
        spec_env+=(NC_URL=${NC_URL:-http://127.0.0.1:8081} NC_ADMIN=${NC_ADMIN:-ncadmin} NC_ADMIN_PASSWORD=${NC_ADMIN_PASSWORD:-nc-admin-pass-123}) ;;
    docs-flows)
        spec_env+=(E2E_DOCS=1) ;;
    company-signin)
        # Single sign-on through a customer's own Keycloak (keycloak-setup.sh's variables in the
        # environment): the operator makes the organization and sets its email domain on the
        # admin port; its administrator, invited by mail, links the provider in the Account app.
        local token=ci-admin-token-0123456789abcdef
        users=""
        server_args+=(-admin-addr 127.0.0.1:8097 -public-url http://drive.vaultdrive.localhost:4173)
        server_env+=(VAULTDRIVE_ADMIN_TOKEN=$token VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2527 VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost)
        operator_bootstrap=$token
        spec_env+=(E2E_ADMIN_URL=http://127.0.0.1:8097 E2E_SMTP_PORT=2527)
        [ -n "${VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL:-}" ] && spec_env+=(E2E_KEYCLOAK_URL=$VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL) ;;
    operator-console)
        # The console on its own port; the spec sets up the first operator with the shared token.
        # With a Keycloak prepared by keycloak-setup.sh (its variables in the environment), the
        # server gets our single sign-on and the spec makes and deletes a realm.
        local token=ci-console-token-0123456789abcdef
        server_args+=(-admin-addr 127.0.0.1:8098 -public-url http://drive.vaultdrive.localhost:4173)
        server_env+=(VAULTDRIVE_ADMIN_TOKEN=$token)
        spec_env+=(E2E_ADMIN_URL=http://127.0.0.1:8098 E2E_SHARED_ADMIN_TOKEN=$token)
        if [ -n "${VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL:-}" ]; then
            server_env+=(VAULTDRIVE_KEYCLOAK_URL=$VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL
                VAULTDRIVE_KEYCLOAK_CLIENT_ID=$VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_ID
                VAULTDRIVE_KEYCLOAK_CLIENT_SECRET=$VAULTDRIVE_TEST_KEYCLOAK_ADMIN_CLIENT_SECRET)
            spec_env+=(E2E_KEYCLOAK_URL=$VAULTDRIVE_TEST_KEYCLOAK_ADMIN_URL)
        fi ;;
    post-quantum)
        # A second account that has never signed in, so it has no post-quantum keys yet.
        users="alice pq"
        spec_env+=(E2E_PQ_USERNAME=pq "E2E_PQ_PASSWORD=$pass") ;;
    calendar-collab)
        # Calendar treats addresses off the server's domain as external ones.
        users="alice bob carol"; org=1
        server_args+=(-domain example.test)
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol) ;;
    offboarding)
        # The leaver (bob) invites carol to a Calendar event: addresses on the server's domain.
        users="alice bob carol"; org=1
        # The public URL is the rig's own address, so block and link URLs keep its port
        # (0e33f99 drops a Host port that is not the server's).
        server_args+=(-domain example.test -public-url http://127.0.0.1:4173)
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol) ;;
    upload-speed)
        spec_env+=(E2E_UPLOAD_BENCH=1) ;;
    account-recovery)
        # bob and carol are members of alice's organization with keys of their own (private),
        # who recover by themselves; alice is its admin.
        users="alice bob carol"; org=1
        spec_env+=(E2E_RECOVERY_MEMBER=bob E2E_TOTP_MEMBER=carol) ;;
    locales-themes)
        # alice is the admin of an organization (its Users page is part of the walk).
        org=1 ;;
    help-shots)
        # The help pages' screenshots (.github/workflows/help-shots.yml, HELP_SHOTS=1): alice
        # owns the organization, bob and carol are in it, dave runs the one it links with.
        # With the public URL, the links the server gives (block uploads, the single sign-on
        # redirect) name the client's port, not the server's.
        users="alice bob carol dave"; org=1
        server_args+=(-public-url http://drive.vaultdrive.localhost:4173)
        spec_env+=(E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol E2E_OUTSIDER=dave) ;;
    esac
}

# start_pebble runs Pebble (on 127.0.0.1:14000, management on :15000) with its DNS
# (pebble-challtestsrv), which sends every name to 127.0.0.1, and HTTP-01 checks on the server's
# port; then saves its root, which the test build of the apps trusts (KT_TEST_ROOTS).
start_pebble() {
    local p="$work/pebble" src
    mkdir -p "$p"
    # The apps must be a test build, which trusts Pebble's root (E2E_KT_TEST, scripts/build-client.sh).
    if ! grep -qs 'kt-test-roots.js' "$e2e/.cache/WebClients/applications/drive/dist/index.html"; then
        echo "ci-run: key-transparency needs a test build of the apps: E2E_KT_TEST=1 npm run build:client" >&2
        return 1
    fi
    # go list -m names the module's directory only once it is downloaded.
    (cd "$repo" && go mod download github.com/letsencrypt/pebble/v2) || return 1
    src="$(cd "$repo" && go list -m -f '{{.Dir}}' github.com/letsencrypt/pebble/v2)" || return 1
    [ -n "$src" ] || return 1
    if [ ! -x "$p/pebble" ]; then
        (cd "$repo" && go build -o "$p/pebble" github.com/letsencrypt/pebble/v2/cmd/pebble &&
            go build -o "$p/challtestsrv" github.com/letsencrypt/pebble/v2/cmd/pebble-challtestsrv) || return 1
    fi
    cp "$src/test/certs/pebble.minica.pem" "$p/pebble.minica.pem"
    cat >"$p/config.json" <<EOF
{"pebble": {"listenAddress": "127.0.0.1:14000", "managementListenAddress": "127.0.0.1:15000",
  "certificate": "$src/test/certs/localhost/cert.pem", "privateKey": "$src/test/certs/localhost/key.pem",
  "httpPort": $port, "tlsPort": 5001, "ocspResponderURL": "", "externalAccountBindingRequired": false,
  "retryAfter": {"authz": 1, "order": 1}, "keyAlgorithm": "ecdsa"}}
EOF
    setsid "$p/challtestsrv" -defaultIPv4 127.0.0.1 -defaultIPv6 "" -dnsserver 127.0.0.1:8053 \
        -http01 "" -https01 "" -tlsalpn01 "" -doh "" -management 127.0.0.1:8055 </dev/null >>"$dir/pebble.log" 2>&1 &
    pebble_pids="$!"
    PEBBLE_VA_NOSLEEP=1 PEBBLE_WFE_NONCEREJECT=0 setsid "$p/pebble" -config "$p/config.json" -dnsserver 127.0.0.1:8053 \
        </dev/null >>"$dir/pebble.log" 2>&1 &
    pebble_pids="$pebble_pids $!"
    for _ in $(seq 100); do
        curl -fsk -o "$p/root.pem" https://127.0.0.1:15000/roots/0 && return 0
        sleep 0.2
    done
    echo "ci-run: Pebble did not start; its log:" >&2
    tail -30 "$dir/pebble.log" >&2
    return 1
}

stop_pebble() {
    # shellcheck disable=SC2086 # two PIDs
    [ -n "${pebble_pids:-}" ] && kill $pebble_pids 2>/dev/null
    pebble_pids=""
    rm -f "$work/pebble/root.pem"
}

stop_server() {
    pkill -f "$bin serve -data $data" 2>/dev/null
    for _ in $(seq 50); do
        pgrep -f "$bin serve -data $data" >/dev/null || return 0
        sleep 0.1
    done
    pkill -9 -f "$bin serve -data $data" 2>/dev/null
}

start_server() {
    # The argument order matters: concurrency.spec.ts restarts the server by this command line.
    env "${server_env[@]}" setsid "$bin" serve -data "$data" -listen 127.0.0.1:$port -rate-limit -1 \
        "${server_args[@]}" </dev/null >>"$dir/server.log" 2>&1 &
    for _ in $(seq 100); do
        curl -fs -o /dev/null "http://127.0.0.1:$port/core/v4/auth/modulus" && return 0
        sleep 0.2
    done
    echo "ci-run: the server did not start; its log:" >&2
    tail -50 "$dir/server.log" >&2
    return 1
}

add_users() {
    for u in $users; do
        VAULTDRIVE_PASSWORD="$pass" "$bin" user add -data "$data" -name "$u" -email "$u@example.test" >>"$dir/server.log" 2>&1 || return 1
        touch "$data/.user-$u" # sharing-users.sh's marker: it adds no one twice
    done
    if [ "$org" = 1 ]; then
        # dave, the other organization's admin, only where the specs use him.
        local outsider=""
        case " $users " in *" dave "*) outsider=dave ;; esac
        E2E_DATA="$data" E2E_VAULTDRIVE_BIN="$bin" E2E_USERNAME=alice E2E_PASSWORD="$pass" E2E_OUTSIDER=$outsider \
            bash "$e2e/scripts/sharing-users.sh" >>"$dir/server.log" 2>&1 || return 1
    fi
}

# move_to_postgres: the accounts made on SQLite go to Postgres as docs/storage.md moves a server
# (the server is not running yet), and every later command and the server use Postgres.
move_to_postgres() {
    local b="$work/move-${item//+/-}"
    rm -rf "$b"
    "$bin" backup -data "$data" -out "$b" -database-only >>"$dir/server.log" 2>&1 &&
        "$bin" verify-backup -from "$b" >>"$dir/server.log" 2>&1 &&
        VAULTDRIVE_DB="$E2E_POSTGRES_URL" "$bin" restore -data "$data" -from "$b" >>"$dir/server.log" 2>&1 || return 1
    export VAULTDRIVE_DB="$E2E_POSTGRES_URL"
    server_env+=("VAULTDRIVE_DB=$E2E_POSTGRES_URL")
}

status=0
summary="$out/summary.md"
for item in "$@"; do
    dir="$out/$item"
    data="$work/data-${item//+/-}"
    rm -rf "$dir" "$data"
    mkdir -p "$dir" "$data"
    IFS=+ read -r -a specs <<<"$item"
    echo "::group::$item"
    # Accounts and server settings are the union of what the specs in the group need.
    all_users="" all_args=() all_env=() all_spec=() all_org=0 all_bootstrap="" all_kt=0
    for s in "${specs[@]}"; do
        scenario "$s"
        all_users="$all_users $users"; all_args+=("${server_args[@]}"); all_env+=("${server_env[@]}"); all_spec+=("${spec_env[@]}")
        [ "$org" = 1 ] && all_org=1
        [ -n "$operator_bootstrap" ] && all_bootstrap=$operator_bootstrap
        [ "$kt" = 1 ] && all_kt=1
    done
    users="$(echo "$all_users" | tr ' ' '\n' | awk 'NF && !seen[$0]++' | tr '\n' ' ')"
    server_args=("${all_args[@]}") server_env=("${all_env[@]}") spec_env=("${all_spec[@]}") org=$all_org
    item_status=0
    unset VAULTDRIVE_DB
    if [ "$db_mode" != sqlite ]; then
        bash -c "$E2E_POSTGRES_RESET" >>"$dir/server.log" 2>&1 || { echo "ci-run: E2E_POSTGRES_RESET failed"; item_status=1; }
        if [ "$db_mode" = postgres ]; then
            export VAULTDRIVE_DB="$E2E_POSTGRES_URL"
            server_env+=("VAULTDRIVE_DB=$E2E_POSTGRES_URL")
        fi
    fi
    move=":"; [ "$db_mode" = moved ] && move=move_to_postgres
    # Accounts first, while nothing else has the database open.
    if [ "$item_status" != 0 ]; then
        :
    elif [ "$all_kt" = 1 ] && ! start_pebble; then
        item_status=1
    elif ! { add_users && $move && start_server; }; then
        item_status=1
        echo "ci-run: setting up the accounts or the server failed; the end of its log:"
        tail -30 "$dir/server.log"
    fi
    # The operator's API takes a named operator's API token (docs/admin.md, "Operators").
    if [ "$item_status" = 0 ] && [ -n "$all_bootstrap" ]; then
        if op_token=$(node "$e2e/scripts/operator-token.mjs" http://127.0.0.1:8097 "$all_bootstrap"); then
            spec_env+=(E2E_ADMIN_TOKEN=$op_token)
        else
            item_status=1
            echo "ci-run: could not set up an operator API token"
        fi
    fi
    if [ "$item_status" = 0 ]; then
        files=()
        for s in "${specs[@]}"; do files+=("tests/$s.spec.ts"); done
        (
            cd "$e2e" || exit 1
            rm -rf results/flows.json results/flows.md test-results
            env API_TARGET=http://127.0.0.1:$port E2E_USERNAME=alice E2E_PASSWORD="$pass" \
                E2E_DATA="$data" E2E_VAULTDRIVE_BIN="$bin" \
                PLAYWRIGHT_JUNIT_OUTPUT_NAME="$dir/junit.xml" PLAYWRIGHT_HTML_OUTPUT_DIR="$dir/report" PLAYWRIGHT_HTML_OPEN=never \
                "${spec_env[@]}" \
                npx playwright test "${files[@]}" --retries "${E2E_RETRIES:-0}" --trace retain-on-failure \
                --reporter="list,./reporter/flow-reporter.ts,junit,html${GITHUB_ACTIONS:+,github}"
        ) 2>&1 | tee "$dir/playwright.log"
        item_status=${PIPESTATUS[0]}
    fi
    stop_server
    [ "$all_kt" = 1 ] && stop_pebble
    if [ "$item_status" != 0 ]; then
        # Artifacts are not always at hand: put what explains a failure in the job log too.
        # Playwright's error-context.md is the page (its accessibility tree) when the step failed.
        find "$e2e/test-results" -name error-context.md 2>/dev/null | head -6 | while read -r f; do
            echo "----- ${f#"$e2e/"} (first 150 lines)"
            head -150 "$f"
        done
        echo "----- server log: errors and refused requests (the last 60)"
        grep -E 'level=(ERROR|WARN)|status=[45][0-9][0-9]|panic' "$dir/server.log" | grep -v 'no public URL set' | tail -60
    fi
    # Keep what the rig wrote (results/: flows.md and the specs' reports and screenshots), then
    # put results/ back as committed so the next spec starts clean.
    cp -r "$e2e/results" "$dir/results"
    [ -d "$e2e/test-results" ] && cp -r "$e2e/test-results" "$dir/test-results"
    (cd "$e2e" && git checkout -q -- results 2>/dev/null; git clean -qfdx results 2>/dev/null)
    echo "::endgroup::"
    # Counts from the JUnit report, so a spec that skipped itself shows in the summary.
    counts=""
    if [ -f "$dir/junit.xml" ]; then
        counts=$(head -c 2000 "$dir/junit.xml" | tr '\n' ' ' | grep -o '<testsuites[^>]*>' | head -1 |
            awk '{ for (i = 1; i <= NF; i++) if (split($i, kv, "=") == 2) { gsub(/[">]/, "", kv[2]); a[kv[1]] = kv[2] } }
                 END { if (a["tests"] != "") printf "%d passed, %d failed, %d skipped", a["tests"] - a["failures"] - a["errors"] - a["skipped"], a["failures"] + a["errors"], a["skipped"] }')
    fi
    if [ "$item_status" = 0 ]; then
        echo "| $item | pass | $counts |" >>"$summary"
    else
        echo "| $item | **fail** | $counts |" >>"$summary"
        echo "::error::browser spec $item failed${E2E_BROWSER:+ in $E2E_BROWSER} (its logs, screenshots and traces are in ci-out/$item/ of this shard's e2e-* artifact)"
        status=1
    fi
done
# What the clients asked for and didn't get, across every spec of this run.
# It writes $out/api-report.md and, in GitHub Actions, prints annotations (kept here).
node "$e2e/reporter/api-report.mjs" "$out" | grep '^::' || true
exit $status
