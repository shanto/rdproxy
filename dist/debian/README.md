# Debian/Ubuntu packaging for rdproxy

Builds a binary `.deb` with only Go and `dpkg-deb` (no debhelper needed).

## Build

```sh
./dist/debian/build-deb.sh
# -> dist/rdproxy_0.3.2-1_amd64.deb
```

For a non-native architecture (requires Go cross-compilation support):

```sh
GOARCH=arm64 ./dist/debian/build-deb.sh
```

Override the package version with `VERSION=0.3.3-1`.

## Install

```sh
sudo dpkg -i dist/rdproxy_0.3.2-1_amd64.deb
```

`postinst` reloads systemd, enables `rdproxy.service`, and restarts it. The
proxy listens on `/run/redis/redis.sock` and connects to Valkey at
`/run/valkey/valkey-server.sock` (see `/etc/valkey/rdproxy.conf`).

## Uninstall

```sh
sudo dpkg -r rdproxy
```

Purging removes the conffile:

```sh
sudo dpkg -P rdproxy
```
