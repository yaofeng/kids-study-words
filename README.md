# 少儿背单词

给 8–12 岁孩子用的自托管背单词 Web 应用：查词、生词本、按熟练度随机回忆、回忆记录，一个 Docker 容器就能跑在自己的 NAS 上。

界面活泼但不抢注意力，手机和平板都能用；数据完全在自己的设备上。

发布版本的镜像标签是 `v<版本>`（`latest` 跟随 `main` 最新构建），版本号只写在仓库根目录的 `.version` 文件中。

| 查词 | 回忆 | 记录 |
| --- | --- | --- |
| ![查词](docs/screenshots/lookup.png) | ![回忆](docs/screenshots/recall.png) | ![记录](docs/screenshots/records.png) |

## 功能

- **查词**：英译中、中译英；英译中可看本地例句（可选 AI 补充），结果一键加入生词本；已收录的单词会标出所在生词本。
- **生词本**：可建多个生词本并指定默认本；记录加入时间；每个词有 1–10 的熟练度，新词为 5；删除生词本需要再次输入当前密码。
- **生词分组**：在一个生词本内建分组并勾选本内单词；一个词可以同时属于多个分组，分组不跨生词本。
- **回忆**：选一个生词本，只显示英文，点「认识 / 不认识」增减熟练度并显示释义、例句和星级；本轮显示用时和认识数量 / 已回忆数量；小结页会生成本轮评语和最多 3 个难词的记忆小妙招。
  - 随机权重同时考虑熟练度和上次回忆时间：越不熟、越久没复习的词越容易出现。
  - 星级为 1–5 星，支持半星。
- **按范围回忆**：开始前可选全部、低于指定星级（低于 1–5 星）或一个或多个分组；小结页可以沿用上一轮范围或重新选择。
- **回忆记录**：按天分组，记录单词、时间、第几次回忆和是否认识。
- **每日学习报告**：配置 AI 后，每天 23:00（按 `TZ`）由分析 Agent 汇总当天练习，打分、写评语和下一步建议，并在当天练习过的每个生词本里维护「推荐单词」系统分组；报告里会列出当天答错过单词的记忆小妙招；分析过程中的工具调用与 token 增量会实时显示，完成后折叠为「分析过程」；回忆结束后可点「结束今天的复习」立即生成，重新生成会创建新版本并递增 revision。
- **AI 英语学习助理**：所有登录后的业务页面右下角（手机为底部）悬浮一个卡通机器人，打开后以浮窗/底部面板对话。支持新对话、历史、多会话切换、改名、删除、流式回答、停止与失败重试；可携带当前生词本或单词作为上下文，复用全部 15 个 MCP 工具完成查词、生词本/分组/单词/学习记录查询与整理，写操作需在确认卡上确认后执行；服务端限制英语学习话题，回忆未揭示释义时禁用工具并防止泄题。没有配置 AI 时仍可查看和删除历史。
- **MCP 访问**：生成账号级访问令牌，让支持 MCP 的 Agent 列出账号下的儿童，并按儿童管理生词本、分组、单词和读取原始回忆记录。
- **导入导出**：完整导出为 JSON，可合并或覆盖导入，换设备不丢数据。
- **多儿童**：一个账号可以添加多个儿童，每个儿童拥有独立的生词本、单词、分组、回忆记录和学习报告；切换儿童仅在设置页提供。
- **儿童数据导入**：在设置页输入来源账号的用户名和密码后，可以选择一个或多个儿童导入当前账号；来源凭据只用于本次导入，不会保存。
- **账号**：首次打开引导创建账号；之后可在登录页用已有账号的用户名和密码授权注册新账号；账号密码、登录会话和 MCP 令牌属于账号层，儿童学习数据彼此独立；支持修改密码和退出登录。
- **可选 AI 例句**：兼容 OpenAI Chat Completions 的服务，生成结果会缓存，失败时自动退回本地例句。

### 儿童与切换

