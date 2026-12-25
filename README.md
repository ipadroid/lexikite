# LexiKite

面向家庭的英语单词与句子闪卡 Web/PWA。React + TypeScript 前端、Go API、SQLite、本机 Kokoro ONNX 语音。

**本地优先，不依赖互联网**：词典、语音合成、判分与复习调度全部在本机完成；断网时已缓存的页面、录音和练习仍然可用，恢复连接后自动补传。

> **产品与在线指南**：[LexiKite 官网](https://lexikite.pages.dev/) · [在线用户指南](https://lexikite.pages.dev/docs/)

> **首次使用请看 [用户手册](docs/manual/USER_MANUAL.md)** —— 面向家长和学生的完整操作说明。

---

## 目录

- [核心能力](#核心能力)
- [文档导航](#文档导航)
- [快速开始（本地开发）](#快速开始本地开发)
- [客户发布包](#客户发布包)
- [生产部署](#生产部署)
- [账号与权限模型](#账号与权限模型)
- [架构要点](#架构要点)
- [开发检查](#开发检查)
- [常用接口](#常用接口)
- [已知边界](#已知边界)

---

## 核心能力

| 能力 | 说明 |
| --- | --- |
| **家庭学习档案** | 一个账号下建多个档案（孩子 / 本人），各自独立的作答记录、巩固进度与家庭任务，共享家庭词库和音频资源 |
| **家长 / 学生双模式** | 家长模式管理全部资料；学生模式只保留任务、学习、练习、进度，返回家长模式需校验账号密码 |
| **教材目录与覆盖率** | 教材 → 册次 → 单元三级目录，每个层级显示覆盖率（练过/总数）与掌握度（已掌握/总数） |
| **公共教材按册添加** | 从公共资料库一键把整册教材复制到家庭目录，卡片获得全新 ID，与公共原版完全独立 |
| **卡片库与词典补全** | 输入英文后从本机 ECDICT 自动填入音标与中文，手填内容受保护 |
| **模板批量导入** | Excel / CSV 一行一张卡片，可按教材 + 册次 + 单元三级路径分组，导入前预览、重复识别、整批事务写入 |
| **七种练习题型** | 中译英、英译中、听写、句子填空、句子排序、单词排序、打字拼写 |
| **组卷练习** | 随机抽题或手动勾选，按「全部 / 待复习 / 需要再练」筛选，每套 1–50 题，预览后锁定题目与顺序 |
| **记忆曲线 V1 复习** | 各题型独立按 1 / 3 / 7 / 14 天阶梯推进，每日自动精选最多 8 题的复习计划 |
| **今日复习计划** | 家长早看与孩子晚做拿到同一份安排快照，完成后区分「稳固保持 / 攻克进步 / 仍需巩固」 |
| **家庭任务布置** | 家长按教材、单元、学习档案布置任务，可设截止时间与测验模式（禁止查看答案并锁定其他页面） |
| **学习记录与报告** | 今日复习进展、近七日表现、待完成任务、错题明细与逐题作答时间轴 |
| **本机语音合成** | Kokoro ONNX 神经语音（默认 `af_heart` 美式女声），整句生成，正常 / 慢速各自独立 |
| **个人录音上传** | MP3 或 PCM 16-bit WAV（≤10 MB）覆盖默认录音，仅作用于本账号 |
| **离线与同步** | IndexedDB 按账号隔离保存，服务端 SQLite 为准；断网可继续编辑与练习，恢复后自动补传 |
| **平台管理后台** | 独立会话与路径前缀，维护公共卡片库与公共教材、启用/停用家庭账号、配置 SMTP 并查看发送记录与系统日志 |
| **五套界面主题** | 经典 / 深夜 / 晨光 / 星空探险 / 草莓花园，侧栏、登录页、设置页与后台随时切换，当前浏览器记忆，含自绘卡通装饰 |

**各功能的具体操作步骤见 [用户手册](docs/manual/USER_MANUAL.md)。**

---

## 文档导航

完整分类见[文档导航](docs/README.md)。

| 文档 | 内容 |
| --- | --- |
| [用户手册](docs/manual/USER_MANUAL.md) | 家长与学生的完整操作指南：注册登录、学习档案、任务布置、卡片与导入、练习与复习、进度查看、语音库、设置与备份、管理员后台、FAQ |
| [项目整体架构与技术栈](docs/architecture/ARCHITECTURE.md) | 进程关系、数据存储、本地词典、音标来源、语音生成与播放、模型目录及下载地址、接口清单与排查 |

---

## 快速开始（本地开发）

需要 Node.js 20+、Go 1.26.11+ 和 C 编译器（构建原生语音绑定）。项目通过 `go.mod` 固定修补后的工具链，启用默认的 Go 自动工具链下载时会自动获取。**客户运行完整发布包不需要安装这些工具，也不需要 Python。**

```sh
npm install
make setup-go-tts        # 下载带 SHA256 校验的 Kokoro 模型包并构建 Go 语音 worker
make setup-dictionary    # 下载离线词典及许可证
```

分别在两个终端运行：

```sh
make api                 # Go API：127.0.0.1:8080
make web                 # Vite 开发服务：http://localhost:5173
```

打开 http://localhost:5173 。API 在 127.0.0.1:8080，默认自动启动 `bin/wordy-tts`，Go 语音服务在 127.0.0.1:8861。启动模型需要几秒，界面自动更新引擎状态。

| 环境变量 | 作用 |
| --- | --- |
| `WORDY_TTS_URL` | 指定兼容的语音服务地址 |
| `WORDY_TTS_BINARY` | 指定 Go 语音 worker 可执行文件路径 |
| `WORDY_DATA_DIR` | 数据库、录音与词典索引的存放目录 |
| `WORDY_AUDIO_PREPARE_INTERVAL=0` | 关闭常速录音的定时预生成 |
| `WORDY_AUDIO_FORMAT=wav` | 生成音频格式缺省为 WAV（管理员可在后台「系统设置」改配置，优先于此缺省；无 ffmpeg 时自动回退 WAV） |
| `WORDY_FFMPEG_BINARY` | 指定 FFmpeg 路径（MP3 转码需要带 `libmp3lame` 的构建） |

开发与预览服务默认仅监听本机，禁止通过静态文件、`?raw` 或 `/@fs` 读取 data、备份、模型、发布包及环境文件。不要把开发服务当作公开部署入口。

**如果升级后仍显示旧页面**：先确认 API 和 Vite 均在运行，再打开 http://localhost:5173/update.html （发布包使用 http://localhost:8080/update.html ）。此入口只移除旧版页面缓存并重新打开首页，保留 IndexedDB 学习数据和录音缓存。

**Python 语音回退**：Python 代码完整保留。已有环境可停止 API 后执行 `WORDY_TTS_PROVIDER=python make api` 恢复旧 worker（8860）；切回 Go 则正常执行 `make api`。前端、卡片、卡片库、答题数据和已下载音频共用。新生成的 Go / Python 录音使用不同资源 ID，旧录音不强制重做。尚未安装 Python 依赖时，开发者可用原来的 `make setup-tts`。

---

## 客户发布包

`make package` 为当前构建机器生成 `release/wordy-<系统>-<架构>.tar.gz`。打包脚本支持 macOS / Linux 本机构建，包含前端、API、Go worker、原生运行库、模型和音素数据；**明确不包含** `.venv-tts`、Python 脚本、个人数据库或作答数据。

解压运行 `./start.sh`，打开 http://localhost:8080 。客户无需下载模型或设置 Python 环境。

当前实际验证平台为 macOS Intel；其他平台仍需各自构建和验证。

---

## 生产部署

生产环境用 systemd 托管 API 与语音 worker，用 Podman Nginx 反代 HTTPS，并用 lego 完成证书自动续期。

部署要点：

- API 仅监听回环地址（如 `127.0.0.1:18080`），由反向代理对外暴露；
- 对外来源必须写进 `WORDY_ALLOWED_ORIGINS`，并设置 `WORDY_COOKIE_SECURE=true`；
- 内部语音 worker 只接受回环地址的非浏览器请求，**不应公开代理**；
- 应用配置、数据库、录音与邮件密钥放在独立数据目录，升级前先备份。

---

## 账号与权限模型

**三级作用域**：账号 → 学习档案 → 卡片库。卡片、卡片库、答题记录、教材与册次全部按账号隔离保存在服务器 SQLite；作答记录再按学习档案过滤，练习候选、复习计划和覆盖率统计再按卡片库过滤。

**两套独立账号体系**：

| | 家庭账号 | 平台管理员 |
| --- | --- | --- |
| 账号表 | `users` | `platform_admins` |
| 会话 Cookie | `wordy_session` | `wordy_admin_session` |
| 路径前缀 | `/api` | `/api/admin` |
| 入口 | 首页 | `/admin` |
| 能力 | 只读写本账号数据、复制公共卡片库、管理自己的档案与任务 | 维护公共库、导入导出公共库、启用/停用家庭账号、配置 SMTP、查看只读系统日志 |

平台管理员会话**完全看不到家庭学习数据**，家庭会话访问 `/api/admin/*` 会得到 403。

**公开注册恒为普通家庭账号**，没有预设账号或密码（包括首位注册用户）。平台管理员需通过命令行安全初始化：

```bash
printf '%s\n' '你的强密码' | go run ./cmd/api init-admin --username platform_admin --password-stdin
```

也支持环境变量 `WORDY_ADMIN_PASSWORD`。重复执行不会修改已有密码，也不会升级同名家庭用户。

**学生模式是白名单**：只允许读取当前档案的卡片、卡片库、作答、复习计划与覆盖率，以及提交作答、开始任务、组卷练习、查询词典与音频。学生不能创建或撤回家庭任务、不能管理卡片库与教材。切回家长模式必须校验当前家庭账号密码。

**旧版数据不自动分配**：旧版没有账号的数据不自动归给新注册用户；旧版在线迁移特权接口（`/api/auth/legacy`、`/api/auth/import-legacy`）已停用（恒返回 403），现有公共资料、媒体和账号内容保留。

---

## 架构要点

```mermaid
flowchart LR
    UI[浏览器：React / TypeScript] --> API[Go API：127.0.0.1:8080]
    UI <--> IDB[IndexedDB：卡片、记录、查询缓存]
    UI <--> CACHE[CacheStorage：页面与音频]
    API <--> DB[SQLite：data/wordy.db]
    API --> DICT[词典索引：dictionary.db]
    CSV[ECDICT CSV] --> DICT
    API --> AUDIO[语音准备与转码队列]
    AUDIO --> GO[Go 语音 worker：8861]
    GO --> MODEL[Kokoro + 音色 + 音素数据]
```

| 层次 | 技术 |
| --- | --- |
| 界面 | React 18、TypeScript 5.6、CSS、lucide-react |
| 前端构建 | Vite 6 |
| 浏览器存储 | IndexedDB、CacheStorage、Service Worker |
| 后端 | Go 1.26（工具链固定 1.26.11），标准库 `net/http` |
| 业务数据库 | SQLite（`modernc.org/sqlite`） |
| 账户与会话 | bcrypt、随机会话 Cookie、SQLite |
| 模板导入 | `encoding/csv`、`excelize/v2` |
| 离线词典 | ECDICT CSV + 独立 SQLite 索引 |
| 默认语音 | `sherpa-onnx-go` + ONNX Runtime + Kokoro 1.0（`af_heart`） |
| 音频格式 | 模型输出 24 kHz PCM16 WAV，FFmpeg 后台转 64 kbps MP3 |
| 自动检查 | Go `testing` / race / vet、Vitest、npm audit / govulncheck |

**复习调度**：由后端 `cmd/api/review_scheduler.go` 的 `ReviewScheduler` 接口统一计算，当前实现 `ladder_v1`。状态粒度为 `(卡片, 题型)`，各题型独立计算。只有独立答对（未用提示、未揭晓）才推进阶段，间隔为 1 / 3 / 7 / 14 天；两次独立答对之间必须间隔 ≥ 20 小时，间隔不足不升阶也不刷新到期时间；答错或用了提示 / 揭晓则阶段清零，10 分钟后开放短时再练。每日计划以当天 0 点前的历史作答生成幂等快照，最多 8 题，同一卡片一天只出现一次。**尚未接入 FSRS**，后续替换算法只需实现新的 `ReviewScheduler`。

**默认 TTS 录音在同一服务器全局复用**：相同文本、语速、音色与模型版本只生成一份，不按账号或卡片库重复存储；每个用户仍通过独立的媒体授权访问。

**上传录音是当前账号的个人覆盖**，优先于默认录音，不改写共享资源，也不影响其他账号。

更多实现细节见 [架构文档](docs/architecture/ARCHITECTURE.md)。

---

## 开发检查

```sh
make test        # go test ./... + npm test + npm run build
make security    # npm audit + 固定版本 govulncheck
```

扫描结果不替代权限测试和人工审查。

本地 Go API 运行后可 `make test-go-tts` 验证单词、整句、慢速、数字、缩写、词典外词及无效请求，生成 WAV 样本到 `test-results/tts`。切换到 Python 后仍可使用 `make test-tts` 验证回退。

测试覆盖判分、跨天复习、同日重复与去重、播放器异步竞争/停止/错误、SQLite 幂等和导入回滚、WAV 校验、音频任务去重/文件缺失/中断恢复。

---

## 常用接口

家庭接口前缀 `/api`，管理员前缀 `/api/admin`。完整清单与排查示例见[架构文档](docs/architecture/ARCHITECTURE.md#11-常用接口与排查)。

| 接口 | 用途 |
| --- | --- |
| `GET /api/health` | 存活检查 |
| `GET /api/auth/status`、`GET /api/auth/captcha` | 注册状态、图形验证码 |
| `POST /api/auth/register`、`POST /api/auth/login` | 注册 / 登录 |
| `POST /api/auth/password/reset/send`、`POST /api/auth/password/reset` | 找回密码 |
| `GET/POST /api/cards`、`GET/POST /api/collections`、`GET/POST /api/attempts` | 卡片 / 卡片库 / 作答记录 |
| `GET /api/dictionary?text=…` | 本地词典查询 |
| `GET /api/engine` | 语音引擎状态 |
| `POST /api/media/resolve`、`GET /api/media/{id}`、`GET /api/media/{id}/file` | 音频解析、状态与下载 |
| `POST /api/media/upload?text=…&speed=normal` | 上传个人录音 |
| `GET /api/review/today`、`GET /api/review/progress` | 今日复习计划 / 卡片巩固进度 |
| `POST /api/practice-papers/preview`、`POST /api/practice-papers` | 组卷预览与锁定 |
| `GET/POST /api/assignments`、`GET /api/assignments/{id}/report` | 家庭任务与报告 |
| `GET /api/backup`、`POST /api/restore` | JSON 备份导出与合并恢复 |

旧 Wiktionary 音频接口（`/api/pronunciation`、`/api/audio`）仅保留供后续参考，不用于默认播放。

---

## 已知边界

当前**尚未实现**的能力：

- 任意句子的自动翻译、整句连读音标；
- 第三方云同步与云端账号托管；
- 自动语义判分（句子答案与参考表达不同时提示核对，不宣称能理解所有正确译法）；
- FSRS 等更精细的记忆曲线算法（当前为可解释的 1/3/7/14 天阶梯）。

其他约束：

- 开发模式不注册 Service Worker，需运行 Vite 才能打开页面；生产构建预缓存 HTML/JS/CSS，已访问并完成安装后可断网刷新。
- 首次打开且没有缓存时不能离线使用；浏览器清理站点数据会移除其离线副本，电脑数据仍在 `data/`。
- 已下载音频从浏览器缓存直接播放；电脑已保存但浏览器未下载的条目仍需 API。
- 模板导入每次最多 5,000 张、文件不超过 2 MB；不支持旧 `.xls`、加密文件或公式单元格。
- 组卷单套最多 50 题；同一张卡片在一套题里只出一次。
- 卡片库标签最多 8 个，每个不超过 24 字。
- JSON 备份单份上限 64 MiB。
- 记忆曲线只调度 6 种题型；打字拼写独立记录，不参与复习调度。

## 开源许可

项目自有源代码采用 [Apache-2.0](LICENSE)。第三方依赖和素材适用各自的许可；模型权重、品牌标识和产品截图不随源代码一并授权。详见[第三方许可说明](THIRD_PARTY_NOTICES.md)。

## Linux 和 Windows 自动构建

GitHub Actions 的 [Native build](.github/workflows/native-build.yml) 在 Linux x86_64 和 Windows x86_64 原生环境构建 Web、Go API 与语音 worker。Windows 使用 MSYS2 UCRT64 GCC；两端从 `go.mod` 固定的 sherpa-onnx-go 平台模块取得动态库，不把二进制依赖或模型提交到 Git。流水线校验 Kokoro 模型包，启动服务并检查模型加载、API 和网页。

这是构建验证，不是 Windows 安装包发布。上面的 `make package` 仍适用于 macOS / Linux。
