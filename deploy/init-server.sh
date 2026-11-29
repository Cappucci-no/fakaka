#!/usr/bin/env bash
# ============================================================
# Fakaka 服务器初始化脚本（每台服务器只跑一次，root 权限）
#
# 做四件事：
#   1. 安装 Docker + compose 插件（已装则跳过；国内网络可用 CN_MIRROR=1 走阿里云源）
#   2. 启动并设置开机自启
#   3. 创建 /opt/fakaka 部署目录结构（含 SQLite 持久化目录 data/）
#   4. （可选防火墙）提示放行端口
#
# 用法：
#   sudo bash init-server.sh              # 国际网络
#   sudo CN_MIRROR=1 bash init-server.sh  # 国内网络（get.docker.com 阿里云镜像源）
# ============================================================
set -euo pipefail

[[ $EUID -eq 0 ]] || { echo "错误：请用 sudo / root 运行" >&2; exit 1; }

APP_DIR="${FAKAKA_APP_DIR:-/opt/fakaka}"

# ---- 1. Docker ----
if command -v docker >/dev/null 2>&1; then
  echo "==> Docker 已安装：$(docker --version)"
else
  echo "==> 安装 Docker ..."
  if [[ "${CN_MIRROR:-0}" == "1" ]]; then
    curl -fsSL "https://get.docker.com" | sh -s -- --mirror Aliyun
  else
    curl -fsSL "https://get.docker.com" | sh
  fi
fi

# ---- 2. 启动 & 自启 ----
systemctl enable --now docker
echo "==> Docker 服务已启动并设置开机自启"

# compose 插件检查（get.docker.com 默认会装 docker-compose-plugin）
if ! docker compose version >/dev/null 2>&1; then
  echo "错误：docker compose 插件不可用，请检查 docker-compose-plugin 是否安装" >&2
  exit 1
fi

# ---- 3. 部署目录结构 ----
# data/db 存 SQLite 数据库文件，是全站核心数据；uploads/logs 同样持久化。
mkdir -p "$APP_DIR"/{releases,data/db,data/uploads,data/logs,data/autopay}
echo "==> 部署目录就绪："
find "$APP_DIR" -maxdepth 2 -type d | sort

# ---- 3.5 Docker 网络（与 deploy/caddy 前置反代共享）----
if docker network inspect fakaka-net >/dev/null 2>&1; then
  echo "==> Docker 网络 fakaka-net 已存在"
else
  docker network create fakaka-net
  echo "==> 已创建 Docker 网络 fakaka-net"
fi

# ---- 4. 防火墙提示（不自动改防火墙，避免误伤 SSH）----
if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
  echo
  echo "!! 检测到 ufw 已启用。对外暴露商城端口时执行（APP_PORT 默认 8080）："
  echo "   sudo ufw allow 8080/tcp"
fi

echo
echo "==> 初始化完成。下一步：上传构建产物后进入 $APP_DIR 执行 deploy.sh"
