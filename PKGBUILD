# Local package, built from this checkout.
pkgname=sing-box-manager
_version=0.1.0-rc.2
# Keep the RC suffix attached so pacman sorts it before the final release.
pkgver=${_version/-rc./rc}
pkgrel=13
pkgdesc='CLI manager for the sing-box system service'
arch=('x86_64' 'aarch64')
url='https://github.com/flowersauce/sing-box-manager'
license=('MIT')
depends=('systemd' 'acl' 'curl' 'util-linux' 'coreutils' 'sudo')
optdepends=('sing-box>=1.14: core required for initialization')
makedepends=('go')
options=('!debug')

build() {
    cd "$startdir"
    CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false \
        -ldflags="-s -w -X main.version=$_version" -o "$srcdir/sbm" ./cmd/sbm
}

package() {
    install -Dm755 "$srcdir/sbm" "$pkgdir/usr/bin/sbm"
    install -Dm644 "$startdir/packaging/arch/sbm-remove.hook" \
        "$pkgdir/usr/share/libalpm/hooks/50-sbm-remove.hook"
    install -Dm644 "$startdir/packaging/completions/sbm.bash" "$pkgdir/usr/share/bash-completion/completions/sbm"
    install -Dm644 "$startdir/packaging/completions/_sbm" "$pkgdir/usr/share/zsh/site-functions/_sbm"
    install -Dm644 "$startdir/packaging/completions/sbm.fish" "$pkgdir/usr/share/fish/vendor_completions.d/sbm.fish"
    install -Dm644 "$startdir/LICENSE" "$pkgdir/usr/share/licenses/$pkgname/LICENSE"
}
