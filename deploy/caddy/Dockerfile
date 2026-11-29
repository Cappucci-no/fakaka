# 带插件的 Caddy：官方镜像不含 alidns，需要用 builder 镜像现场编译。
# 升级大版本只需改这两个基础镜像的 tag。
FROM caddy:2-builder AS builder

RUN xcaddy build --with github.com/caddy-dns/alidns

FROM caddy:2-alpine

COPY --from=builder /usr/bin/caddy /usr/bin/caddy
