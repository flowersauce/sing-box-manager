#!/usr/bin/env bash
# Usage: test-arch-package.sh PACKAGE NEWER_PACKAGE
# Use two makepkg builds with different pkgrel values.
set -euo pipefail
if (( $# != 2 )); then
    echo 'Usage: test-arch-package.sh PACKAGE NEWER_PACKAGE' >&2
    exit 2
fi
pkg=$(realpath -e -- "$1")
upgrade=$(realpath -e -- "$2")
template=$(realpath -- "$(dirname -- "$0")/../internal/unitsetup/template.service")
bwrap --unshare-all --die-with-parent --uid 0 --gid 0 --cap-add ALL \
    --ro-bind /usr /tools --dir /usr/bin --dir /usr/share --symlink /tools/lib /usr/lib \
    --symlink usr/bin /bin --symlink usr/bin /sbin --symlink usr/lib /lib --symlink usr/lib /lib64 \
    --proc /proc --dev /dev --tmpfs /run --tmpfs /etc --tmpfs /var --tmpfs /tmp --dir /root \
    --ro-bind "$pkg" /initial.pkg.tar.zst --ro-bind "$upgrade" /upgrade.pkg.tar.zst \
    --ro-bind "$template" /template.service --clearenv --setenv PATH /usr/bin \
    --setenv HOME /root --setenv LC_ALL C -- /tools/bin/bash -seu -o pipefail <<'GUEST'
# Only systemctl, runuser and systemd-run are substituted. No host bus or home is mounted.
for cmd in sh bash cat pacman mkdir cp mv rm sed touch cmp chmod ln readlink id sing-box sha256sum vercmp curl openssl sleep; do
    /tools/bin/ln -s "/tools/bin/$cmd" "/usr/bin/$cmd"
done
mkdir -p /var/lib/pacman/local /var/cache/pacman/pkg /var/log /var/lib/sing-box \
    /etc/systemd/system /etc/sing-box /usr/share/libalpm/hooks /run/fixture
ln -s /proc/self/mounts /etc/mtab
cat >/etc/passwd <<'EOF'
root:x:0:0::/root:/bin/sh
sing-box:x:0:0::/var/lib/sing-box:/bin/sh
EOF
echo 'root:x:0:' >/etc/group
cat >/etc/pacman.conf <<'EOF'
[options]
Architecture = auto
SigLevel = Never
LocalFileSigLevel = Never
EOF
cat >/usr/bin/systemctl <<'EOF'
#!/bin/bash
set -eu
while [[ $1 == --* ]]; do shift; done
unit=sing-box.service
dir=/etc/systemd/system
fragment=$dir/$unit
drop=$dir/$unit.d/90-sbm.conf
case $1 in
    show)
        if [[ ! -e $fragment ]]; then echo LoadState=not-found; exit 4; fi
        file=$fragment
        overrides=''
        if [[ -e $drop ]]; then file=$drop; overrides=$drop; fi
        cmd=$(sed -n 's/^ExecStart=\(.\+\)/\1/p' "$file")
        case ${3-} in
            User) echo sing-box ;;
            Group) echo root ;;
            ExecStart) echo "{ argv[]=$cmd ; }" ;;
            *) printf '%s\n' "Id=$unit" LoadState=loaded "ActiveState=$(cat /run/fixture/state)" \
                    SubState=running "FragmentPath=$fragment" "DropInPaths=$overrides" "ExecStart={ argv[]=$cmd ; }" ;;
        esac ;;
    restart)
        if [[ -f /run/fixture/pid ]]; then systemctl stop; fi
        file=$fragment
        if [[ -f $drop ]]; then file=$drop; fi
        read -r -a argv <<<"$(sed -n 's/^ExecStart=\(.\+\)/\1/p' "$file")"
        "${argv[@]}" </dev/null >>/run/fixture/core.log 2>&1 &
        echo $! >/run/fixture/pid
        echo active >/run/fixture/state ;;
    is-active) kill -0 "$(cat /run/fixture/pid)" ;;
    daemon-reload) ;;
    is-enabled) cat /run/fixture/enabled ;;
    disable) echo disabled >/run/fixture/enabled ;;
    stop)
        pid=$(cat /run/fixture/pid)
        kill "$pid"
        for ((i=0; i<100; i++)); do
            if ! kill -0 "$pid" 2>/dev/null; then break; fi
            sleep 0.02
        done
        rm /run/fixture/pid
        echo inactive >/run/fixture/state ;;
    *) echo "unexpected systemctl $*" >&2; exit 2 ;;
