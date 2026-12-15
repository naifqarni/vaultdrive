#!/bin/bash
# Builds the base image, once, inside the VM: Docker, the tools GitHub's own
# runners have that our jobs use, the Actions runner, and warm caches from main.
set -Eeuo pipefail
# The login prompt would hang up this script's output, and nobody logs in.
systemctl mask --now serial-getty@ttyS0.service getty@tty1.service
exec > >(setsid cat >/dev/ttyS0) 2>&1
trap 'echo "VDCI-PROVISION-FAILED at line $LINENO"; systemctl poweroff; exit 1' ERR
repo=$1
export DEBIAN_FRONTEND=noninteractive HOME=/root
echo "$repo" >/opt/vdci/repo

apt-get update -q
apt-get install -y -q --no-install-recommends ca-certificates curl git jq make gcc g++ libc6-dev python3 sudo xz-utils \
    zstd unzip rsync shellcheck iproute2 procps lsof psmisc openssl docker.io docker-buildx docker-compose-v2 >/dev/null

useradd -m -u 1001 -s /bin/bash runner
usermod -aG docker,sudo runner
echo 'runner ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/runner
install -d -o runner -g runner /opt/hostedtoolcache /home/runner/actions-runner

# The Actions runner, checked against the digest GitHub publishes for it.
rel=$(curl -fsS https://api.github.com/repos/actions/runner/releases/latest)
asset=$(jq -r '.assets[] | select(.name | test("^actions-runner-linux-x64-[0-9.]+\\.tar\\.gz$"))' <<<"$rel")
curl -fsSL -o /home/runner/runner.tgz "$(jq -r .browser_download_url <<<"$asset")"
echo "$(jq -r .digest <<<"$asset" | sed 's/^sha256://')  /home/runner/runner.tgz" | sha256sum -c
sudo -u runner tar -xzf /home/runner/runner.tgz -C /home/runner/actions-runner
rm -f /home/runner/runner.tgz
/home/runner/actions-runner/bin/installdependencies.sh >/dev/null

# As the runner's user: Go, Node, Chromium, images and build caches for main.
cat >/opt/vdci/warm.sh <<'W'
set -euo pipefail
dl=/home/runner/dl
mkdir -p $dl
git clone -q --depth 1 "https://github.com/$1.git" /home/runner/src
cd /home/runner/src
tools=/opt/hostedtoolcache
gov=$(awk '$1 == "toolchain" {sub(/^go/, "", $2); print $2}' go.mod)
want=$(curl -fsS 'https://go.dev/dl/?mode=json&include=all' | jq -r --arg f "go$gov.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256')
curl -fsSL -o $dl/go.tgz "https://go.dev/dl/go$gov.linux-amd64.tar.gz"
echo "$want  $dl/go.tgz" | sha256sum -c
mkdir -p "$tools/go/$gov/x64"
tar -xzf $dl/go.tgz -C "$tools/go/$gov/x64" --strip-components 1
touch "$tools/go/$gov/x64.complete"
v=$(curl -fsS https://nodejs.org/dist/index.json | jq -r '[.[] | select(.version | startswith("v22."))][0].version')
f=node-$v-linux-x64.tar.xz
curl -fsS -o "$dl/$f" "https://nodejs.org/dist/$v/$f"
echo "$(curl -fsS "https://nodejs.org/dist/$v/SHASUMS256.txt" | awk -v f="$f" '$2 == f {print $1}')  $dl/$f" | sha256sum -c
mkdir -p "$tools/node/${v#v}/x64"
tar -xJf "$dl/$f" -C "$tools/node/${v#v}/x64" --strip-components 1
touch "$tools/node/${v#v}/x64.complete"
rm -rf /home/runner/dl
export PATH="$tools/go/$gov/x64/bin:$tools/node/${v#v}/x64/bin:$PATH"
go mod download
go build ./...
go vet ./...
go test -run '^$' ./... >/dev/null
cd e2e
npm ci --no-audit --no-fund
npx playwright install --with-deps chromium
cd /home/runner
rm -rf /home/runner/src
docker pull -q postgres:16
W
sudo -u runner -H bash /opt/vdci/warm.sh "$repo"

cat >/etc/systemd/system/vdci-job.service <<'U'
[Unit]
Description=Run one GitHub Actions job, then power off
After=docker.service network-online.target
Wants=network-online.target docker.service
[Service]
Type=simple
ExecStart=/opt/vdci/run-job.sh
[Install]
WantedBy=multi-user.target
U
systemctl enable vdci-job.service
# From here on cloud-init has nothing to do; keep the network it set up, for any card.
touch /etc/cloud/cloud-init.disabled
rm -f /etc/netplan/50-cloud-init.yaml
cat >/etc/netplan/10-vdci.yaml <<'N'
network: {version: 2, ethernets: {all: {match: {name: "e*"}, dhcp4: true, dhcp6: false}}}
N
chmod 600 /etc/netplan/10-vdci.yaml
systemctl disable unattended-upgrades apt-daily.timer apt-daily-upgrade.timer 2>/dev/null || true
apt-get clean
fstrim / || true
echo VDCI-PROVISIONED-OK
sync
systemctl poweroff
