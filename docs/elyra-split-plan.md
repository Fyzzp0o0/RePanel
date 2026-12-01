# Elyra 双仓库拆分:审计报告与拆分方案(结合本项目实际)

> 版本:v1(2026-12-02)。本方案基于对当前代码库的**实际审计**,对 GPT 版
> 拆分任务书做了修正:本项目经过多轮二次开发,拆分难度远低于通用假设。
> 本文档为方案稿,未经确认前不做任何代码迁移。

---

## 一、现状审计结论(实测,非推测)

### 1.1 编译级独立性 —— 已经成立 ✅

| 检查项 | 实测结果 |
|---|---|
| `go-backend` 是否 import `go-gost` | **否**(仅注释提及,无代码依赖) |
| `go-gost` / `x` 是否 import `go-backend` | **否** |
| 两个 go 模块是否互相出现在 go.mod | **否** |
| 前端是否依赖 Agent 内部实现 | **否**(仅经 HTTP API 交互) |

结论:**面板与 Agent 在编译层面早已是两棵独立的树**,不存在"拆源码耦合"的
硬活。GPT 计划书里的"Elyra 编译依赖 Elyra-agent 本地源码"类风险,当前库
**不存在**。

### 1.2 发布单元 —— 已双线 ✅(3.15.0 起)

| 版本线 | 内容 | tag | workflow | release 资产 |
|---|---|---|---|---|
| 面板线 3.x | paneld + 前端 + panel_install.sh | `3.x.y` | release-panel.yml | 独立 release |
| Agent 线 1.x | gost + install.sh | `agent-vX.Y.Z` | release-agent.yml | 独立 release |

两个工作流**互不触发、互不下载对方产物**;资产已带 sha256 + Ed25519 签名。

### 1.3 运行时耦合点(拆分时必须处理的"契约面")

以下耦合点全部是**运行时契约**,不是源码依赖:

| # | 耦合点 | 现状 | 拆分处理 |
|---|---|---|---|
| 1 | Agent 版本解析 | 面板按 `agent-v*` tag 在**同一仓库**解析 | 面板新增 `githubAgentRepo`(ldflag 注入),指向 Elyra-agent |
| 2 | 节点升级/安装命令下载 | 同一仓库 releases | 同上,改指 Elyra-agent |
| 3 | 面板自升级 | `githubRepo` ldflag | 指向 Elyra |
| 4 | 安装脚本 REPO 变量 | install.sh / panel_install.sh 各自参数化 | 拆分后各写死各自仓库(CI sed) |
| 5 | 通信协议(见 §2) | WebSocket + AES 会话 | **保留**,整理为 Elyra-Agent Protocol v1 |
| 6 | 配置下发格式(gost.json) | 面板生成,Agent 解析 | 保留,契约文档化 |
| 7 | 品牌/系统名 | FLYX 遍布两线 | 见 §6 品牌迁移 |
| 8 | Ed25519 发布密钥 | 两线共用同一对 CI 密钥 | 拆分后各自仓库独立设置(可用同一私钥) |

### 1.4 数据库

面板独占(PostgreSQL/SQLite,含 node/tunnel/forward/订阅/流量等);**Agent
无任何数据库**。拆分**不需要任何数据库迁移**,只需保证面板代码不引用
Agent 内部结构(已满足)。

### 1.5 许可证审计(必须保留,不得删改)

| 组件 | 许可证 | 处理 |
|---|---|---|
| 项目主线(flux-panel → FLVX → FLYX 派生链) | NOTICE + LICENSE-APACHE(继承部分 Apache-2.0);自主修改部分 GPL-3.0(根 LICENSE) | Elyra 仓库保留 LICENSE / LICENSE-APACHE / NOTICE |
| **go-gost(Agent 引擎,派生自 ginuerzh/gost / go-gost)** | 上游为 **MIT**(Ginuerzh) | ⚠️ **当前 go-gost 目录缺失 MIT LICENSE 文件**——拆分时必须补入 Elyra-agent 的 LICENSE-MIT + NOTICE,注明上游来源 |
| go-gost/x 模块 | 上游 go-gost(MIT) | 同上 |
| 前端依赖(React/Vite/UI 库等) | 各自许可证 | 保持 package.json + 现有声明 |
| 第三方数据(DB-IP GeoIP) | CC BY 4.0,运行时下载 | NOTICE 已声明,保持不变 |