esac
EOF
cat >/usr/bin/runuser <<'EOF'
#!/bin/sh
set -eu
while [ "$1" != -- ]; do shift; done
shift
exec "$@"
EOF
chmod 755 /usr/bin/{systemctl,runuser}
ln -s runuser /usr/bin/systemd-run
echo inactive >/run/fixture/state
echo enabled >/run/fixture/enabled
# The HTTPS endpoint and both proxy listeners exist only in the guest network namespace.
mkdir -p /etc/ssl/certs
cat >/etc/ssl/openssl.cnf <<'EOF'
[req]
distinguished_name = dn
[dn]
EOF
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
    -subj /CN=example.com -addext subjectAltName=DNS:example.com -keyout /run/key.pem \
    -out /etc/ssl/certs/ca-certificates.crt >/dev/null 2>&1
export CURL_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt
ln -s "$CURL_CA_BUNDLE" /etc/ssl/cert.pem
openssl s_server -quiet -www -accept 127.0.0.1:443 -key /run/key.pem -cert "$CURL_CA_BUNDLE" \
    </dev/null >/run/fixture/https.log 2>&1 &
cat >/etc/sing-box/config.json <<'EOF'
{
  "inbounds": [{"type":"mixed","listen":"127.0.0.1","listen_port":17890}],
  "outbounds": [{"type":"direct","tag":"direct"}],
  "route": {"rules":[{"domain":["example.com"],"action":"route","outbound":"direct","override_address":"127.0.0.1"}]}
}
EOF
probe() {
    curl --disable --noproxy '' --proxy "socks5h://127.0.0.1:$1" --retry 3 --retry-connrefused \
        --retry-delay 1 --max-time 4 -fsS -o /dev/null https://example.com/ || { cat /run/fixture/core.log >&2; return 1; }
}
sed s/17890/17891/ /etc/sing-box/config.json >/root/other.json
cp /template.service /etc/systemd/system/sing-box.service
# The tools mounted at /tools are supplied by Arch, outside the guest's empty package DB.
pacman -Udd --noconfirm /initial.pkg.tar.zst
sbm init --yes --no-input
sbm profile import /root/other.json --name retained --no-input
current=$(pacman -Q sing-box-manager)
sha256sum /etc/sbm/systemd.json /etc/sbm/control.json /etc/systemd/system/sing-box.service.d/90-sbm.conf >/run/unchanged
pacman -Udd --noconfirm /upgrade.pkg.tar.zst
updated=$(pacman -Q sing-box-manager)
[[ $(vercmp "${updated##* }" "${current##* }") == 1 ]]
sha256sum -c /run/unchanged
sbm profile select retained --no-input
# A failing hook must prevent package removal and leave the active configuration intact.
mv /etc/sing-box/config.json /run/original.json
echo '{invalid' >/etc/sing-box/config.json
if pacman -R --noconfirm sing-box-manager; then exit 1; fi
pacman -Q sing-box-manager
sha256sum -c /run/unchanged
mv /run/original.json /etc/sing-box/config.json
systemctl restart
probe 17891
# The local service and API are healthy. The requested HTTPS port is closed.
if sbm profile select original --yes --no-input --url https://example.com:444/; then exit 1; fi
[[ $(readlink /etc/sbm/active) == */original ]]
sbm profile select retained --yes --no-input
sbm profile select retained --check --no-input
pacman -R --noconfirm sing-box-manager
cmp /template.service /etc/systemd/system/sing-box.service
[[ $(cat /run/fixture/state) == active && $(cat /run/fixture/enabled) == enabled ]]
probe 17890
systemctl stop
[[ ! -e /etc/systemd/system/sing-box.service.d/90-sbm.conf && ! -L /etc/sbm/active && ! -e /etc/sbm/control.json ]]
library=/etc/sbm/profiles/sing-box.service/retained
[[ -s $library/config.json && -s $library/.sbm-profile && ! -x /usr/bin/sbm ]]
# Exercise auto-creation and removal after an operator has started and enabled the new unit.
rm /etc/systemd/system/sing-box.service
echo disabled >/run/fixture/enabled
pacman -Udd --noconfirm /upgrade.pkg.tar.zst
sbm init --yes --no-input
[[ -s /etc/systemd/system/sing-box.service && -s $library/.sbm-profile ]]
systemctl restart
probe 17890
echo enabled >/run/fixture/enabled
pacman -R --noconfirm sing-box-manager
[[ $(cat /run/fixture/state) == inactive && $(cat /run/fixture/enabled) == disabled ]]
[[ ! -e /etc/systemd/system/sing-box.service && ! -e /etc/sbm/systemd.json && ! -L /etc/sbm/active ]]
[[ -s $library/config.json && -s $library/.sbm-profile ]]
echo 'Arch package lifecycle passed'
GUEST
