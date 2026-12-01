# 发布与版本线管理规范(RePanel)

> 本文档定义面板(Panel)与 Agent 的**独立发版规则**、兼容矩阵与回档步骤。
> 任何发布操作前必读;回档/查验时以此文档为准。
> 生效版本:面板 ≥ 3.15.0,Agent ≥ 1.0.0(此前为合线时代)。

---

## 1. 版本线划分(同仓库、分开发布)

| 发布单元 | 内容 | tag 规则 | 版本号示例 | 构建工作流 |
|---|---|---|---|---|
| **面板线** | paneld(amd64/arm64)+ 前端包 + panel_install.sh | `[0-9]` 开头纯数字版本 | `3.15.0` | `release-panel.yml`(推 tag / 手动) |
| **Agent 线** | gost(amd64/arm64,UPX)+ install.sh | `agent-v[0-9]` 前缀 | `agent-v1.0.0`(显示版本 `1.0.0`) | `release-agent.yml`(推 tag / 手动) |

规则:
- 面板版本号 = tag 本身(如 `3.15.0`),写入面板 `.env` 的 `FLYX_VERSION`;
- Agent 显示版本 = tag 去掉 `agent-v` 前缀(如 `1.0.0`),编译期注入 `main.version`,节点上报格式 `1.0.0 (debian/amd64)`;
- **面板 tag 与 Agent tag 互不触发对方工作流**(glob 模式互斥:面板 `[0-9]*`,Agent `agent-v[0-9]*`);
- 发布顺序建议:先面板后 Agent;GitHub 的 `/releases/latest` 会指向最后创建的 release,面板版本检查已做"非稳定 tag(agent-v*) 拒绝"防御,因此顺序不影响正确性。

## 2. 发版操作流程

### 2.1 发面板版(例:3.15.0)
```bash
git tag 3.15.0 && git push origin 3.15.0
# 自动触发 .github/workflows/release-panel.yml → 构建 → 创建 release 3.15.0
```
产物:`paneld-linux-amd64|arm64`(+sha256)、`flyx-frontend.tar.gz`(+sha256)、`panel_install.sh`。

### 2.2 发 Agent 版(例:1.0.0)
```bash
git tag agent-v1.0.0 && git push origin agent-v1.0.0
# 自动触发 .github/workflows/release-agent.yml → 构建 → 创建 release agent-v1.0.0
```
产物:`gost-amd64|arm64`(UPX,+sha256)、`install.sh`(PINNED_VERSION=1.0.0)。

### 2.3 手动触发(兜底)
`gh workflow run release-panel.yml -f version=3.15.0` /
`gh workflow run release-agent.yml -f version=1.0.0`(workflow_dispatch)。

### 2.4 发版纪律(防 GitHub 风控)
- 攒批发版,一天不超过 1~2 版;不推探针 tag;同一版本只发一次(失败先删 tag 再重推);
- 只改面板功能时**只发面板版**,不碰 Agent tag,反之亦然。

## 3. 兼容矩阵

| 面板版本 | Agent 版本 | 状态 |
|---|---|---|
| ≥ 3.15.0 | 1.0.0+ | ✅ 当前组合 |
| ≥ 3.15.0 | 3.14.x(合线旧 Agent) | ✅ 兼容(面板识别为旧线,提示升级到 1.0.0) |
| 3.14.x(合线旧面板) | 1.0.0+ | ⚠️ 不推荐(旧面板不识别 agent-v* 线,节点升级需手动) |

纪律(从现在起持续遵守):
- 面板下发节点的新配置字段**只增不减**,老 Agent 必须能忽略未知字段;
- 协议/契约变更需同时在面板与 Agent 两线发版,并在本文档"变更记录"登记。

## 4. 面板端 Agent 版本解析规则(代码约定)

- Agent 线解析:`^agent-v(\d+(\.\d+)*)$` → 显示版本为数字部分;
- 面板自身版本解析:稳定通道只认 `^\d+(\.\d+)+$`,`agent-v*` 一律视为非稳定并排除;
- 节点升级:`POST /api/v1/node/upgrade` 版本留空 → 自动取 Agent 线最新;下载地址使用 **tag**(`agent-vX.Y.Z`),响应中的 version 为**显示版本**(`X.Y.Z`)。

## 5. 回档步骤

### 5.1 面板回档(以回退到 3.14.5 为例)
```bash
# 面板机上
systemctl stop flyx-panel
cp /opt/flyx-panel/bin/paneld /opt/flyx-panel/bin/paneld.bak-$(date +%s)
curl -fsSL https://github.com/Fyzzp0o0/RePanel/releases/download/3.14.5/paneld-linux-amd64 \
  | sha256sum -c <(curl -fsSL https://github.com/Fyzzp0o0/RePanel/releases/download/3.14.5/paneld-linux-amd64.sha256)
# 校验通过后替换二进制与 web,并把 .env 的 FLYX_VERSION/FLUX_VERSION 改回 3.14.5
systemctl start flyx-panel
```
面板自升级路径已内置同样语义的回滚(upgrade.sh 保留 `.upgrade.old`)。

### 5.2 Agent 回档
- 面板「节点管理 → 升级 Agent」指定旧版本(如 `1.0.0` 退 `0.9.x` 或合线 `3.14.5`);
- 或节点上执行 install.sh 指定版本重新安装(替换前自动备份旧二进制)。

### 5.3 历史查验
- 各 release 资产 + sha256 见 GitHub Releases 页;合线时代(3.14.x 及以前)的 release 保留在旧归档仓库 `Fyzzp0o0/FLYX`(3.14.5 在新仓库)。

## 6. 变更记录

| 日期 | 版本 | 说明 |
|---|---|---|
| 2026-12-02 | 面板 3.18.0 / Agent 1.3.0 | UDP/KCP 数据面:Secure/SecureX 端口双栈(TCP+KCP 同端口),隧道新增 transport 选择(tcp/kcp),KCP 会话握手 0x40/nat=2 + framed-AEAD 帧流;段级加密 AES-128-CTR/ChaCha20 |
| 2026-12-02 | 面板 3.17.0 / Agent 1.2.0 | ①通信加固 B:节点安装命令内嵌一次性引导 Token,首连注册换取长期 Secret(面板旋转密钥经 WS 升级响应头回传,Agent 持久化并清除 Token;旧 Secret 路径兼容存量节点);②纯 wss 收紧(面板已启用 TLS);③修复节点安装命令按 Agent 线下载 install.sh |
| 2026-12-02 | 面板 3.16.0 / Agent 1.1.0 | ①通信加固:Secret 移出 URL 改握手 Header(兼容旧形态),Agent 去 ws 明文兜底;②链路协议剥离:仅保留 Secure/SecureX,删除 TLS/WSS/TCP/MTLS/MWSS/MTCP/KCP 的面板选项、Agent 注册与源码包 |
| 2026-12-02 | 面板 3.15.0 / Agent 1.0.0 | 发布单元拆分:面板/Agent 独立版本线与工作流 |
