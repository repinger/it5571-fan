pkgname=it5571-fan
pkgver=0.1.0
pkgrel=1
pkgdesc='Userspace fan monitor and controller for ITE IT5571 Super I/O EC laptops via /dev/port'
arch=('x86_64')
url='https://github.com/repinger/it5571-fan'
license=('GPL-2.0-only')
depends=('glibc')
makedepends=('go')
backup=('etc/it5571-fan/platforms.yaml')
source=()
sha256sums=()

build() {
  cd "$startdir"
  export CGO_CPPFLAGS="${CPPFLAGS}"
  export CGO_CFLAGS="${CFLAGS}"
  export CGO_CXXFLAGS="${CXXFLAGS}"
  export CGO_LDFLAGS="${LDFLAGS}"
  export GOFLAGS="-buildmode=pie -trimpath -ldflags=-linkmode=external -mod=readonly -modcacherw"

  go build -o "$srcdir/$pkgname" ./cmd/it5571-fan
}

check() {
  cd "$startdir"
  go test ./cmd/... ./internal/...
}

package() {
  install -Dm755 "$srcdir/$pkgname" "$pkgdir/usr/bin/$pkgname"
  install -Dm644 "$startdir/platforms.yaml" "$pkgdir/etc/$pkgname/platforms.yaml"
  install -Dm644 "$startdir/README.md" "$pkgdir/usr/share/doc/$pkgname/README.md"
}