新账号会自动创建一个名为「默认儿童」的儿童和一个空的「默认生词本」。升级现有数据库时，当前账号的全部生词本、单词、分组、回忆记录、学习报告和 AI 助理会话会迁移到「默认儿童」。儿童可以继续拥有多个生词本。

设置页支持新增、重命名、切换和删除儿童。删除需要输入当前账号密码并二次确认，最后一个儿童不能删除。切换儿童仅在设置页的「当前儿童」区域提供，主导航、业务页面与错误页都不显示儿童名称或切换入口。

浏览器会按应用来源和账号保存当前儿童 ID。登录后如果没有有效的儿童记录，必须先在儿童选择页选择儿童，即使账号只有一个儿童也会显示这个页面。选择页完成前不能进入查词、生词本、回忆、记录或报告页面。

从其他账号导入时，可以勾选一个或多个来源儿童。同名儿童必须逐个选择合并到已有儿童，或填写新名称后新建。合并会按生词本和单词名称去重，保留较高熟练度、较大的回忆次数、较新的回忆时间，并只用来源数据补全目标为空的释义、音标和例句。分组成员取并集，回忆记录按单词、回忆时间和认识与否去重。目标儿童已有同日期报告时保留目标报告。AI 助理历史、MCP 配置和令牌不跨账号导入。

## 快速开始（Docker）

```yaml
# docker-compose.yml
services:
  study-words:
    image: <dockerhub-user>/kids-study-words:latest
    ports:
      - "8080:8080"
    volumes:
      - study-words-data:/data
    environment:
      TZ: Asia/Shanghai
      # 用 HTTPS 访问时改成 true
      COOKIE_SECURE: "false"
    restart: unless-stopped

volumes:
  study-words-data:
```

```bash
docker compose up -d
```

打开 `http://<NAS-IP>:8080`，按提示创建账号即可。镜像已内置离线词典，无需额外下载。

也可以从源码构建：

```bash
cp .env.example .env
docker compose up -d --build
```

## 配置 AI 例句（可选）

设置以下环境变量后重启容器：

| 变量 | 说明 |
| --- | --- |
| `AI_BASE_URL` | OpenAI 兼容接口地址，例如 `https://api.deepseek.com/v1` |
| `AI_API_KEY` | API key。只由服务端读取，不会写日志或渲染到页面 |
| `AI_MODEL` | 模型名，例如 `deepseek-chat` |

常见服务的 base URL：

- DeepSeek：`https://api.deepseek.com/v1`
- Kimi（Moonshot）：`https://api.moonshot.cn/v1`
- OpenAI：`https://api.openai.com/v1`

三项都配置后才启用。本地例句不足两条时才会请求 AI；结果按单词缓存，之后查同一个词不再重复请求。

### 每日学习报告

配置同一组 AI 环境变量后，服务端会在 `TZ` 时区的每天 23:00 为当天回忆了不少于 20 次（同一个词答 2 次记 2 次）的用户运行分析 Agent 生成学习报告，并按生词本维护 20–30 个推荐词。报告由 Agent 通过工具调用读取当天的回忆记录并写入结果；单次运行的 LLM 调用次数和总时长都有硬上限（见 `REPORT_AGENT_MAX_LLM_CALLS` / `REPORT_AGENT_TIMEOUT`），超出后立即终止并记录 `agent_budget_exceeded` / `timeout`，不会自动重跑或回落到旧流程。报告里的记忆小妙招只覆盖当天答错过、且仍然存在的单词。

没有配置 AI 时，定时生成暂停，「学习报告」页面会提示需要配置 AI。回忆结束后的「结束今天的复习」按钮会以点击时刻为截止点立即生成当天报告；手动「重新生成」会创建新的 run 和截止点并递增报告版本。生成过程中工具调用与 token 增量实时显示，完成后折叠为「分析过程」；失败时页面展示可读的错误原因和「重新生成」。

### AI 英语学习助理

