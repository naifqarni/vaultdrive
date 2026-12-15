#!/usr/bin/env bash
# The WSL side of the PC runner (docs/ci-runner.md): builds the VM image and runs
# one GitHub Actions job in one throwaway VM. Installed as /opt/vdci/vm.sh and run
# as root by runner.ps1; QEMU itself runs as the unprivileged user vdci.
#
#   vm.sh install SRC              copy the scripts from SRC, create the user
#   vm.sh build REPO               build the base image (about 10 minutes)
#   vm.sh run NAME CPUS MEM_MB     one job; the runner's JIT config comes on stdin
#   vm.sh kill NAME | kill-all     stop VMs now
#   vm.sh list | info              running VMs | image age in hours and free disk
#
# Everything it writes or deletes is under the literal path /var/lib/vdci.
set -euo pipefail

base=/var/lib/vdci/base.qcow2
user=vdci
release=resolute
img=ubuntu-26.04-minimal-cloudimg-amd64.img
# A job that hangs is cut off here, above every job timeout we route (150 min).
max_minutes=160

die() { echo "vm.sh: $*" >&2; exit 1; }

# A VM's folder, /var/lib/vdci/run/<name>: "build", or pc-<letters, digits, dashes>.
check_name() { [[ "$1" = build || "$1" =~ ^pc-[a-z0-9][a-z0-9-]*$ ]] || die "bad VM name"; }
drop_dir() {
    check_name "$1"
    rm -rf "/var/lib/vdci/run/${1:?}"
}

# The VM reaches the internet and nothing else: not this PC's own services, not
# WSL's containers, not Windows, not the home network. QEMU's user-mode network
# makes every connection as the user vdci, so the rules match on that user. They
# are applied before every start (a WSL restart drops them), and a VM never
# starts without them.
firewall() {
    local c=VDCI dns net t
    for t in iptables ip6tables; do
        $t -N $c 2>/dev/null || true
        $t -C OUTPUT -m owner --uid-owner $user -j $c 2>/dev/null || $t -I OUTPUT 1 -m owner --uid-owner $user -j $c
    done
    # One atomic swap of the chain, so running VMs are never without rules.
    {
        echo '*filter'
        echo "-F $c"
        # Name lookups: QEMU forwards the VM's to this PC's resolver.
        for dns in $(awk '$1 == "nameserver" && $2 ~ /^[0-9.]+$/ {print $2}' /etc/resolv.conf); do
            echo "-A $c -d $dns -p udp --dport 53 -j ACCEPT"
            echo "-A $c -d $dns -p tcp --dport 53 -j ACCEPT"
        done
        for net in 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 \
            192.0.0.0/24 192.168.0.0/16 198.18.0.0/15 224.0.0.0/4 240.0.0.0/4; do
            echo "-A $c -d $net -j REJECT"
        done
        # No mail from CI.
        echo "-A $c -p tcp --dport 25 -j REJECT"
        echo COMMIT
    } | iptables-restore --noflush
    printf '*filter\n-F %s\n-A %s -j REJECT\nCOMMIT\n' $c $c | ip6tables-restore --noflush
    # Check, rather than trust.
    iptables -C $c -d 127.0.0.0/8 -j REJECT && iptables -C $c -d 192.168.0.0/16 -j REJECT &&
        iptables -C $c -d 172.16.0.0/12 -j REJECT && iptables -C $c -d 10.0.0.0/8 -j REJECT &&
        iptables -C OUTPUT -m owner --uid-owner $user -j $c &&
        ip6tables -C OUTPUT -m owner --uid-owner $user -j $c && ip6tables -C $c -j REJECT ||
        die "the firewall rules are not in place"
}