**原则:品牌改名 ≠ 删除版权声明。** 原有 NOTICE/许可证随代码进入对应仓库,
并新增"本仓库派生自 FLYX(kure29/flyx),经二次开发后独立发布为 Elyra"的
来源说明。

---

## 二、Elyra-Agent Protocol v1(通信契约整理)

> 现有通信协议是二次开发的重要成果,且已稳定运行,**按任务书要求保留**,
> 仅做文档化与版本化。不更换为 gRPC/HTTP。

### 2.1 传输与认证

```
传输:   WebSocket(wss,面板侧 nginx/TLS 终止,或 CF 边缘)
端点:   /system-info?type=1&version=<agent版本>&http=&tls=&socks=
认证:   节点 Secret(握手头 X-Flyx-Secret;兼容旧 query 参数)
注册:   一次性引导 Token(X-Flyx-Bootstrap)首连注册 → 面板签发长期
        Secret 经升级响应头 X-Flyx-Secret 回传 → Agent 持久化
轮换:   面板推 RotateSecret 命令 → Agent 换钥持久化 → 断连重连
会话:   命令与应答经 AES(节点 Secret)封包 {encrypted:true,data:...}
```

### 2.2 命令契约(面板 → Agent,含应答)

`{type, data, requestId}` → `{type+"Response", success, message, requestId}`
| 命令 | 用途 |
|---|---|
| AddChains / UpdateChains / DeleteChains | 隧道链热更新 |
| AddService / UpdateService / DeleteService / Pause / Resume | 转发服务管理 |
| AddLimiters / UpdateLimiters / DeleteLimiters | 限速 |
| UpgradeAgent / RollbackAgent | 升级(downloadUrl/checksumUrl/signatureUrl,Ed25519 验签) |
| RotateSecret | 密钥轮换 |
| TcpPing / KernelStatus / 诊断类 | 监控与诊断 |

### 2.3 上报契约(Agent → 面板)

- 流量/速度上报(HTTP `/flow/upload`)、配置与健康上报(`/flow/config` 等);
- 心跳 = WS 长连接本身 + ping/pong;断线 = Agent 侧指数退避重连;
- 隧道密钥下发格式:listener/dialer metadata(`secure.secret` 64hex、
  `secure.ruleId` = `rule-<id>`、可选 `kcp:true`);Agent 忽略未知字段。

### 2.4 版本兼容策略(已有,补全文档)

| 面板 | Agent | 状态 |
|---|---|---|
| Elyra ≥ 3.20 | Agent 1.x | 当前协议 v1 |
| 旧面板 3.19.x | 旧 Agent(合线 3.14.x / 1.0–1.4) | 兼容(Secret header 与 query 双通道保留) |
| 未来协议 v2(如有) | 以 `X-Flyx-Bootstrap`/首帧协议版本字段协商 | 不兼容时**明确拒绝 + 报错**,而非静默失败 |

---

## 三、目标仓库结构

### Elyra(`Fyzzp0o0/Elyra`,面板/控制平面)

```
Elyra/
├── go-backend/            # 面板后端(paneld)
├── vite-frontend/         # Web UI
├── panel_install.sh       # 面板安装/升级
├── docs/                  # 审计、协议、发布、指南
├── .github/workflows/     # release-panel.yml、ci-build.yml
├── LICENSE / LICENSE-APACHE / NOTICE / CHANGELOG.md / README.md
```
**移除**:go-gost/、install.sh(Agent 专属)、release-agent.yml。

### Elyra-agent(`Fyzzp0o0/Elyra-agent`,执行平面)

