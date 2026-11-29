#!/usr/bin/env bash
# ============================================================
# Fakaka 构建脚本（本地开发机 / CI 运行，不要在服务器上跑）
#
# 做三件事：
#   1. docker build 出 fakaka/server 镜像（含 admin/user 两个 SPA）
#   2. docker save + gzip 导出为镜像 tar
#   3. 把服务器需要的全部文件（编排/配置模板/脚本）打成一个部署包
#      → 产物统一放在 deploy/dist/<版本>/ 下，整个目录 scp 即可
#
# 用法：
#   bash deploy/build.sh                       # 版本号 = git 短 SHA
#   bash deploy/build.sh v1.2.0                # 指定版本号
#   bash deploy/build.sh v1.2.0 --platform linux/amd64
#                                              # 本机 arm64、服务器 x86 时用
#                                              # （走 buildx，需 docker buildx）
#
# 产物：
#   deploy/dist/<版本>/fakaka-server-<版本>.tar.gz   # 镜像（较大）
#   deploy/dist/<版本>/fakaka-deploy-<版本>.tar.gz   # 编排+配置+脚本
# ============================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# ---- 参数解析：第一个非 --platform 参数视为版本号 ----
VERSION=""
PLATFORM=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --platform)
      [[ $# -ge 2 ]] || { echo "错误：--platform 需要一个值，如 --platform linux/amd64" >&2; exit 1; }
      PLATFORM="$2"; shift 2 ;;
    --platform=*)
      PLATFORM="${1#*=}"; shift ;;
    *)
      if [[ -z "$VERSION" ]]; then VERSION="$1"; shift; else
        echo "错误：多余参数 $1" >&2; exit 1
      fi ;;
  esac
done
[[ -z "$VERSION" ]] && VERSION="$(git rev-parse --short HEAD)"

IMAGE="fakaka/server:${VERSION}"
DIST_DIR="deploy/dist/${VERSION}"

echo "==> 版本: ${VERSION}"
[[ -n "$PLATFORM" ]] && echo "==> 目标平台: ${PLATFORM}"

# ---- 1. 构建镜像 ----
# 指定 --platform 时走 buildx 跨架构构建（Go/Node 官方镜像均为多平台），
# 否则直接本机 docker build。
if [[ -n "$PLATFORM" ]]; then
  docker buildx build \
    --platform "$PLATFORM" \
    --build-arg "APP_VERSION=${VERSION}" \
    -t "$IMAGE" -t "fakaka/server:latest" \
    --load \
    -f Dockerfile .
else
  docker build \
    --build-arg "APP_VERSION=${VERSION}" \
    -t "$IMAGE" -t "fakaka/server:latest" \
    -f Dockerfile .
fi

# ---- 2. 导出镜像 tar ----
mkdir -p "$DIST_DIR"
echo "==> 导出镜像 ${IMAGE} ..."
docker save "$IMAGE" | gzip > "${DIST_DIR}/fakaka-server-${VERSION}.tar.gz"

# ---- 3. 打包部署包（服务器侧的全部文件）----
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
cp deploy/docker-compose.prod.yml deploy/.env.example config.yml.example "$STAGE/"
cp deploy/init-server.sh deploy/deploy.sh deploy/stop.sh "$STAGE/"
chmod +x "$STAGE"/*.sh
tar -czf "${DIST_DIR}/fakaka-deploy-${VERSION}.tar.gz" -C "$STAGE" .

# ---- 完成，输出上传指引 ----
echo
echo "==> 构建完成，产物在 ${DIST_DIR}/ ："
ls -lh "$DIST_DIR"
cat <<EOF

==> 上传并部署（把 user@server 换成你的服务器）：
    scp -r ${DIST_DIR} user@server:/tmp/fakaka-release-${VERSION}

    # 服务器上（首次部署先跑初始化脚本）：
    ssh user@server
    sudo bash /tmp/fakaka-release-${VERSION}/init-server.sh
    sudo mkdir -p /opt/fakaka/releases
    sudo tar xzf /tmp/fakaka-release-${VERSION}/fakaka-deploy-${VERSION}.tar.gz -C /opt/fakaka
    sudo mv /tmp/fakaka-release-${VERSION}/fakaka-server-${VERSION}.tar.gz /opt/fakaka/releases/
    cd /opt/fakaka && sudo bash deploy.sh ${VERSION}
EOF