# qemu NAME CPUS MEM DISK [extra args]: boots DISK and returns when the VM powers off.
# QEMU is the wall between a job and this PC, so it is locked in itself, as a
# systemd unit that sees an empty file system with /usr and its own VM's files: no
# Windows drives, no homes, no WSL sockets (which start Windows programs), no
# network but IPv4. It can't write a file above 40 GB.
qemu() {
    local name=$1 cpus=$2 mem=$3 disk=$4 d=/var/lib/vdci/run/$1
    shift 4
    # cache=unsafe: the disk is thrown away, so its syncs need not reach the SSD.
    # No port is forwarded in, no host folder is shared.
    systemd-run --quiet --wait --collect --unit="vdci-$name" \
        -p User=$user -p Group=$user -p SupplementaryGroups=kvm -p Nice=10 \
        -p NoNewPrivileges=yes -p CapabilityBoundingSet= -p RestrictSUIDSGID=yes -p LockPersonality=yes \
        -p TemporaryFileSystem=/:ro -p PrivateTmp=yes -p ProtectProc=invisible -p PrivateIPC=yes \
        -p "BindReadOnlyPaths=/usr /lib /lib64 /bin /etc/ld.so.cache /etc/resolv.conf -$base" \
        -p "BindPaths=$d /dev/kvm" -p DevicePolicy=closed -p "DeviceAllow=/dev/kvm rw" \
        -p "RestrictAddressFamilies=AF_INET AF_UNIX" -p RestrictNamespaces=yes \
        -p "SystemCallFilter=~@debug @mount @reboot @swap @module @raw-io" -p SystemCallErrorNumber=EPERM \
        -p LimitFSIZE=40G -p LimitCORE=0 -p RuntimeMaxSec=${max_minutes}m -p TimeoutStopSec=5 -p KillMode=control-group \
        /usr/bin/qemu-system-x86_64 -name "vdci-$name" -nodefaults -no-user-config -no-reboot -display none \
        -machine q35,accel=kvm -cpu host,-svm,-vmx -smp "$cpus" -m "$mem" \
        -sandbox on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny \
        -drive "file=$disk,if=virtio,format=qcow2,cache=unsafe,discard=unmap,detect-zeroes=unmap" \
        -netdev user,id=n0,ipv6=off -device virtio-net-pci,netdev=n0 \
        -device virtio-rng-pci -serial "file:$d/console.log" "$@" </dev/null
}

# A VM's folder belongs to root; QEMU may write only the files handed to it here.
make_dir() {
    check_name "$1"
    drop_dir "$1"
    install -d -m 750 -o root -g $user "/var/lib/vdci/run/$1"
    install -m 660 -o root -g $user /dev/null "/var/lib/vdci/run/$1/console.log"
}

