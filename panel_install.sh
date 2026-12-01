#!/bin/bash
set -e

# 尽量使用 UTF-8 语言环境（老版本 bash 解析中文提示需要）
export LANG=en_US.UTF-8

# GitHub repo used for release downloads
REPO="Fyzzp0o0/RePanel"

# 固定版本号（Release 构建时自动填充，留空则获取最新版）
PINNED_VERSION=""

# 镜像加速配置（可由面板传入或交互式询问）
PROXY_ENABLED="${PROXY_ENABLED:-}"
PROXY_URL="${PROXY_URL:-}"
DEFAULT_PANEL_DEPLOY_DIR="/opt/flyx-panel"
PANEL_SERVICE="${FLYX_PANEL_SERVICE:-flyx-panel}"
PANEL_NGINX_CONF="${FLYX_NGINX_DIR:-/etc/nginx/sites-available}/flyx-panel"
PANEL_CADDYFILE="/etc/caddy/Caddyfile"
PANEL_SCRIPT_PATH="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"

# GitHub 加速
maybe_proxy_url() {
  local url="$1"

  if [[ "$PROXY_ENABLED" == "false" ]]; then
    echo "$url"
    return
  fi

  local proxy="${PROXY_URL:-gcode.hostcentral.cc}"

  if [[ "$proxy" == https://* || "$proxy" == http://* ]]; then
    proxy="${proxy%/}"
  else
    proxy="https://${proxy%/}"
  fi

  echo "${proxy}/${url}"
}

ask_proxy_config() {
  if [[ -n "$PROXY_ENABLED" ]]; then
    return
  fi

  if [[ -n "$PROXY_URL" ]]; then
    PROXY_ENABLED="true"
    return
  fi

  echo ""
  echo "==============================================="
  echo "           GitHub 加速配置"
  echo "==============================================="
  if ! read -r -p "是否开启 GitHub 加速? (Y/n): " proxy_choice; then
    proxy_choice=""
  fi
  case "${proxy_choice:-y}" in
    n|N|no|NO)
      PROXY_ENABLED="false"
      PROXY_URL=""
      ;;
    *)
      PROXY_ENABLED="true"
      if ! read -r -p "加速地址 (回车使用默认 gcode.hostcentral.cc): " proxy_url; then
        proxy_url=""
      fi
      PROXY_URL="${proxy_url:-gcode.hostcentral.cc}"
      ;;
  esac
}

# 系统架构
get_architecture() {
  local arch
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) echo "amd64" ;;
  esac
}

# 版本解析
resolve_latest_release_tag() {
  local url
  url="$(maybe_proxy_url "https://api.github.com/repos/${REPO}/releases/latest")"
  curl -fsSL --connect-timeout 10 "$url" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1
}

resolve_version() {
  local version
  if [[ -n "${FLYX_VERSION:-}" ]]; then
    version="$FLYX_VERSION"
  elif [[ -n "${FLUX_VERSION:-}" ]]; then
    version="$FLUX_VERSION"
  elif [[ -n "$PINNED_VERSION" ]]; then
    version="$PINNED_VERSION"
  else
    version="$(resolve_latest_release_tag)"
    if [[ -z "$version" ]]; then
      echo "❌ 无法获取最新版本号，请检查网络或手动设置 PINNED_VERSION" >&2
      exit 1
    fi
  fi
  echo "$version"
}

# 发布资源下载地址
release_asset_url() {
  local version="$1" filename="$2"
  maybe_proxy_url "https://github.com/${REPO}/releases/download/${version}/${filename}"
}

# 下载并校验发布资源
download_and_verify() {
  local version="$1" filename="$2" dest="$3"
  local url checksum expected actual

  url="$(release_asset_url "$version" "$filename")"
  echo "📥 下载 $filename ($version)..."
  curl -fL --connect-timeout 15 --retry 3 -o "$dest" "$url"

  echo "🔐 校验 $filename ..."
  checksum="$(curl -fsSL --connect-timeout 15 --retry 3 "$(release_asset_url "$version" "$filename.sha256")" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')"
  actual="$(sha256sum "$dest" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')"
  if [[ "$checksum" != "$actual" ]]; then
    echo "❌ $filename 校验失败（期望 ${checksum}，实际 ${actual}）" >&2
    rm -f "$dest"
    return 1
  fi
}

# .env 管理
upsert_env_var() {
  local file="$1" key="$2" value="$3" tmp
  tmp="$(mktemp)"
  touch "$file"
  if grep -q "^${key}=" "$file"; then
    sed "s|^${key}=.*|${key}=${value}|" "$file" > "$tmp"
  else
    cat "$file" > "$tmp"
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
  fi
  mv "$tmp" "$file"
  chmod 600 "$file"
}

