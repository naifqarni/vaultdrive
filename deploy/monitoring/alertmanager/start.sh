#!/bin/sh
# Starts Alertmanager with alertmanager.yml, after removing the optional
# blocks whose setting is empty and filling in the "# env: NAME" values from
# the environment (see the top of alertmanager.yml). The result is written to
# the data volume, readable only by Alertmanager, because it can hold the
# SMTP password. "start.sh check" only checks the result (CI does).
set -eu
src=/etc/alertmanager/alertmanager.yml
out=/alertmanager/alertmanager.yml
if [ -n "${ALERT_SMTP_SMARTHOST:-}" ]; then
	: "${ALERT_EMAIL_TO:?set ALERT_EMAIL_TO with ALERT_SMTP_SMARTHOST}"
	: "${ALERT_SMTP_FROM:?set ALERT_SMTP_FROM with ALERT_SMTP_SMARTHOST}"
fi
umask 077
awk '
	function on(block) {
		if (block == "direct") return ENVIRON["ALERT_SMTP_SMARTHOST"] != ""
		if (block == "heartbeat") return ENVIRON["ALERT_HEARTBEAT_URL"] != ""
		return 1
	}
	/# begin [a-z]+$/ { b = $NF; if (!on(b)) skip = 1; next }
	/# end [a-z]+$/ { skip = 0; next }
	skip { next }
	/# env: [A-Z_]+$/ {
		name = $NF
		v = ENVIRON[name]
		if (v ~ /[\r\n]/) { print "start.sh: " name " must be on one line" > "/dev/stderr"; exit 1 }
		gsub(/\047/, "\047\047", v)
		key = $0
		sub(/^[ \t-]*/, "", key)
		sub(/:.*/, "", key)
		indent = $0
		sub(/[^ \t-].*/, "", indent)
		if ($0 ~ /: (true|false) #/) {
			# A yes/no setting: empty keeps the value in the file.
			if (v == "") { v = $0; sub(/^[^:]*: /, "", v); sub(/ #.*/, "", v) }
			if (v != "true" && v != "false") { print "start.sh: " name " must be true or false" > "/dev/stderr"; exit 1 }
			print indent key ": " v
			next
		}
		print indent key ": \047" v "\047"
		next
	}
	{ print }
' "$src" >"$out"
if [ "${1:-}" = check ]; then
	# CI: check the config this environment produces, and stop.
	exec /bin/amtool check-config "$out"
fi
exec /bin/alertmanager --config.file="$out" --storage.path=/alertmanager "$@"
