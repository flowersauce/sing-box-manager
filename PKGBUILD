# Maintainer: flowersauce (https://github.com/flowersauce)
pkgname=sing-box-manager
_version=0.1.0-rc.2
# Keep the RC suffix attached so pacman sorts it before the final release.
pkgver=${_version/-rc./rc}
pkgrel=14
pkgdesc='CLI manager for the sing-box system service'
arch=('x86_64' 'aarch64')
url='https://github.com/flowersauce/sing-box-manager'
license=('MIT')
depends=('sing-box>=1.14' 'glibc' 'systemd' 'acl' 'curl' 'util-linux' 'coreutils' 'sudo')
makedepends=('go>=1.25')
checkdepends=('jq')
options=('!debug')
source=("$pkgname-$_version.tar.gz::$url/archive/refs/tags/v$_version.tar.gz")
sha256sums=('1c0e753161024339e8e69a028476f4348d708137bc993d25a3fca9ed3dd184f3')

_go_env() {
    export GOPATH="$srcdir/go"
    export GOMODCACHE="$GOPATH/pkg/mod"
    export GOCACHE="$srcdir/go-build"
    export GOTOOLCHAIN=local
}

prepare() {
    cd "$srcdir/$pkgname-$_version"
    _go_env
    go mod download -modcacherw
}

build() {
    cd "$srcdir/$pkgname-$_version"
    _go_env
    # PIE uses glibc's ELF loader; the Go code itself remains CGO-free.
    CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false -buildmode=pie \
        -ldflags="-s -w -bindnow -X main.version=$_version" -o "$srcdir/sbm" ./cmd/sbm
}

check() {
    cd "$srcdir/$pkgname-$_version"
    _go_env
    go test -count=1 -timeout 3m ./...
}

package() {
    cd "$srcdir/$pkgname-$_version"
    install -Dm755 "$srcdir/sbm" "$pkgdir/usr/bin/sbm"
    install -Dm644 packaging/arch/sbm-remove.hook \
        "$pkgdir/usr/share/libalpm/hooks/50-sbm-remove.hook"
    install -Dm644 packaging/completions/sbm.bash "$pkgdir/usr/share/bash-completion/completions/sbm"
    install -Dm644 packaging/completions/_sbm "$pkgdir/usr/share/zsh/site-functions/_sbm"
    install -Dm644 packaging/completions/sbm.fish "$pkgdir/usr/share/fish/vendor_completions.d/sbm.fish"
    install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"
}