AI 助理复用同一组 AI 环境变量；未配置完整 AI 时机器人仍会显示，可查看/删除历史会话，但不能发送新消息。单次对话运行默认最多调用模型 100 次、总时长 10 分钟（`CHAT_AGENT_MAX_LLM_CALLS` / `CHAT_AGENT_TIMEOUT`）；超出预算或超时会结束本次回答并保留可重试提示。话题检查也计入本次运行预算。聊天记录保存在自托管 SQLite 中，同一账号换设备后可以从历史续聊。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | 监听端口 |
| `DATA_DIR` | `./data` | SQLite 数据目录（容器内为 `/data`） |
| `DICT_PATH` | `./data/dict.db` | 离线词典路径（镜像内为 `/app/dict.db`） |
| `TZ` | `Asia/Shanghai` | 时区，影响「今天」的分组和日期显示 |
| `COOKIE_SECURE` | `false` | HTTPS 部署时设为 `true` |
| `AI_BASE_URL` | 空 | AI 接口地址 |
| `AI_API_KEY` | 空 | AI key |
| `AI_MODEL` | 空 | AI 模型名 |
| `REPORT_AGENT_MAX_LLM_CALLS` | `24` | 单次报告生成允许的最多 LLM 调用次数；超出立即终止 |
| `REPORT_AGENT_TIMEOUT` | `10m` | 单次报告生成的总时长上限 |
| `CHAT_AGENT_MAX_LLM_CALLS` | `100` | 单次 AI 助理对话运行允许的最多 LLM 调用次数（含话题检查）；超出立即终止 |
| `CHAT_AGENT_TIMEOUT` | `10m` | 单次 AI 助理对话运行的总时长上限 |

## 生词分组与回忆范围

在生词本详情页的「分组」区域新建分组，点进组页面勾选本内单词。开始回忆前会进入范围页，可以选择：

- 全部
- 低于指定星级（2–10 级对应低于 1 星到低于 5 星）
- 一个或多个分组

小结页的「再来一轮」沿用上一轮范围，「换个范围」回到范围页。小结页的本轮评语和记忆小妙招由 AI 生成，刷新不会重复生成；未配置 AI 时不显示。记忆小妙招只覆盖仍然存在的单词。

## MCP 访问

在「设置 → MCP 访问」生成访问令牌。令牌只显示一次，数据库只保存它的哈希；重新生成或撤销后旧令牌立即失效。修改密码也会撤销令牌。

客户端配置示例：

```json
{
  "mcpServers": {
    "study-words": {
      "type": "http",
      "url": "https://your-host/mcp",
      "headers": {
        "Authorization": "Bearer mcp_..."
      }
    }
  }
}
```

Claude Code：

```bash
claude mcp add --transport http study-words https://your-host/mcp \
  --header "Authorization: Bearer mcp_..."
```

说明：

- 令牌是完整账号凭证，只通过 HTTPS 使用，不要提交到仓库或分享。
- 反向代理需要放行 `/mcp` 的 POST；不需要 Cookie。
- 服务端以 stateless + JSON 响应运行，不依赖长连接。
- 令牌保持账号级，可访问所属账号下的全部儿童；手机端设置页仍只管理一枚账号令牌。
- 提供 `list_children`（返回当前令牌所属账号儿童的 `id` 和 `name`，用于先枚举再指定），以及 `list_notebooks`、`create_notebook`、`rename_notebook`、`list_words`、`add_word`、`remove_word`、`list_groups`、`get_group`、`create_group`、`rename_group`、`delete_group`、`add_group_words`、`remove_group_words`、`query_recall_logs`，共 15 个工具。
- 除 `list_children` 外的儿童范围工具都支持可选参数 `child_id` 和 `child_name`：`child_id` 是稳定的首选标识（儿童重命名后仍可用），`child_name` 用于便捷调用（去首尾空格、不区分大小写）；两者同时传入时必须指向同一儿童。
- 账号只有一个儿童时，儿童范围工具可以不传儿童参数，自动使用该唯一儿童；账号存在多个儿童时必须显式传入 `child_id` 或 `child_name`，不传返回「需要指定儿童，请传入 child_id 或 child_name」，不再自动落到任何儿童。单儿童账号的现有客户端无需修改即可继续调用，其余工具响应结构保持不变。
- 服务端始终按「令牌所属账号 + 儿童 ID」校验归属，不接受调用方传入账号 ID；儿童不存在、已删除或不属于令牌账号时统一返回「儿童不存在或不可用」，不泄露其他账号信息。
- 网页内的 AI 助理使用同一套工具：不传儿童参数时仍跟随当前网页儿童，显式传入 `child_id`/`child_name` 时按同样规则解析与校验。
- 学习分析由 Agent 基于 `query_recall_logs` 的原始记录自行完成；系统不内置分析算法。