```
Elyra-agent/
├── go-gost/               # Agent 引擎(main + x/ 全部协议实现)
├── install.sh             # Agent 安装(systemd/OpenRC)
├── e2e/secureclient/(在 go-gost 内)
├── docs/elyra-agent-protocol.md   # 协议契约 v1(权威文档)
├── .github/workflows/     # release-agent.yml(独立签名密钥)
├── LICENSE-MIT / NOTICE / CHANGELOG.md / README.md
```

### 3.1 跨仓库引用规则(硬性)

- Elyra 仓库**不含**任何 go-gost 源码,反之亦然;
- 唯一共享物 = `docs/elyra-agent-protocol.md`(两边各存一份,以 Elyra-agent
  为权威源,版本号对齐);
- 跨仓库验证 = 独立 e2e 脚本(Agent 仓库维护,面板仓库提供测试环境说明)。

---

## 四、仓库操作方案(全部新建 + 3.19.2 过渡版)

> 用户决策:两个仓库**全部新建**(不使用 rename)。RePanel 保留为历史仓库,
> 通过一个过渡版本完成老部署的"仓库指针切换"。

1. **新建 `Fyzzp0o0/Elyra`**(面板)与 **`Fyzzp0o0/Elyra-agent`**(Agent)。
   - 保留 Git 历史:把对应代码以 `git subtree/filter` 拆出后作为新仓库的
     初始历史推入(仓库"年龄"不归零,降低 Actions 风控风险);
   - 若新仓库首次构建被风控,备用方案 = rename RePanel 为 Elyra(本方案
     原稿的路径),二者二选一,不叠加操作。
2. **过渡版 3.19.2(RePanel,拆分开始前最后一个版本)**:
   - 面板代码新增 `githubAgentRepo` 指针 + `githubRepo` 默认值切换逻辑;
   - 老部署升级到 3.19.2 后:自升级检查指向 `Fyzzp0o0/Elyra`,
     Agent 线解析指向 `Fyzzp0o0/Elyra-agent`;
   - 之后 Elyra 4.0.0 发布,老用户即可一路升级上去。
3. **Agent 历史 release 迁移**:`agent-v1.0.0 ~ agent-v1.4.1` 全部资产复制
   重发到 Elyra-agent(用新仓库签名密钥重签);RePanel 原资产保留不动。
4. **CI/签名**:两仓库各自独立 workflow 与 `ED25519_SIGN_KEY`(内容可相同)。
5. **发布顺序**:
   ① RePanel 3.19.2(过渡)→ ② Elyra 4.0.0 → ③ Elyra-agent 2.0.0
   → ④ 交叉验证(新面板升级新 Agent / 老 Agent 挂新面板)→ 拆分完成。

## 五、品牌迁移方案(Elyra / Elyra-agent)

### 5.1 产品标识层(立即改,无风险)

前端 title/登录页/页脚/系统名、site.ts、README、API 文档、CHANGELOG、
release 名称。**一律 Elyra / Elyra-agent**。

### 5.2 系统级名称层(新老共存,兼容优先)

### 新装命名清单(用户已确认)

| 项 | Elyra(面板) | Elyra-agent(Agent) |
|---|---|---|
| 项目目录 | `/opt/elyra-panel` | `/etc/elyra-agent` |
| 项目名称 | Elyra | Elyra-agent |
| systemd 服务 | `elyra-panel.service` | `elyra-agent.service` |
| 二进制 | `paneld`(不变) | `elyra-agent`(软链 `flyx-agent` 兼容) |
| 环境变量 | `ELYRA_VERSION`(兼容读 `FLYX_VERSION`) | config.json 无品牌字段 |

| 项 | 现状(老部署) | 迁移策略 |
|---|---|---|
| 面板 systemd/目录 | `flyx-panel` / `/opt/flyx-panel` | 老部署**零强制变更**;可选迁移脚本(备份后重命名) |
| Agent systemd/目录 | `flyx-agent` / `/etc/flyx-agent` | 同上,老节点不变(面板兼容两种服务名) |
| 配置/镜像 | 无品牌字段;无 Docker 主部署 | 无需迁移 |

