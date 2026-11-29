#!/usr/bin/env bash
# ============================================================
# Fakaka 部署 / 升级脚本（服务器上运行）
#
# 用法（在 /opt/fakaka 下）：
#   bash deploy.sh              # 使用 releases/ 里最新的镜像包
#   bash deploy.sh v1.2.0       # 指定版本（releases/fakaka-server-v1.2.0.tar.gz）
#
# 脚本会：
#   1. docker load 载入镜像
#   2. 首次部署时从模板生成 .env（写入本次版本）与 config.yml
#      （三个密钥用 openssl rand 随机生成、redis 指向容器、release 模式）
#   3. docker compose up -d 拉起 / 滚动更新
#   4. 轮询 /health 直到服务就绪
#
# 安全说明：脚本绝不触碰 data/ 目录，升级期间 SQLite 数据原样保留。
# ============================================================
set -euo pipefail

APP_DIR="${FAKAKA_APP_DIR:-/opt/fakaka}"
cd "$APP_DIR"

# ---- 0. 前置检查 ----
[[ -f docker-compose.prod.yml ]] || { echo "错误：$APP_DIR 下没有 docker-compose.prod.yml，请先解压部署包" >&2; exit 1; }

VERSION="${1:-}"
if [[ -z "$VERSION" ]]; then
  TARBALL="$(ls -1t releases/fakaka-server-*.tar.gz 2>/dev/null | head -1 || true)"
  [[ -n "$TARBALL" ]] || { echo "错误：releases/ 下没有镜像包，请先上传构建产物" >&2; exit 1; }
else
  TARBALL="releases/fakaka-server-${VERSION}.tar.gz"
  [[ -f "$TARBALL" ]] || { echo "错误：找不到 $TARBALL" >&2; exit 1; }
fi
# 从文件名还原版本号，避免手打不一致
VERSION="$(basename "$TARBALL")"
VERSION="${VERSION#fakaka-server-}"; VERSION="${VERSION%.tar.gz}"

echo "==> 部署版本: ${VERSION}"

# ---- 1. 载入镜像 ----
echo "==> docker load ${TARBALL} ..."
docker load -i "$TARBALL"

# ---- 2. 首次部署：生成 .env 与 config.yml ----
mkdir -p data/db data/uploads data/logs

if [[ ! -f .env ]]; then
  cp .env.example .env
fi
# 每次部署同步版本号到 .env（compose 从这里读取 image tag）
sed -i "s/^APP_VERSION=.*/APP_VERSION=${VERSION}/" .env

if [[ ! -f config.yml ]]; then
  echo "==> 首次部署：生成 config.yml（密钥随机生成，请妥善保管）"
  cp config.yml.example config.yml
  sed -i "s|secret_key: your-secret-key-change-in-production-please|secret_key: $(openssl rand -hex 32)|" config.yml
  sed -i "s|secret: your-secret-key-change-in-production-please|secret: $(openssl rand -hex 32)|"   config.yml
  sed -i "s|secret: user-secret-key-change-in-production-please|secret: $(openssl rand -hex 32)|"  config.yml
  # redis 走 compose 网络内的容器名；生产用 release 模式
  sed -i "s|host: 127.0.0.1|host: fakaka-redis|"     config.yml
  sed -i "s|mode: debug|mode: release|"              config.yml
  # Docker 反代场景：信任 compose 网络网段（Caddy/Nginx 容器取真实客户端 IP 用）。
  # 若你的反代在宿主机或其他网段，请按 config.yml 内注释收窄到真实代理地址。
  sed -i "s|- 127.0.0.1/32|- 127.0.0.1/32\n    - 172.16.0.0/12|" config.yml
  echo "==> config.yml 已生成。注意：如需自定义域名/支付/上游等配置，启动前先编辑它"
fi

# ---- 3. 拉起服务 ----
echo "==> docker compose up -d ..."
docker compose -f docker-compose.prod.yml up -d

# ---- 4. 健康检查 ----
# shellcheck disable=SC1091
source .env
PORT="${APP_PORT:-8080}"
printf "==> 等待服务就绪 "
for _ in $(seq 1 30); do
  if curl -fsS "http://127.0.0.1:${PORT}/health" >/dev/null 2>&1; then
    echo " OK"
    echo
    echo "==> 部署成功 ✅  版本 ${VERSION}"
    echo "    商城地址:   http://<服务器IP>:${PORT}"
    echo "    管理后台:   http://<服务器IP>:${PORT}/admin"
    echo "    查看日志:   docker compose -f ${APP_DIR}/docker-compose.prod.yml logs -f server"
    echo
    echo "    提醒：SQLite 数据在 ${APP_DIR}/data/db，升级/迁移前先备份："
    echo "          tar czf ~/fakaka-data-$(date +%F).tar.gz -C ${APP_DIR} data"
    exit 0
  fi
  printf "."
  sleep 2
done

echo
echo "!! 60 秒内 /health 未就绪，请排查日志：" >&2
echo "   docker compose -f ${APP_DIR}/docker-compose.prod.yml logs --tail 100 server" >&2
exit 1
