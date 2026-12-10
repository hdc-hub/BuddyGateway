# BuddyGateway

把腾讯 **WorkBuddy / WorkBuddy AI** 与阿里云 **QwenWork（千问办公）** 的模型，通过
本地网关反向代理出来，供 **Claude Code / Codex CLI / OpenCode** 等本地 Agent 直接使用。

原生 macOS SwiftUI 应用 + 内嵌纯 Go 零依赖内核。登录走 App 内浏览器 OAuth 扫码，
**不需要安装 WorkBuddy 或千问办公客户端**。

---

## 功能

- **三个独立渠道**，各自独立 API、独立 Key、独立模型列表：
  - `/workbuddy/v1/*` —— 腾讯 WorkBuddy（国内站）
  - `/workbuddy-ai/v1/*` —— WorkBuddy AI（国际站）
  - `/qwenwork/v1/*` —— 阿里云千问办公（国内站，14 档位含 `qwen4-max`）
- **三种协议齐全**：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages
- 另有**生图**与**官方搜索 / 网页抓取**
- **渠道锁定**：渠道下不存在的模型直接 404，绝不跨渠道回退
- **模型状态**：静态过滤 + 手动一键探测，媒体模型折叠但仍可用
- **菜单栏常驻**：图标按状态变色（绿 = 正常，红 = 异常）
- 自动刷新 Token；上游 11128 系统模板自动脱敏

---

## 环境要求

| 项 | 要求 |
|---|---|
| 系统 | macOS 14.0 及以上（Apple Silicon） |
| Go | 1.26+ |
| Xcode | 15+（提供 Swift 5.9+ 工具链） |

零第三方依赖：`go.mod` 无 `require`，`Package.swift` 无 `dependencies`。

---

## 构建

```bash
cd BuddyGateway
scripts/build-app.sh
```

构建脚本会自动把 `.app` 输出到**数据目录所在的运行目录**，默认探测顺序：

1. `<工作目录>/opencode/`（数据目录 `BuddyGatewayData/` 所在处）
2. 找不到则回退到项目内 `dist/`

中间产物始终放在项目内 `dist/BuddyGateway.build/`（已从 git 忽略），不会弄脏运行目录。

```
工作/
├── opencode/                   ← .app 输出到这里
│   ├── BuddyGateway.app
│   └── BuddyGatewayData/       # 账号、配置、探测结果
└── 自编程序/BuddyGateway/       ← 源码
    ├── core/  macos/  scripts/
    ├── dist/BuddyGateway.build/  # 中间产物，可随时删
    └── README.md  LICENSE
```

> **为什么 App 必须和数据目录放在一起**：App 启动时会把「自己同级目录」下的
> `BuddyGatewayData/` 当作数据目录。这样双击 App 就能自动找到你的账号，
> 不需要设任何环境变量。

可自定义输出位置：

```bash
BUDDY_APP_OUT=/path/to/out   scripts/build-app.sh   # .app 输出目录
BUDDY_BUILD_DIR=/path/to/tmp scripts/build-app.sh   # 中间产物目录
```

> 脚本会**强制校验**：产物绝不能混进 `core/`、`macos/` 等源码目录，否则直接报错退出。

---

## 使用

1. 打开 `BuddyGateway.app`（菜单栏出现图标）
2. 点「添加账号」→ 浏览器扫码登录
   - WorkBuddy 与 QwenWork 固定国内站，WorkBuddy AI 固定国际站（无需选择）
3. 在「客户端接入」页复制对应渠道的配置片段，粘贴到你的 Agent

### 接入地址

| 用途 | 地址 |
|---|---|
| WorkBuddy | `http://127.0.0.1:8787/workbuddy/v1` |
| WorkBuddy AI | `http://127.0.0.1:8787/workbuddy-ai/v1` |
| QwenWork | `http://127.0.0.1:8787/qwenwork/v1` |

网关带路径容错：`/workbuddy/models`、`/qwenwork/v1/v1/models` 等写法都能识别。
统一 `/v1` 入口已停用（返回 404）。

### Claude Code

```bash
ANTHROPIC_BASE_URL=http://127.0.0.1:8787/workbuddy \
ANTHROPIC_AUTH_TOKEN=<你的网关 Key> \
ANTHROPIC_MODEL=glm-5.4 \
claude
```

Claude Code 对不认识的自定义模型会假设 20 万上下文窗口。若模型实际更大，
加一个环境变量声明真实窗口：

```bash
CLAUDE_CODE_MAX_CONTEXT_TOKENS=1000000
```

### 通用接口（统一 v1 地址）

对话 / 生图 / 搜索共用同一个 v1 地址，只需换路径：

```bash
BUDDY_BASE_URL="http://127.0.0.1:8787/workbuddy/v1"
BUDDY_API_KEY="<你的网关 Key>"
```

---

## 数据与隐私

运行时数据放在 **App 同级目录** `BuddyGatewayData/`：

| 文件 | 内容 |
|---|---|
| `config.json` | 网关端口与三个渠道的 API Key |
| `accounts.json` | 登录凭据、积分、模型目录 |
| `model-status.json` | 模型探测结果（24 小时有效） |
| `admin.sock` | 管理用 Unix socket |

- 全部文件权限 `0600`，**只在本机**
- **本仓库不含任何凭据**。首次启动时网关 Key 由程序随机生成，
  账号需你自己扫码登录 —— 别人克隆后拿到的是纯代码
- App 只监听 `127.0.0.1`，不对外网暴露

可用环境变量 `BUDDY_GATEWAY_DATA_DIR` 指定数据目录；App 所在目录不可写时，
自动回退到 `~/Library/Application Support/BuddyGateway`。

---

## 目录结构

```
BuddyGateway/
├── core/                          # Go 内核（零依赖）
│   ├── cmd/buddy-core/main.go
│   └── internal/
│       ├── auth/                  # OAuth 登录、Token 刷新
│       ├── config/                # 配置与数据持久化
│       ├── protocol/              # 三协议转换、生图、搜索
│       ├── router/                # 模型目录、渠道路由、探测
│       ├── server/                # HTTP 网关 + 管理 socket
│       └── upstream/              # 上游请求、脱敏、计费
├── macos/                         # SwiftUI 应用
│   ├── Sources/BuddyGatewayApp/
│   └── Resources/                 # 图标
└── scripts/
    ├── build-app.sh               # 一键构建
    └── generate-icons.swift       # 图标生成
```

---

## 二次开发

**始终先改源码，再重新构建 App。** 不要直接改 `dist/` 里的产物 —— 下次构建会被覆盖。

```bash
# 1. 改源码
vim core/internal/server/server.go

# 2. 跑测试
cd core && go test ./...

# 3. 重新构建
cd .. && scripts/build-app.sh
```

改动内核后需要重启 App 才会生效。

---

## 注意事项

- 登录凭据（refresh token）可能被上游吊销，表现为全部请求 401。
  App 账号卡片会变红并出现「重新登录」按钮，重新扫码即可。
- 部分模型受账号套餐限制，返回 `11158 not allowed for user type` 属于正常现象，
  会归入「不可用模型」折叠组。
- 「未探测」只是还没跑过探测，**不代表不可用**。想看真实状态，
  去「模型路由」页点一次「一键探测」。
- 探测会消耗少量积分。
- QwenWork 渠道只有对话模型：`/images`、`/search`、`/webfetch` 等路径会返回
  `unsupported_feature`。
- QwenWork 的 token 被上游限制时，表现为部分档位 403；在账号卡上重新登录即可恢复。

---

## 许可

[MIT License](LICENSE)