### 5.3 不做的事(风险控制)

- 不改数据库里已存的历史数据;
- 不删旧 release/旧脚本(升级链保持);
- 版权声明(NOTICE/LICENSE)原样保留并追加来源说明,不覆盖。

---

## 五之补充:独立版本线定义(用户已确认)

| 版本线 | 起步版本 | 规则 | tag |
|---|---|---|---|
| Elyra(面板) | **4.0.0** | bug 修复/小功能 → 修订位 +1(4.0.1);大功能 → 次版本 +1(4.1.0);重大重构 → 主版本 +1(5.0.0) | `4.0.0`(纯数字) |
| Elyra-agent | **2.0.0** | 同上(2.0.1 / 2.1.0 / 3.0.0) | `agent-v2.0.0`(前缀不变) |

- 面板解析器只认 `agent-v*` 前缀,不受版本位变化影响;
- 面板与 Agent **独立发版**:面板升级不要求 Agent 升级,反之亦然;
- 协议兼容矩阵见 §2.4;老线(面板 3.x / Agent 1.x)发布停止,仅保留历史资产。

## 六、现有部署的升级与回滚路径

| 场景 | 路径 |
|---|---|
| 现有面板(3.19.1)升级到 Elyra 3.20.0 | 自升级检查指向新仓库(Elyra rename 后 URL 重定向自动兼容);升级后 githubAgentRepo 生效 |
| 现有节点(1.4.1)继续运行 | 完全兼容:Secret header 协议不变;面板识别 1.x |
| 节点升级到 Elyra-agent 1.5.0 | 面板「节点管理→升级」自动解析 Elyra-agent 仓库最新 1.x,验签升级 |
| 回滚面板到 3.19.x | 旧 release 资产仍在(rename 重定向),自升级回滚可用 |
| 回滚 Agent 到 1.4.1 | Elyra-agent 仓库含全部历史 agent-v* 资产(重发+重签) |
| 数据库 | **零迁移**;品牌字段仅前端展示层,不落库 |

---

## 七、风险清单与回滚

| 风险 | 等级 | 缓解/回滚 |
|---|---|---|
| rename 后新仓库被 Actions 风控 | 低 | rename 保留仓库状态(已通过风控);若触发,沿用此前"迁新仓"预案 |
| 老部署升级检查 404 | 低 | rename 重定向 + 双指针改造前先在 staging 验证 |
| Agent 仓库缺历史 release | 中 | 拆分时全量复制重发 + 重签,并保留 RePanel 旧资产 |
| 品牌改名的系统级残留 | 低 | 分层迁移(§5),老部署零强制变更 |
| 协议文档与实际漂移 | 中 | 以 Elyra-agent 的协议文档为权威,升级 CI 加契约自检 |

**全局回滚**:拆分全程基于 tag 操作;任何一步失败 = 回退到 3.19.1/1.4.1
双线继续运行,生产部署不动。

---

## 八、执行阶段(确认后执行)

1. **Phase A 代码审计**(本阶段,已完成)✅ 本报告;
2. **Phase B 方案确认** ← **当前待你审核**;
3. **Phase C 物理拆分**:
   - C1 面板仓库 rename + githubAgentRepo 改造 + 品牌(产品标识层)+ 发 Elyra 3.20.0;
   - C2 新建 Elyra-agent 仓库 + 代码迁移 + release 资产复制重签 + 品牌 + 发 1.5.0;
   - C3 双仓库独立构建/发布验证;
4. **Phase D 独立性验证**:双仓库独立编译/发布;真实节点注册、心跳、配置下发、
   隧道、升级(新旧版本交叉)全链路实测;
5. **Phase E 交付**:README/LICENSE/NOTICE/CHANGELOG/协议文档/迁移文档/测试报告。

---

*本方案基于对当前仓库的实际审计:编译依赖已分离、发布双线已运行、
通信协议已稳定、签名链路已上线。拆分主体是"物理仓库 + 契约文档 + 品牌
+ 指针改造",不涉及核心业务逻辑重写、数据库迁移或协议更换。*
