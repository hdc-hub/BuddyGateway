# BuddyGateway

**在 Mac 上用一个本地网关管理 WorkBuddy、WorkBuddy AI 和 QwenWork。** 通过浏览器登录已有账号后，Claude Code、Codex CLI 和其他兼容客户端就能使用对应渠道的模型。每个渠道有独立的地址、API Key 和账号优先级，支持流式对话和本地用量统计。

**v1.1.0** · Apple Silicon · macOS 14+ · SwiftUI + Go + SQLite · [MIT](LICENSE)

[快速开始](#快速开始) · [客户端接入](#客户端接入) · [多账号调度](#多账号调度) · [模型探测](#模型探测) · [用量统计](#用量统计) · [常见问题](#常见问题) · [开发与测试](#开发与测试)

**1.1.0 亮点** 按渠道设置账号优先级，选择快速或完整探测，在概览中对比账号用量、缓存命中率和每日积分余额。

## 快速开始

### 1. 构建并启动

准备好 Git、Go 1.26 或更高版本，以及包含 Swift 5.9+ 和 macOS 14+ SDK 的 Xcode 工具链。构建脚本会编译 Go 内核和 SwiftUI 应用，链接系统 SQLite，完成本地签名和校验。

在终端中执行以下命令。示例将 App 放在仓库的同级目录，方便独立更新和备份。

```bash
git clone https://github.com/hdc-hub/BuddyGateway.git
cd BuddyGateway
export BUDDY_APP_OUT="$(dirname "$PWD")/BuddyGateway-Run"
./scripts/build-app.sh
open "$BUDDY_APP_OUT/BuddyGateway.app"
```

已有安装时，请先从菜单栏退出旧版，并将 `BUDDY_APP_OUT` 指向原 App **所在的目录**。如果已安装并运行当前版本，可直接从下一步开始。

### 2. 添加账号

1. 在侧边栏选择渠道，点击 **添加账号**，按浏览器提示完成 OAuth 登录。无需运行上游桌面客户端。
2. 返回 App，确认新账号卡片已出现并启用。等待模型列表加载，复制一个可用的对话模型 ID。
3. 打开 **客户端接入**，选择同一渠道，复制 Base URL 和 API Key。也可以直接复制页面提供的客户端配置。

> 添加第二个账号时，如果浏览器自动登录了原账号，请用 **复制新登录链接** 在无痕窗口中打开。同一身份再次登录会更新已有账号。

### 3. 验证连接

先确认本机代理可达。这个请求不调用模型。

```bash
curl -fsS http://127.0.0.1:8787/health
```

看到 `"status":"ok"` 后，再查询所选渠道的模型列表。下面以 WorkBuddy AI 为例，在同一个终端窗口中执行，按提示粘贴对应渠道的 Key。输入时终端不会回显。

```bash
export BUDDY_BASE_URL="http://127.0.0.1:8787/workbuddy-ai/v1"
{
  printf 'BuddyGateway API Key: '
  read -rs BUDDY_API_KEY
  printf '\n'
  export BUDDY_API_KEY
  curl -fsS "$BUDDY_BASE_URL/models" \
    -H "Authorization: Bearer $BUDDY_API_KEY"
}
```

返回结果中的 `data` 列出该渠道的模型。若列表为空，先到渠道页刷新账号并检查登录状态。要一起查看暂不可用的模型，可查询 `/models?only_available=0`。

## 客户端接入

默认监听 `127.0.0.1:8787`。如果在 **设置** 中改过端口，请使用 **客户端接入** 页面显示的地址。

| 渠道 | 登录站点 | OpenAI 兼容 Base URL | Claude Code 地址 |
| --- | --- | --- | --- |
| WorkBuddy | 国内站 | `http://127.0.0.1:8787/workbuddy/v1` | `http://127.0.0.1:8787/workbuddy` |
| WorkBuddy AI | 国际站 | `http://127.0.0.1:8787/workbuddy-ai/v1` | `http://127.0.0.1:8787/workbuddy-ai` |
| QwenWork | 国内站 | `http://127.0.0.1:8787/qwenwork/v1` | `http://127.0.0.1:8787/qwenwork` |

**地址、Key 和模型 ID 要来自同一渠道。** 网关只在所选渠道内切换账号。旧的统一入口 `/v1` 已停用。

### 选择模型

在上面查询模型列表的终端中，输入从渠道页复制的对话模型 ID。下面的三种接入方式任选一种。

```bash
{
  printf 'Model ID: '
  read -r BUDDY_MODEL
}
```

### cURL 对话

此请求会访问上游，可能消耗积分。

```bash
curl -fsS "$BUDDY_BASE_URL/chat/completions" \
  -H "Authorization: Bearer $BUDDY_API_KEY" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"$BUDDY_MODEL\",\"messages\":[{\"role\":\"user\",\"content\":\"请只回复 OK\"}]}"
```

收到回复后，在 **概览 → 调用详情** 中可以看到实际处理请求的账号、模型、耗时和用量。

### Claude Code

在同一个终端窗口中运行。`ANTHROPIC_BASE_URL` 使用渠道根地址，下面的写法会去掉末尾的 `/v1`。

```bash
ANTHROPIC_BASE_URL="${BUDDY_BASE_URL%/v1}" \
ANTHROPIC_AUTH_TOKEN="$BUDDY_API_KEY" \
ANTHROPIC_MODEL="$BUDDY_MODEL" \
claude
```

需要分别设置 Haiku、Sonnet 和 Opus 对应模型时，可使用 App 中的 **客户端接入 → Claude Code** 配置片段。

### Codex CLI

将下面的提供商配置合并到 `~/.codex/config.toml`。已有同名配置时请更新原来的段落，保留其他提供商设置。

```toml
[model_providers.buddy]
name = "BuddyGateway"
base_url = "http://127.0.0.1:8787/workbuddy-ai/v1"
env_key = "BUDDY_API_KEY"
wire_api = "responses"
```

从已设置 `BUDDY_API_KEY` 和 `BUDDY_MODEL` 的终端启动，单次选择该提供商和模型。

```bash
codex -c 'model_provider="buddy"' -m "$BUDDY_MODEL"
```

### 支持的接口

下表中的路径拼接在对应渠道的 OpenAI 兼容 Base URL 后。默认开启鉴权，支持 `Authorization: Bearer <Key>` 或 `x-api-key: <Key>`。

| 用途 | 方法与相对路径 | 渠道 |
| --- | --- | --- |
| 模型目录 | `GET /models` | 全部 |
| OpenAI 兼容对话 | `POST /chat/completions`、`POST /responses` | 全部 |
| Anthropic 兼容对话 | `POST /messages`、`POST /messages/count_tokens` | 全部 |
| 图片生成与编辑 | `POST /images/generations`、`POST /images/edits` | WorkBuddy、WorkBuddy AI |
| 搜索与网页抓取 | `POST /search`、`POST /agentic_search`、`POST /webfetch` | WorkBuddy、WorkBuddy AI |

具体能力取决于上游账号权限和模型目录。QwenWork 仅提供对话相关能力。

## 多账号调度

每个渠道分别保存策略和账号顺序。拖动卡片或使用右键菜单调整优先级。**单击卡片只切换当前查看的账号**，实际请求由调度策略决定。

| 策略 | 选择规则 | 适用场景 |
| --- | --- | --- |
| **顺序消耗**（默认） | 从第一位开始，额度耗尽后记住下一位。重新排序后从新的第一位开始 | 先用完指定账号的积分 |
| **均衡轮询** | 同一渠道、同一模型在可用账号间轮流分配请求。重启后轮询重新开始 | 按请求次数分摊负载 |
| **手动优先** | 固定主账号。主账号暂不可用时按卡片顺序选择备用账号，恢复后优先使用主账号 | 日常固定使用一个账号 |

例如，A 排在 B 前面，A 暂时不能调用某个模型时，B 可以接管这次请求。顺序消耗不会因为这一次临时切换就永久改变优先级。付费额度耗尽时，账号仍可尝试目录中标为免费的模型。

对于部分明确的上游拒绝，网关在尚未开始输出时最多尝试一个同渠道备用账号。已经开始输出的对话不会自动换号重发。可在 **调用详情** 中核对最终处理账号。

## 模型探测

**全部账号** 展示渠道合并后的模型列表和账号覆盖数，**当前账号** 只显示所选账号的模型。覆盖数描述当前可参与调度的账号数，标记为「未探测」的模型还没有实测结果。

| 操作 | 实际范围 |
| --- | --- |
| 模型行的 **测试** | 用当前查看的账号测试一个模型 |
| **一键探测 → 快速探测** | 按模型去重，每个模型先测一个账号，失败后再尝试备用账号 |
| **一键探测 → 完整探测** | 逐个测试符合条件的账号与模型组合 |
| **清除探测** | 清除当前渠道的探测记录，保留调用统计 |

> **测试和探测会实际调用上游，可能消耗积分。** 假设两个账号都支持相同的 20 个候选模型，快速探测有 20 个任务，完整探测有 40 个任务。重试会增加实际请求数。进度条会分别显示已完成任务和已发送次数，停止后保留已完成的结果。探测状态有效期为 24 小时。

## 用量统计

在 **概览** 选择今日、昨日、近 7 天、近 30 天或累计。趋势图可在 Token 和请求次数之间切换，累计跨度超过 60 天时按周展示，超过 365 天时按月展示。

- **今日账号用量** 始终按本机当天显示。点击账号可查看每日最后一次有效积分余额。余额变化可能包含充值和其他客户端的消费。
- **用量明细** 支持按模型、渠道或账号汇总。可筛选渠道、搜索模型、展开模型查看账号分布，或将筛选后的汇总行导出为 CSV。
- **调用详情** 可筛选全部、成功、失败、已取消和限流。点击单条记录查看协议、请求路径、流式标记、首字耗时和错误摘要。

| 指标 | 统计口径 |
| --- | --- |
| 总 Token | 已返回的输入加输出。缓存命中已包含在输入中，不重复相加 |
| 非缓存输入 / 命中率 | 非缓存输入为输入量减去缓存命中量。命中率为缓存命中量除以输入量 |
| 请求成功率 | 2xx 请求数除以全部已记录请求数 |
| 服务成功率 | 2xx 请求数除以扣除 499 后的请求数，429 仍在分母中 |
| 取消 / 限流 / 失败 | 499 归为取消或中断，429 归为限流，其余非 2xx 归为失败 |

每条网关调用记录只计一次，自动切换后归入最终账号。未返回用量的请求仍计次数。登录、健康检查、App 内模型测试和探测不计入调用统计。逐条记录保留 90 天，汇总长期保存。

## 数据与升级

默认情况下，运行数据位于 App 旁边的 `BuddyGatewayData/`。如果 App 所在目录不可写，则使用 `~/Library/Application Support/BuddyGateway/`。启动前设置 `BUDDY_GATEWAY_DATA_DIR` 可以指定其他数据目录。

```text
BuddyGateway-Run/
├── BuddyGateway.app
└── BuddyGatewayData/
    ├── accounts.json       登录凭据和模型目录
    ├── config.json         端口、渠道 Key 和调度设置
    ├── model-status.json   模型探测结果
    ├── usage.db            调用明细、汇总和余额快照
    └── admin.sock          运行中的本机管理接口
```

- **升级** 退出 App，备份整个数据目录，在原输出目录重新构建或替换 `BuddyGateway.app`。构建脚本覆盖旧版前会把旧 App 保存为 `.BuddyGateway-backups/previous.zip`。应用备份不包含账号和统计数据。
- **迁移** 退出 App 后将应用和数据目录一起移动。SQLite 运行时可能有配套的 `-wal` 和 `-shm` 文件，备份时请保留整个目录。
- **隐私** 本机网关会将请求发送到所选上游。统计库记录账号标识、模型、时间、状态、用量和诊断摘要。请勿上传数据目录或包含真实 Key 的配置、截图及日志。**复制代码** 会包含完整 Key，即使界面已将它隐藏。

## 常见问题

| 现象 | 建议检查 |
| --- | --- |
| `/health` 无法连接 | 确认 App 正在运行、代理已启动、端口与设置一致。切换端口发生冲突时会保留原端口 |
| 返回 401 | 先核对渠道和 Key。重置 Key 后要同步更新客户端。账号卡片提示登录失效时重新登录 |
| 返回 404 | 检查渠道前缀，确认模型 ID 出现在该渠道的目录中 |
| 返回 403 / 11158 | 检查账号套餐和模型权限，换用当前账号可用的模型 |
| 返回 429 / 503 | 查看账号是否处于冷却、停用或额度不足状态，避免连续重试 |
| 返回 `unsupported_feature` | 检查所选渠道是否支持该接口，尤其是 QwenWork 的图片和搜索请求 |
| 升级后看不到账号 | 检查新旧 App 使用的数据目录是否一致，尤其是移到其他目录或改用环境变量后 |

## 开发与测试

- [Go 内核](core/) 负责 OAuth、账号调度、协议转换、上游调用和 SQLite 统计。
- [SwiftUI 界面](macos/Sources/BuddyGatewayApp/) 通过本机 Unix Socket 与内核通信。
- [构建脚本](scripts/build-app.sh) 支持 `BUDDY_APP_OUT` 指定输出目录、`BUDDY_BUILD_DIR` 指定编译缓存目录。建议显式指定输出目录，避免覆盖其他安装。版本、源码指纹和构建时间可在设置中查看。

在仓库根目录执行以下命令，分别检查内核和界面。

```bash
(cd core && go test -race -count=1 ./... && go vet ./...)
(cd macos && swift build -c release)
```

<details>
<summary>本机管理接口速查</summary>

以下接口只通过 `admin.sock` 提供。管理接口的渠道标识为 `workbuddy`、`codebuddy`、`qwenwork`，其中 `codebuddy` 对应外部路径 `/workbuddy-ai`。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/admin/status`、`/admin/accounts` | 运行状态与账号列表，状态响应包含配置，请勿公开 |
| GET / PUT | `/admin/config`、`/admin/schedules/{product}` | 网关配置和渠道调度 |
| GET | `/admin/models/channels?product=codebuddy` | 渠道目录、账号级模型与探测任务数 |
| POST | `/admin/models/probe`、`/admin/models/probe/stop?id=…` | 启动或停止探测 |
| GET | `/admin/models/probe?id=…` | 探测进度 |
| DELETE | `/admin/models/probe?product=codebuddy` | 清除指定渠道的探测结果 |
| GET | `/admin/usage?range=today`、`/admin/balances` | 用量汇总和余额历史 |
| GET | `/admin/usage?range=today&details=1&filter=failed` | 筛选调用详情，使用 `before` 传入上一页最后展示的记录 ID |

`range` 接受 `today`、`yesterday`、`7d`、`30d`、`all`。`filter` 接受 `success`、`failed`、`canceled`、`limited`，省略时返回全部。明细每页展示 50 条，接口最多返回 51 条供判断是否有下一页。

</details>

## 许可证

[MIT License](LICENSE) · Copyright © 2026 hdc-hub