## 本地开发

需要 Go 1.26+ 和 Node.js（只用于编译 Tailwind CSS）。

```bash
make fetch-data   # 下载 ECDICT（约 63MB）和 Tatoeba 句对，自动校验 SHA-256
make dict         # 生成 data/dict.db
make css          # 编译 Tailwind CSS 到 web/static/app.css
make dev          # 启动 http://localhost:8080
make test         # 运行全部测试
```

首次启动会引导创建账号。忘记密码时可以在容器内重置：

```bash
docker compose exec study-words /app/study-words reset-password <用户名>
```

## 备份与迁移

- **应用内**：设置 → 导出数据，得到包含生词本、单词、释义、例句、熟练度和回忆记录的 JSON 文件；导入时可选合并或覆盖。旧版本导出文件会导入当前选中的儿童。
- **跨账号儿童导入**：设置 → 从其他账号导入儿童，输入来源账号凭据后选择要导入的儿童。凭据只用于当前请求，不会写入数据库或日志。
- **整个实例**：备份 Docker 卷 `study-words-data`，其中 `study.db` 是全部数据。

## GitHub Actions 与镜像发布

仓库包含两个 workflow：

- `ci.yml`：`gofmt`、`go vet`、`go test`、`go build`。
- `docker.yml`：测试通过后构建 `linux/amd64` 和 `linux/arm64` 镜像并推送到 Docker Hub；
  `main` 推送 `latest`、`v<版本>` 和 `sha-*`，版本号取自 `.version`。

发布新版本时先修改 `.version` 再推送；设置页显示的版本和镜像的 `v<版本>` 标签都来自这个文件。

在仓库的 Actions secrets 中配置：

| Secret | 说明 |
| --- | --- |
| `DOCKERHUB_USERNAME` | Docker Hub 用户名 |
| `DOCKERHUB_TOKEN` | Docker Hub access token（不要使用账号密码） |

由仓库所有者在 GitHub 页面或本地 `gh secret set` 设置，token 不需要、也不应该出现在代码或对话里。

## 数据来源与许可

- 词条：[ECDICT](https://github.com/skywind3000/ECDICT)（MIT，固定提交并校验 SHA-256）
- 例句：[Tatoeba](https://tatoeba.org/) 中英句对，经 [manythings.org](https://www.manythings.org/anki/) 整理（CC-BY 2.0 FR）
- 前端：[htmx](https://htmx.org/)（BSD-2-Clause）、[Tailwind CSS](https://tailwindcss.com/)（MIT）、[Nunito](https://fonts.google.com/specimen/Nunito)（OFL-1.1）

详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 已知限制

- 注册新账号需要已有账号的用户名和密码，没有公开注册入口。
- 只能把词典里查到的词加入生词本，不支持手动造词。
- AI 例句是可选项；不配置时使用本地句对，没有本地例句的词会显示英文释义。
- 回忆进度保存在服务端内存中，重启服务会结束当前这一轮。

## License

[MIT](LICENSE) © 2026 YaoFeng