remove_env_var() {
  local file="$1" key="$2" tmp
  tmp="$(mktemp)"
  touch "$file"
  sed "/^${key}=/d" "$file" > "$tmp"
  mv "$tmp" "$file"
}

get_env_var() {
  local file="$1" key="$2"
  sed -n "s|^${key}=||p" "$file" | tail -n 1
}

generate_random() {
  local length="${1:-32}"
  # LC_ALL=C 让 tr 按字节处理 /dev/urandom，避免 macOS 下的非法字节报错
  LC_ALL=C tr -dc 'A-Za-z0-9' < /dev/urandom | head -c "$length" 2>/dev/null || date +%s | sha256sum | head -c "$length"
}

# 端口与部署目录
port_in_use() {
  local port="$1"
  if command -v ss >/dev/null 2>&1; then
    ss -tuln | grep -q ":${port} " && return 0 || return 1
  elif command -v netstat >/dev/null 2>&1; then
    netstat -tuln | grep -q ":${port} " && return 0 || return 1
  fi
  return 1
}

next_free_port() {
  local port="$1"
  while port_in_use "$port"; do
    port=$((port + 1))
  done
  echo "$port"
}

read_panel_port() {
  local key="$1" fallback="$2"
  local port="${!key:-}"
  if [[ -z "$port" ]]; then
    port="$(get_env_var "$DEPLOY_DIR/.env" "$key")"
  fi
  port="${port:-$fallback}"
  echo "$port"
}