install_files() {
    local src=$1
    id $user >/dev/null 2>&1 || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin $user
    usermod -aG kvm $user
    install -d -m 755 /opt/vdci /opt/vdci/image
    install -m 755 "$src/vm.sh" /opt/vdci/vm.sh
    install -m 644 "$src"/image/* /opt/vdci/image/
    install -d -m 750 -o root -g $user /var/lib/vdci /var/lib/vdci/run
}

build() {
    local repo=$1 d=/var/lib/vdci/run/build f
    [[ "$repo" =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] || die "bad repository: $repo"
    firewall
    make_dir build
    # Canonical's image, checked against its signed checksum list.
    local url=https://cloud-images.ubuntu.com/minimal/releases/$release/release
    curl -fsS -o $d/SHA256SUMS "$url/SHA256SUMS"
    curl -fsS -o $d/SHA256SUMS.gpg "$url/SHA256SUMS.gpg"
    gpgv --keyring /usr/share/keyrings/ubuntu-cloudimage-keyring.gpg $d/SHA256SUMS.gpg $d/SHA256SUMS 2>/dev/null ||
        die "the Ubuntu image list has a bad signature"
    curl -fsS -o $d/cloud.img "$url/$img"
    echo "$(awk -v f="*$img" '$2 == f {print $1}' $d/SHA256SUMS)  $d/cloud.img" | sha256sum -c --quiet ||
        die "the Ubuntu image has a bad checksum"
    qemu-img convert -O qcow2 $d/cloud.img $d/disk.qcow2
    qemu-img resize -q $d/disk.qcow2 48G
    # cloud-init runs provision.sh once, which powers the VM off.
    {
        echo '#cloud-config'
        echo 'write_files:'
        for f in provision.sh job-started.sh run-job.sh; do
            printf -- '- {path: /opt/vdci/%s, permissions: "0755", encoding: b64, content: %s}\n' $f "$(base64 -w0 /opt/vdci/image/$f)"
        done
        echo 'runcmd:'
        echo "- [/opt/vdci/provision.sh, '$repo']"
    } >$d/user-data
    echo "instance-id: vdci-$(date +%s)" >$d/meta-data
    cloud-localds $d/seed.img $d/user-data $d/meta-data
    chown root:$user $d/disk.qcow2 $d/seed.img
    chmod 660 $d/disk.qcow2
    chmod 640 $d/seed.img
    qemu build 8 4096 $d/disk.qcow2 -drive "file=$d/seed.img,if=virtio,format=raw,readonly=on" || true
    grep -aq 'VDCI-PROVISIONED-OK' $d/console.log || { tail -40 $d/console.log >&2; die "provisioning failed ($d/console.log)"; }
    # VMs read the base and never write it. (Already compact: the VM trims its disk.)
    chown root:$user $d/disk.qcow2
    chmod 440 $d/disk.qcow2
    mv $d/disk.qcow2 $base
    drop_dir build
    echo "built $(du -h $base | cut -f1) $base"
}

run_job() {
    local name=$1 cpus=$2 mem=$3 d
    check_name "$name"
    [[ "$name" != build && "$cpus" =~ ^[0-9]+$ && "$mem" =~ ^[0-9]+$ ]] || die "bad arguments"
    [ -f $base ] || die "no image: run runner.ps1 build"
    d=/var/lib/vdci/run/$name
    firewall
    vm_name=$name
    make_dir "$name"
    trap 'drop_dir "$vm_name"' EXIT
    # The one-job runner registration, on a small read-only disk of its own.
    install -m 640 -o root -g $user /dev/null "$d/jit"
    head -c 65536 >"$d/jit"
    [ -s "$d/jit" ] || die "no JIT config on stdin"
    truncate -s 64K "$d/jit"
    qemu-img create -q -f qcow2 -b $base -F qcow2 "$d/disk.qcow2"
    chown root:$user "$d/disk.qcow2"
    chmod 660 "$d/disk.qcow2"
    qemu "$name" "$cpus" "$mem" "$d/disk.qcow2" \
        -drive "file=$d/jit,if=none,id=jit,format=raw,readonly=on" -device virtio-blk-pci,drive=jit,serial=vdcijit || true
    # How the job ended, for the controller's log.
    # The VM wrote this: keep it short and printable.
    tail -c 65536 "$d/console.log" | tr -cd '\n -~' | grep 'VDCI:' | cut -c1-300 | tail -8 || true
    echo "VDCI: disk written $(du -m "$d/disk.qcow2" | cut -f1) MB"
}

case "${1:-}" in
install) install_files "$2" ;;
build) build "$2" ;;
run) run_job "$2" "$3" "$4" ;;
kill)
    check_name "$2"
    systemctl kill --signal=KILL "vdci-$2.service" 2>/dev/null || true
    ;;
kill-all)
    systemctl kill --signal=KILL 'vdci-pc-*.service' 2>/dev/null || true
    for f in /var/lib/vdci/run/pc-*; do
        [ ! -d "$f" ] || [ -L "$f" ] || drop_dir "$(basename "$f")"
    done
    ;;
list) systemctl list-units --plain --no-legend 'vdci-*.service' | sed -n 's/^vdci-\([a-z0-9-]*\)\.service .*/\1/p' ;;
info)
    age=-1
    [ -f $base ] && age=$((($(date +%s) - $(stat -c %Y $base)) / 3600))
    echo "$age"
    ;;
*)
    sed -n '2,12p' "$0"
    exit 2
    ;;
esac
