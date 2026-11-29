#!/usr/bin/env bash
# ============================================================
# Fakaka 停止脚本（服务器上运行）
#
# 用法（在 /opt/fakaka 下）：
#   bash stop.sh        # 停止容器（保留容器与数据，重启快）
#   bash stop.sh down   # 停止并删除容器（数据卷 data/ 仍保留在磁盘）
#   bash stop.sh status # 查看当前状态
#
# 任何模式都不会删除 data/（SQLite 数据库、上传文件、日志）。
# 若确实要清空数据，请先备份，再手动删除 data/ 目录——脚本刻意不提供这个入口。
# ============================================================
set -euo pipefail

APP_DIR="${FAKAKA_APP_DIR:-/opt/fakaka}"
cd "$APP_DIR"
COMPOSE="docker compose -f docker-compose.prod.yml"

case "${1:-stop}" in
  stop)
    echo "==> 停止 Fakaka（容器保留，数据不受影响）..."
    $COMPOSE stop
    echo "==> 已停止。重新启动：$COMPOSE start"
    ;;
  down)
    echo "==> 停止并移除容器（data/ 数据保留在磁盘）..."
    $COMPOSE down
    echo "==> 已移除容器。"
    echo "    数据仍在 ${APP_DIR}/data/，如需长期停运建议先打包备份："
    echo "    tar czf ~/fakaka-data-$(date +%F).tar.gz -C ${APP_DIR} data"
    ;;
  status)
    $COMPOSE ps
    ;;
  *)
    echo "用法: bash stop.sh [stop|down|status]" >&2
    exit 1
    ;;
esac
