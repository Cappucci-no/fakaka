# ============================================================
# Fakaka 全书运维入口
#
#   make build     构建全部镜像（server + autopay）
#   make up        先确保网络存在，再拉起全部服务
#   make ps        查看服务状态
#   make help      列出全部目标
#
# 所有目标都只是 docker compose 的薄封装，不隐藏任何参数；
# 需要更细的控制时直接用 docker compose 即可。
# ============================================================

SHELL   := /bin/bash
COMPOSE := docker compose
NETWORK := fakaka-net

.DEFAULT_GOAL := help

.PHONY: help env network build build-server build-autopay up down restart ps \
        logs logs-server logs-autopay rebuild shell-server shell-autopay clean

help: ## 显示可用目标
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

env: ## 缺少 .env 时从模板复制（不会覆盖已有文件）
	@test -f .env || { cp .env.example .env; echo "已生成 .env，按需填写 ADMIN_PASSWORD / PROXY 等再启动"; }

network: ## 确保 fakaka-net 存在
	@docker network inspect $(NETWORK) >/dev/null 2>&1 || docker network create $(NETWORK)

build: build-server build-autopay ## 构建全部镜像

build-server: ## 只构建主站镜像
	$(COMPOSE) build server

build-autopay: ## 只构建执行端镜像（首次含 Chromium + PyTorch，耗时较长）
	$(COMPOSE) build autopay

up: network env ## 拉起全部服务
	$(COMPOSE) up -d

down: ## 停止并移除容器（保留卷）
	$(COMPOSE) down

restart: ## 重启全部服务
	$(COMPOSE) restart

ps: ## 查看服务状态
	$(COMPOSE) ps

logs: ## 跟踪全部日志
	$(COMPOSE) logs -f --tail=100

logs-server: ## 跟踪主站日志
	$(COMPOSE) logs -f --tail=200 server

logs-autopay: ## 跟踪执行端日志
	$(COMPOSE) logs -f --tail=200 autopay

rebuild: ## 重新构建并替换全部服务
	$(COMPOSE) up -d --build

shell-server: ## 进入主站容器
	$(COMPOSE) exec server sh

shell-autopay: ## 进入执行端容器
	$(COMPOSE) exec autopay bash

clean: ## 删除容器与网络（不删卷，数据保留）
	$(COMPOSE) down --remove-orphans