resolve_deploy_dir() {
  DEPLOY_DIR="${PANEL_DEPLOY_DIR:-$DEFAULT_PANEL_DEPLOY_DIR}"
  if [[ -n "$PANEL_DEPLOY_DIR" ]]; then
    echo "ℹ️ 部署目录（PANEL_DEPLOY_DIR）: $DEPLOY_DIR"
    return
  fi
  if [[ -d "$DEPLOY_DIR" ]] && [[ -f "$DEPLOY_DIR/.env" ]]; then
    echo "ℹ️ 检测到已有面板部署目录: $DEPLOY_DIR"
    return
  fi
  if ! read -r -p "部署目录 [$DEPLOY_DIR]: " input; then
    input=""
  fi
  if [[ -n "$input" ]]; then
    DEPLOY_DIR="$input"
  fi
  case "$DEPLOY_DIR" in
    /*) ;;
    *) echo "❌ 部署目录必须是绝对路径" >&2; exit 1 ;;
  esac
}

# 健康检查
wait_for_backend_healthy() {
  local backend_port="$1" tries=60
  for _ in $(seq 1 "$tries"); do
    if curl -fsS "http://127.0.0.1:${backend_port}/flow/test" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

wait_for_frontend_healthy() {
  local frontend_port="$1" tries=60
  for _ in $(seq 1 "$tries"); do
    if curl -fsS "http://127.0.0.1:${frontend_port}/" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

# 依赖安装（只检查实际命令；ca-certificates 是软件包而非命令，
# 由 curl 作为依赖自动带入，不能放进 command -v 检查）
ensure_apt_packages() {
  local missing=()
  for cmd in curl tar gzip; do
    command -v "$cmd" >/dev/null 2>&1 || missing+=("$cmd")
  done
  if [[ ${#missing[@]} -gt 0 ]] && command -v apt-get >/dev/null 2>&1; then
    echo "📦 安装依赖: ${missing[*]} ..."
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "${missing[@]}"
  fi
  for cmd in "${missing[@]}"; do
    command -v "$cmd" >/dev/null 2>&1 || { echo "❌ 缺少命令 ${cmd}，请手动安装" >&2; exit 1; }
  done
}

install_nginx() {
  if ! command -v nginx >/dev/null 2>&1; then
    echo "📦 安装 nginx ..."
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nginx
  fi
  if ! systemctl is-active --quiet nginx; then
    systemctl enable --now nginx
  fi
}

write_nginx_site() {
  local backend_port="$1" frontend_port="$2"
  cat > "${FLYX_NGINX_DIR:-/etc/nginx/sites-available}/flyx-panel" <<NGINXEOF
# FLYX 面板站点（由 panel_install.sh 生成）
server {
    listen ${frontend_port} default_server;
    listen [::]:${frontend_port} default_server;
    server_name _;
    root ${DEPLOY_DIR}/web;
    index index.html;

    # PWA 和 Service Worker 不缓存
    location ~* (sw\.js|service-worker\.js|workbox-.*\.js|manifest\.webmanifest)$ {
        add_header Cache-Control "no-cache, no-store, must-revalidate";
        add_header Pragma "no-cache";
        add_header Expires "0";
        try_files \$uri =404;
    }

    # 静态文件缓存
    location ~* \.(js|css|png|jpg|jpeg|gif|ico|svg)$ {
        expires 30d;
        add_header Cache-Control "public, immutable";
    }

    # HTML 文件不缓存
    location ~* \.(?:htm|html)$ {
        add_header Cache-Control "no-cache, no-store, must-revalidate";
        add_header Pragma "no-cache";
        add_header Expires "0";
        try_files \$uri \$uri/ /index.html;
    }

    # React Router 的 history 模式支持
    location / {
        try_files \$uri \$uri/ /index.html;
    }

    # API 流式诊断（SSE）
    location = /api/v1/tunnel/diagnose/stream {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_http_version 1.1;
        proxy_buffering off;
        proxy_cache off;
        chunked_transfer_encoding on;
        proxy_read_timeout 120s;
        proxy_send_timeout 120s;
        proxy_pass http://127.0.0.1:${backend_port}/api/v1/tunnel/diagnose/stream;
    }

    location = /api/v1/forward/diagnose/stream {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_http_version 1.1;
        proxy_buffering off;
        proxy_cache off;
        chunked_transfer_encoding on;
        proxy_read_timeout 120s;
        proxy_send_timeout 120s;
        proxy_pass http://127.0.0.1:${backend_port}/api/v1/forward/diagnose/stream;
    }

    # 状态页主题包上传（后端上限 32 MiB，nginx 默认只放行 1 MiB）
    location = /api/v1/status-theme/upload {
        client_max_body_size 33m;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_read_timeout 180s;
        proxy_send_timeout 180s;
        proxy_pass http://127.0.0.1:${backend_port}/api/v1/status-theme/upload;
    }

    # 公开状态页：由后端按所选主题提供
    location = /status {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_pass http://127.0.0.1:${backend_port}/status;
    }

    location ^~ /status/ {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_pass http://127.0.0.1:${backend_port}/status/;
    }

    location ^~ /api/v1/ {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        proxy_pass http://127.0.0.1:${backend_port}/api/v1/;
    }

    # 流量与配置上报接口反向代理
    location /flow/upload {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_pass http://127.0.0.1:${backend_port}/flow/upload;
    }

    location /flow/config {
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_pass http://127.0.0.1:${backend_port}/flow/config;
    }

    # WebSocket 代理 - system-info
    location /system-info {
        proxy_pass http://127.0.0.1:${backend_port}/system-info;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }
}
NGINXEOF
}

apply_nginx_site() {
  mkdir -p /etc/nginx/sites-enabled
  ln -sf "$PANEL_NGINX_CONF" /etc/nginx/sites-enabled/flyx-panel
  # 避免默认站点抢占 80 端口影响 Caddy HTTPS
  if [[ -f /etc/nginx/sites-enabled/default ]]; then
    rm -f /etc/nginx/sites-enabled/default
  fi
  nginx -t
  systemctl reload nginx || systemctl restart nginx
}

write_systemd_unit() {
  cat > "${FLYX_SYSTEMD_DIR:-/etc/systemd/system}/${PANEL_SERVICE}.service" <<UNITEOF
[Unit]
Description=FLYX Panel (backend)
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
ExecStart=${DEPLOY_DIR}/bin/paneld
EnvironmentFile=${DEPLOY_DIR}/.env
WorkingDirectory=${DEPLOY_DIR}
Restart=on-failure
RestartSec=3
TimeoutStopSec=30
KillMode=mixed
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
UNITEOF
  systemctl daemon-reload
}

# 部署布局
prepare_panel_dirs() {
  mkdir -p "$DEPLOY_DIR"/{bin,web,data,logs,backups}
  rm -rf "$DEPLOY_DIR/web.new" "$DEPLOY_DIR/web.upgrade.old"
  mkdir -p "$DEPLOY_DIR/web.new"
}

stage_panel_files() {
  local version="$1" arch="$2"
  local tmp
  tmp="$(mktemp -d)"

  download_and_verify "$version" "paneld-linux-${arch}" "$tmp/paneld"
  chmod 0755 "$tmp/paneld"
  download_and_verify "$version" "flyx-frontend.tar.gz" "$tmp/flyx-frontend.tar.gz"
  tar -xzf "$tmp/flyx-frontend.tar.gz" -C "$DEPLOY_DIR/web.new"
  if [[ ! -f "$DEPLOY_DIR/web.new/index.html" ]]; then
    echo "❌ 前端包内容无效（缺少 index.html）" >&2
    rm -rf "$tmp"
    exit 1
  fi

  mv "$tmp/paneld" "$DEPLOY_DIR/bin/paneld"
  chmod 0755 "$DEPLOY_DIR/bin/paneld"
  chown root:root "$DEPLOY_DIR/bin/paneld"

  # 切换前端目录（tar 解压出的文件属主来自打包机，统一归 root）
  rm -rf "$DEPLOY_DIR/web"
  mv "$DEPLOY_DIR/web.new" "$DEPLOY_DIR/web"
  chown -R root:root "$DEPLOY_DIR/web"

  rm -rf "$tmp"
}

# 数据库配置
prepare_postgres() {
  local db_user db_pass db_name
  db_user="${POSTGRES_USER:-flyx_panel}"
  db_pass="${POSTGRES_PASSWORD:-$(generate_random 24)}"
  db_name="${POSTGRES_DB:-flyx_panel}"

  if ! command -v psql >/dev/null 2>&1; then
    echo "📦 安装 PostgreSQL ..."
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq postgresql postgresql-client
  fi
  systemctl enable --now postgresql 2>/dev/null || service postgresql start

  # 创建角色与数据库（幂等）
  sudo -u postgres psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='${db_user}'" | grep -q 1 ||
    sudo -u postgres psql -c "CREATE USER ${db_user} WITH PASSWORD '${db_pass}';"
  sudo -u postgres psql -tAc "SELECT 1 FROM pg_database WHERE datname='${db_name}'" | grep -q 1 ||
    sudo -u postgres createdb -O "${db_user}" "${db_name}"

  POSTGRES_DB="$db_name"
  POSTGRES_USER="$db_user"
  POSTGRES_PASSWORD="$db_pass"
  DATABASE_URL="postgres://${db_user}:${db_pass}@127.0.0.1:5432/${db_name}?sslmode=disable"
}

# 写入 .env
write_panel_env() {
  local db_type="$1" backend_port="$2" frontend_port="$3" version="$4"
  local env_file="$DEPLOY_DIR/.env"

  touch "$env_file"
  chmod 600 "$env_file"
  upsert_env_var "$env_file" "SERVER_ADDR" ":6365"
  upsert_env_var "$env_file" "BACKEND_PORT" "$backend_port"
  upsert_env_var "$env_file" "FRONTEND_PORT" "$frontend_port"
  upsert_env_var "$env_file" "LOG_DIR" "$DEPLOY_DIR/logs"
  upsert_env_var "$env_file" "STATUS_THEMES_DIR" "$DEPLOY_DIR/data/themes"
  upsert_env_var "$env_file" "TZ" "Asia/Shanghai"
  upsert_env_var "$env_file" "FLYX_VERSION" "$version"
  if [[ -z "$(get_env_var "$env_file" "JWT_SECRET")" ]]; then
    upsert_env_var "$env_file" "JWT_SECRET" "$(generate_random 48)"
  fi

  case "$db_type" in
    postgres)
      upsert_env_var "$env_file" "DB_TYPE" "postgres"
      upsert_env_var "$env_file" "DATABASE_URL" "${DATABASE_URL}"
      # DB_PATH 在 postgres 模式下不参与连接，但 JWT 兜底文件等仍按它定位，保留以对齐部署目录
      upsert_env_var "$env_file" "DB_PATH" "$DEPLOY_DIR/data/gost.db"
      ;;
    sqlite)
      upsert_env_var "$env_file" "DB_TYPE" "sqlite"
      upsert_env_var "$env_file" "DB_PATH" "$DEPLOY_DIR/data/gost.db"
      ;;
  esac
}

# 安装面板
install_panel() {
  local version arch backend_port frontend_port db_choice

  if [[ "$(id -u)" -ne 0 ]]; then
    echo "❌ 请以 root 运行此脚本" >&2
    exit 1
  fi
  if ! command -v systemctl >/dev/null 2>&1 || [[ ! -d /run/systemd/system ]]; then
    echo "❌ 未检测到 systemd，面板以 systemd 服务运行，无法继续" >&2
    exit 1
  fi

  ask_proxy_config
  ensure_apt_packages

  resolve_deploy_dir
  echo "📁 部署目录: $DEPLOY_DIR"

  arch="$(get_architecture)"
  version="$(resolve_version)"
  echo "🏷️  安装版本: $version (linux/${arch})"

  # 端口
  backend_port="$(next_free_port "$(read_panel_port BACKEND_PORT 6365)")"
  frontend_port="$(next_free_port "$(read_panel_port FRONTEND_PORT 6366)")"
  if [[ -n "${BACKEND_PORT:-}" ]]; then backend_port="$BACKEND_PORT"; fi
  if [[ -n "${FRONTEND_PORT:-}" ]]; then frontend_port="$FRONTEND_PORT"; fi
  echo "🔌 后端端口: $backend_port / 前端端口: $frontend_port"

  # 数据库
  echo ""
  echo "选择数据库："
  echo "  1) PostgreSQL（本机安装/使用本机实例，推荐）"
  echo "  2) PostgreSQL（连接已有实例，填写连接串）"
  echo "  3) SQLite（单文件，开箱即用）"
  if [[ -n "${DB_TYPE:-}" ]]; then
    case "${DB_TYPE:-}" in
      postgres) db_choice="${DATABASE_URL:+2}" ;;
      sqlite) db_choice="3" ;;
    esac
  fi
  while [[ -z "$db_choice" ]]; do
    if ! read -r -p "请输入选项 [1]: " db_choice; then
      db_choice="1"
    fi
    case "${db_choice:-1}" in
      1|2|3) ;;
      *) db_choice="" ;;
    esac
  done

  case "$db_choice" in
    1)
      prepare_postgres
      DB_TYPE="postgres"
      ;;
    2)
      if [[ -z "${DATABASE_URL:-}" ]]; then
        read -r -p "PostgreSQL 连接串（postgres://用户:密码@主机:5432/库名?sslmode=disable）: " DATABASE_URL
      fi
      [[ -n "$DATABASE_URL" ]] || { echo "❌ 连接串不能为空" >&2; exit 1; }
      DB_TYPE="postgres"
      ;;
    3)
      DB_TYPE="sqlite"
      ;;
  esac

  # 下载与部署
  prepare_panel_dirs
  stage_panel_files "$version" "$arch"
  write_panel_env "$DB_TYPE" "$backend_port" "$frontend_port" "$version"

  # systemd 服务
  write_systemd_unit
  systemctl enable "$PANEL_SERVICE" 2>/dev/null || true
  systemctl restart "$PANEL_SERVICE"
  echo "⏳ 等待后端启动..."
  if ! wait_for_backend_healthy "$backend_port"; then
    echo "❌ 后端健康检查失败，请查看日志: journalctl -u $PANEL_SERVICE -n 100" >&2
    exit 1
  fi
  echo "✅ 后端已启动"

  # nginx
  install_nginx
  write_nginx_site "$backend_port" "$frontend_port"
  apply_nginx_site
  if ! wait_for_frontend_healthy "$frontend_port"; then
    echo "⚠️ 前端健康检查未通过，请检查 nginx: nginx -t && systemctl status nginx" >&2
  fi

  echo ""
  echo "==============================================="
  echo "✅ 面板安装完成"
  echo "   访问地址: http://<服务器IP>:${frontend_port}"
  echo "   默认账号: admin_user / admin_user（首次登录请立即修改）"
  echo "   部署目录: $DEPLOY_DIR"
  echo "   服务管理: systemctl status $PANEL_SERVICE"
  echo "   查看日志: journalctl -u $PANEL_SERVICE -f"
  echo "   面板自升级与一键更新已启用（设置 → 系统与升级）"
  echo "==============================================="
}

# 更新面板
update_panel() {
  local version arch backend_port backup_dir

  if [[ "$(id -u)" -ne 0 ]]; then
    echo "❌ 请以 root 运行此脚本" >&2
    exit 1
  fi
  resolve_deploy_dir
  if [[ ! -f "$DEPLOY_DIR/.env" ]] || [[ ! -f "$DEPLOY_DIR/bin/paneld" ]]; then
    echo "❌ 未检测到 FLYX 面板部署（${DEPLOY_DIR}），请先安装" >&2
    exit 1
  fi

  ask_proxy_config
  arch="$(get_architecture)"
  version="$(resolve_version)"
  current="$(get_env_var "$DEPLOY_DIR/.env" "FLYX_VERSION")"
  echo "🏷️  当前版本: ${current:-未知} → 目标版本: $version"

  if [[ "$current" == "$version" ]]; then
    read -r -p "版本相同，仍要重装该版本吗？(y/N): " confirm || confirm=""
    [[ "$confirm" == "y" || "$confirm" == "Y" ]] || { echo "已取消"; return; }
  fi

  backend_port="$(get_env_var "$DEPLOY_DIR/.env" "BACKEND_PORT")"
  backend_port="${backend_port:-6365}"

  backup_dir="$DEPLOY_DIR/backups/$(date +%Y%m%d%H%M%S)"
  mkdir -p "$backup_dir"
  cp -a "$DEPLOY_DIR/bin" "$backup_dir/bin" 2>/dev/null || true
  cp -a "$DEPLOY_DIR/web" "$backup_dir/web" 2>/dev/null || true
  cp -a "$DEPLOY_DIR/.env" "$backup_dir/.env" 2>/dev/null || true
  echo "💾 已备份到 $backup_dir"

  systemctl stop "$PANEL_SERVICE"
  stage_panel_files "$version" "$arch"
  upsert_env_var "$DEPLOY_DIR/.env" "FLYX_VERSION" "$version"
  systemctl start "$PANEL_SERVICE"
  echo "⏳ 等待后端启动..."
  if ! wait_for_backend_healthy "$backend_port"; then
    echo "❌ 新版本启动失败，回滚到旧版本..."
    systemctl stop "$PANEL_SERVICE" || true
    cp -a "$backup_dir/bin/." "$DEPLOY_DIR/bin/" 2>/dev/null || true
    rm -rf "$DEPLOY_DIR/web"
    cp -a "$backup_dir/web" "$DEPLOY_DIR/web" 2>/dev/null || true
    cp -a "$backup_dir/.env" "$DEPLOY_DIR/.env" 2>/dev/null || true
    systemctl start "$PANEL_SERVICE" || true
    echo "❌ 已回滚，请检查日志: journalctl -u $PANEL_SERVICE -n 100" >&2
    exit 1
  fi
  echo "✅ 更新完成，当前版本: $version"
}

# 卸载面板
uninstall_panel() {
  if [[ "$(id -u)" -ne 0 ]]; then
    echo "❌ 请以 root 运行此脚本" >&2
    exit 1
  fi
  resolve_deploy_dir

  read -r -p "确认卸载 FLYX 面板吗？(y/N): " confirm || confirm=""
  [[ "$confirm" == "y" || "$confirm" == "Y" ]] || { echo "已取消"; return; }

  if systemctl list-unit-files "$PANEL_SERVICE.service" 2>/dev/null | grep -q "$PANEL_SERVICE"; then
    systemctl disable --now "$PANEL_SERVICE" 2>/dev/null || true
  fi
  rm -f "${FLYX_SYSTEMD_DIR:-/etc/systemd/system}/${PANEL_SERVICE}.service"
  systemctl daemon-reload

  rm -f /etc/nginx/sites-enabled/flyx-panel "$PANEL_NGINX_CONF"
  if command -v nginx >/dev/null 2>&1; then
    nginx -t 2>/dev/null && systemctl reload nginx 2>/dev/null || true
  fi

  # Caddy 配置清理
  if [[ -f "$PANEL_CADDYFILE" ]]; then
    read -r -p "删除 Caddy 配置（HTTPS）吗？(y/N): " caddy_confirm || caddy_confirm=""
    if [[ "$caddy_confirm" == "y" || "$caddy_confirm" == "Y" ]]; then
      cp -a "$PANEL_CADDYFILE" "$PANEL_CADDYFILE.bak.$(date +%s)" 2>/dev/null || true
      rm -f "$PANEL_CADDYFILE"
      systemctl reload caddy 2>/dev/null || true
    fi
  fi

  read -r -p "删除部署目录 $DEPLOY_DIR 吗（含数据库与备份）？(y/N): " dir_confirm || dir_confirm=""
  if [[ "$dir_confirm" == "y" || "$dir_confirm" == "Y" ]]; then
    rm -rf "$DEPLOY_DIR"
    echo "🗑️  已删除部署目录"
  else
    echo "ℹ️  已保留部署目录: $DEPLOY_DIR"
  fi

  read -r -p "删除 PostgreSQL 数据库（flyx_panel）吗？(y/N): " db_confirm || db_confirm=""
  if [[ "$db_confirm" == "y" || "$db_confirm" == "Y" ]] && command -v psql >/dev/null 2>&1; then
    sudo -u postgres dropdb --if-exists flyx_panel
    sudo -u postgres dropuser --if-exists flyx_panel
    echo "🗑️  已删除数据库"
  fi

  echo "✅ 卸载完成"
}

# 迁移到 PostgreSQL
migrate_to_postgres() {
  if [[ "$(id -u)" -ne 0 ]]; then
    echo "❌ 请以 root 运行此脚本" >&2
    exit 1
  fi
  resolve_deploy_dir

  local db_type
  db_type="$(get_env_var "$DEPLOY_DIR/.env" "DB_TYPE")"
  if [[ "$db_type" == "postgres" ]]; then
    echo "ℹ️ 当前已在 PostgreSQL 上运行，无需迁移"
    return
  fi

  prepare_postgres

  echo "📦 安装 pgloader ..."
  DEBIAN_FRONTEND=noninteractive apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq pgloader || {
    echo "❌ pgloader 安装失败，请手动安装后重试，或参照文档手动迁移" >&2
    exit 1
  }

  local sqlite_path
  sqlite_path="$(get_env_var "$DEPLOY_DIR/.env" "DB_PATH")"
  sqlite_path="${sqlite_path:-$DEPLOY_DIR/data/gost.db}"
  if [[ ! -f "$sqlite_path" ]]; then
    echo "❌ 找不到 SQLite 数据库文件: $sqlite_path" >&2
    exit 1
  fi

  echo "💾 备份 SQLite 数据到 $DEPLOY_DIR/backups ..."
  mkdir -p "$DEPLOY_DIR/backups"
  cp -a "$sqlite_path" "$DEPLOY_DIR/backups/gost.db.bak.$(date +%s)"

  echo "🔄 使用 pgloader 迁移数据..."
  pgloader "$sqlite_path" "postgresql://${POSTGRES_USER}:${POSTGRES_PASSWORD}@127.0.0.1:5432/${POSTGRES_DB}?sslmode=disable"

  upsert_env_var "$DEPLOY_DIR/.env" "DB_TYPE" "postgres"
  upsert_env_var "$DEPLOY_DIR/.env" "DATABASE_URL" "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@127.0.0.1:5432/${POSTGRES_DB}?sslmode=disable"
  remove_env_var "$DEPLOY_DIR/.env" "DB_PATH"

  systemctl restart "$PANEL_SERVICE"
  echo "✅ 已迁移到 PostgreSQL 并重启面板。迁移完成后请在面板中核对数据。"
}

# HTTPS 配置
is_valid_https_domain() {
  [[ "$1" =~ ^[A-Za-z0-9.-]+$ ]] && [[ "$1" == *.* ]]
}

install_caddy() {
  if command -v caddy >/dev/null 2>&1; then
    return
  fi
  echo "📦 安装 Caddy ..."
  if command -v apt-get >/dev/null 2>&1; then
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq debian-keyring debian-archive-keyring apt-transport-https curl
    curl -1sLf 'https://dl.cloudflare.com/content/v1/e2qwFJ2fRP2b2q/stable/gpg.key' | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
    curl -1sLf 'https://dl.cloudflare.com/content/v1/e2qwFJ2fRP2b2q/stable/debian.deb.txt' | tee /etc/apt/sources.list.d/caddy-stable.list
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq caddy
  else
    echo "❌ 当前系统不支持自动安装 Caddy，请手动安装后重试" >&2
    exit 1
  fi
}

write_caddyfile() {
  local domain="$1" frontend_port="$2" tls_line="$3" listen_line="$4"
  {
    echo "# FLYX 面板站点（由 panel_install.sh 生成）"
    echo "${domain}${listen_line} {"
    [[ -n "$tls_line" ]] && echo "    $tls_line"
    echo "    reverse_proxy 127.0.0.1:${frontend_port}"
    echo "}"
  } > "$PANEL_CADDYFILE"
}

configure_https() {
  if [[ "$(id -u)" -ne 0 ]]; then
    echo "❌ 请以 root 运行此脚本" >&2
    exit 1
  fi
  resolve_deploy_dir
  local frontend_port
  frontend_port="$(get_env_var "$DEPLOY_DIR/.env" "FRONTEND_PORT")"
  frontend_port="${frontend_port:-6366}"

  echo ""
  echo "配置 HTTPS："
  echo "  1) 自动申请证书（Let's Encrypt，域名需解析到本机）"
  echo "  2) 使用自定义证书（.pem/.crt + .key，可指定监听端口）"
  echo "  3) 查看 HTTPS 状态"
  echo "  4) 关闭 HTTPS（回滚为纯 HTTP 访问）"
  local choice
  if ! read -r -p "请输入选项 [1]: " choice; then
    choice="1"
  fi

  case "${choice:-1}" in
    1)
      install_caddy
      local domain
      if ! read -r -p "域名（已解析到本机）: " domain; then
        domain=""
      fi
      is_valid_https_domain "$domain" || { echo "❌ 域名无效" >&2; exit 1; }
      write_caddyfile "$domain" "$frontend_port" "" ""
      systemctl enable --now caddy 2>/dev/null || true
      systemctl reload caddy
      echo "✅ 已写入 Caddyfile，证书将自动申请与续期"
      ;;
    2)
      install_caddy
      local domain cert_path key_path listen_port
      if ! read -r -p "域名: " domain; then domain=""; fi
      is_valid_https_domain "$domain" || { echo "❌ 域名无效" >&2; exit 1; }
      if ! read -r -p "证书路径（fullchain.pem）: " cert_path; then cert_path=""; fi
      if ! read -r -p "私钥路径（privkey.pem）: " key_path; then key_path=""; fi
      [[ -f "$cert_path" && -f "$key_path" ]] || { echo "❌ 证书或私钥文件不存在" >&2; exit 1; }
      read -r -p "监听端口 [443]: " listen_port || listen_port="443"
      listen_port="${listen_port:-443}"
      write_caddyfile "$domain" "$frontend_port" "tls $cert_path $key_path" "$([[ "$listen_port" == "443" ]] && echo "" || echo ":$listen_port")"
      systemctl enable --now caddy 2>/dev/null || true
      systemctl reload caddy
      echo "✅ 已使用自定义证书配置 HTTPS（监听 :${listen_port}）"
      ;;
    3)
      echo "--- Caddy 服务状态 ---"
      systemctl status caddy --no-pager 2>/dev/null | head -n 12 || echo "Caddy 未安装或未运行"
      echo "--- Caddyfile ---"
      cat "$PANEL_CADDYFILE" 2>/dev/null || echo "无 Caddyfile"
      ;;
    4)
      if [[ -f "$PANEL_CADDYFILE" ]]; then
        cp -a "$PANEL_CADDYFILE" "$PANEL_CADDYFILE.bak.$(date +%s)"
        rm -f "$PANEL_CADDYFILE"
        systemctl reload caddy 2>/dev/null || true
        echo "✅ 已关闭 HTTPS，面板恢复纯 HTTP 访问"
      else
        echo "ℹ️ 当前没有 Caddy 配置"
      fi
      ;;
  esac

  # Passkey 联动
  local origin
  if [[ -n "$domain" ]] && [[ "$choice" == "1" || "$choice" == "2" ]]; then
    origin="https://${domain}"
    read -r -p "将 Passkey 来源写入 FLYX_WEBAUTHN_ORIGIN=$origin 吗？(Y/n): " pk || pk="y"
    case "${pk:-y}" in
      n|N) ;;
      *)
        upsert_env_var "$DEPLOY_DIR/.env" "FLYX_WEBAUTHN_ORIGIN" "$origin"
        systemctl restart "$PANEL_SERVICE"
        echo "✅ 已写入并重启面板后端，Passkey 登录开箱即用"
        ;;
    esac
  fi
}

# 维护菜单
show_menu() {
  echo ""
  echo "==============================================="
  echo "           FLYX 面板维护菜单 (systemd)"
  echo "==============================================="
  echo "  1. 安装面板"
  echo "  2. 更新面板"
  echo "  3. 卸载面板"
  echo "  4. 迁移到 PostgreSQL"
  echo "  5. 配置 / 管理 HTTPS"
  echo "  0. 退出"
  echo "==============================================="
  local choice
  if ! read -r -p "请输入选项: " choice; then
    choice="0"
  fi
  case "$choice" in
    1) install_panel ;;
    2) update_panel ;;
    3) uninstall_panel ;;
    4) migrate_to_postgres ;;
    5) configure_https ;;
    0|"") exit 0 ;;
    *) echo "❌ 无效选项" ;;
  esac
}

# 脚本自删除（下载后一次性使用场景）
delete_self() {
  if [[ -n "${DELETE_SELF:-}" && -f "$PANEL_SCRIPT_PATH" ]]; then
    rm -f "$PANEL_SCRIPT_PATH"
  fi
}

main() {
  if [[ "$#" -gt 0 ]]; then
    case "$1" in
      install) install_panel ;;
      update) update_panel ;;
      uninstall) uninstall_panel ;;
      migrate) migrate_to_postgres ;;
      https) configure_https ;;
      *) echo "用法: $0 [install|update|uninstall|migrate|https]"; exit 1 ;;
    esac
    return
  fi
  while true; do
    show_menu
  done
}

# 执行主函数
main "$@"
