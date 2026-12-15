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
    zstd unzip rsync shellcheck iproute2 procps lsof psmisc openssl docker.io docker-buildx docker-compose-v2

useradd -m -u 1001 -s /bin/bash runner
tools=/opt/hostedtoolcache
mkdir -p $tools/go $tools/node /root/dl
cd /root/dl

# Go, for main's go.mod, and Node, in the places setup-go and setup-node look.
gov=$(curl -fsS "https://raw.githubusercontent.com/$repo/main/go.mod" | awk '$1 == "toolchain" {sub(/^go/, "", $2); print $2}')
[[ "$gov" =~ ^[0-9.]+$ ]]
curl -fsS 'https://go.dev/dl/?mode=json&include=all' >go.json
curl -fsSL -o go.tgz "https://go.dev/dl/go$gov.linux-amd64.tar.gz"
echo "$(jq -r --arg f "go$gov.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256' go.json)  go.tgz" | sha256sum -c
mkdir -p $tools/go/$gov/x64
tar -xzf go.tgz -C $tools/go/$gov/x64 --strip-components 1
touch $tools/go/$gov/x64.complete
for major in 22 24; do
    curl -fsS https://nodejs.org/dist/index.json >node.json
    v=$(jq -r --arg m "v$major." '[.[] | select(.version | startswith($m))][0].version' node.json)
    f=node-$v-linux-x64.tar.xz
    curl -fsS -o $f "https://nodejs.org/dist/$v/$f"
    curl -fsS -o sums "https://nodejs.org/dist/$v/SHASUMS256.txt"
    echo "$(awk -v f=$f '$2 == f {print $1}' sums)  $f" | sha256sum -c
    mkdir -p $tools/node/${v#v}/x64
    tar -xJf $f -C $tools/node/${v#v}/x64 --strip-components 1 --no-same-owner
    touch $tools/node/${v#v}/x64.complete
    [ $major != 22 ] || node=$tools/node/${v#v}/x64/bin
done

# Warm caches from main. This runs the project's and its dependencies' code, so it
# runs as the plain user, before that user gets sudo or Docker, and only its caches
# are kept. In the folder jobs check out to, so Go recognizes its earlier work.
cat >/opt/vdci/warm.sh <<'W'
set -euo pipefail
work=/home/runner/actions-runner/_work/vaultdrive
mkdir -p $work
git clone -q --depth 1 "https://github.com/$1.git" $work/vaultdrive
cd $work/vaultdrive
go mod download
go build ./...
go vet ./...
go test -run '^$' ./... >/dev/null
cd e2e
npm ci --ignore-scripts --no-audit --no-fund
npx playwright install chromium
npx playwright install-deps --dry-run chromium >/home/runner/deps.txt
W
runuser -u runner -- env -i HOME=/home/runner USER=runner LANG=C.UTF-8 \
    PATH=$tools/go/$gov/x64/bin:$node:/usr/bin:/bin bash /opt/vdci/warm.sh "$repo"
pkill -KILL -u runner || true
# Chromium's system packages: names only, taken from what Playwright asks for.
deps=$(grep -oE 'install -y --no-install-recommends [a-z0-9.+ -]+' /home/runner/deps.txt | head -1 | sed 's/^install -y --no-install-recommends //')
[[ "$deps" =~ ^[a-z0-9][a-z0-9.+\ -]+$ && ! "$deps" =~ (^|\ )- ]]
# shellcheck disable=SC2086 # a list of package names
apt-get install -y -q --no-install-recommends $deps
find /home/runner -mindepth 1 -maxdepth 1 ! -name .cache ! -name go -exec rm -rf {} +
find /home/runner/.cache -mindepth 1 -maxdepth 1 ! -name go-build ! -name ms-playwright -exec rm -rf {} +
find /home/runner/go -mindepth 1 -maxdepth 1 ! -name pkg -exec rm -rf {} +

# The Actions runner, after the warm-up, checked against the digest GitHub publishes.
curl -fsS https://api.github.com/repos/actions/runner/releases/latest |
    jq '.assets[] | select(.name | test("^actions-runner-linux-x64-[0-9.]+\\.tar\\.gz$"))' >runner.json
curl -fsSL -o runner.tgz "$(jq -r .browser_download_url runner.json)"
echo "$(jq -r .digest runner.json | sed 's/^sha256://')  runner.tgz" | sha256sum -c
install -d -o runner -g runner /home/runner/actions-runner
tar -xzf runner.tgz -C /home/runner/actions-runner --no-same-owner
/home/runner/actions-runner/bin/installdependencies.sh >/dev/null
chown -R runner:runner /home/runner/actions-runner
chown runner:runner $tools $tools/go $tools/node
docker pull -q postgres:16
cd /
rm -rf /root/dl

usermod -aG docker,sudo runner
echo 'runner ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/runner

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
