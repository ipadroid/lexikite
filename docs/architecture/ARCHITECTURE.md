# LexiKite 项目架构与技术栈

本文描述当前代码的实现，供本地开发、排查问题和制作客户部署包使用。快速启动见 [README](../../README.md)，面向家长和学生的操作说明见 [用户手册](../manual/USER_MANUAL.md)。

## 1. 项目组成

LexiKite 是以本机使用为主的英语闪卡 Web/PWA。浏览器负责界面、练习和离线副本；Go API 管理学习数据、本地词典和音频任务；独立 Go 语音进程调用 Kokoro 模型生成录音。

默认运行链路不依赖 Python，也不需要在线翻译或在线 TTS。Python 语音实现仍保留在源码中，可通过配置切回。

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
    AUDIO -. 配置切换 .-> PY[保留的 Python worker：8860]
```

### 运行方式与端口

| 组件 | 地址 / 文件 | 职责 |
| --- | --- | --- |
| Vite 开发服务 | `http://localhost:5173` | 热更新；将 `/api` 代理到 Go API |
| Go API | `http://127.0.0.1:8080` | 数据接口、词典查询、音频资源；同时可以提供 `dist/` 中的生产页面 |
| Go 语音 worker | `http://127.0.0.1:8861` | 默认语音生成进程，由 API 启动和停止 |
| Python 语音 worker | `http://127.0.0.1:8860` | 可选回退，不与默认 Go worker 同时自动启动 |

开发时通常打开 5173。执行 `npm run build` 后，只启动 API 也能通过 8080 打开页面；客户发布包使用这种方式，不需要 Vite 或 Node.js。

API 默认仅绑定本机回环地址。现已支持账号、管理员和普通用户；浏览器“同步”指当前账号与该服务器的 SQLite 同步。其他设备连接同一服务并登录相同账号，可恢复服务端数据；当前不包含独立的云托管或第三方账号服务。

## 2. 技术栈

| 层次 | 当前技术 | 用途 |
| --- | --- | --- |
| 界面 | React 18、TypeScript 5.6、CSS、lucide-react | 闪卡、卡片库、练习、查询侧栏与音频状态 |
| 前端构建 | Vite 6 | 开发服务、生产 JS/CSS 构建 |
| 浏览器存储 | IndexedDB、CacheStorage、Service Worker | 离线数据、待同步记录、音频缓存及生产页面缓存 |
| 后端 | Go 1.26，工具链固定 1.26.11；标准库 `net/http` | HTTP API、任务队列、文件处理及子进程管理 |
| 业务数据库 | SQLite，`modernc.org/sqlite v1.34.5` | 卡片库、卡片、答题记录和媒体元数据 |
| 账户与会话 | bcrypt（`golang.org/x/crypto`）、随机会话 Cookie、SQLite | 注册、登录、退出和管理员权限 |
| 模板导入 | Go `encoding/csv`、`excelize/v2 v2.11.1` | CSV / Excel 模板下载、校验、预览与事务导入 |
| 离线词典 | ECDICT CSV + 独立 SQLite 索引 | 英文词条、音标、中英文释义 |
| 默认语音 | `sherpa-onnx-go v1.13.8` + ONNX Runtime 原生库 + Kokoro 1.0 | 本机 CPU 神经语音生成 |
| 音素处理 | sherpa 1.13.8 中的 eSpeak NG 与模型包词汇数据 | 将英文文本转换为模型需要的发音表示 |
| 音频格式 | 模型输出 24 kHz PCM16 WAV，FFmpeg 后台转为 64 kbps MP3 | 新录音首播、网络分发、离线缓存 |
| 自动检查 | Go `testing` / race / vet、Vitest 4.1.12、npm audit / govulncheck | 判分、权限、任务、缓存、播放器、词典及依赖安全测试 |
| 可选 Python 回退 | kokoro-onnx 0.4.9、onnxruntime 1.23.2、soundfile 0.14.0 | 保留原生成流程，便于对照和切回 |

Go 语音程序通过 CGO 调用原生库；ONNX Runtime 本身不是用 Go 重写的。因此开发者构建语音程序需要 C 编译器，客户运行发布包只需包内的可执行文件和动态库。

固定 sherpa 1.13.8 的原因是保留当前使用的内置 eSpeak 音素流程。升级到 2.x 时需要重新处理外部音素转换，不能只修改依赖版本。

## 3. 代码与数据目录

```text
wordcard/
├── src/
│   ├── App.tsx                 # 主界面、家长/学生双模式导航与学习档案上下文同步
│   ├── AuthGate.tsx            # 登录注册、身份检查与会话过期处理
│   ├── LearnerManager.tsx      # 顶栏学习档案切换器、家长密码解锁弹窗与家庭档案管理
│   ├── CourseCatalogPage.tsx   # 教材 → 册次 → 单元目录、覆盖率/掌握度展示与家长编排
│   ├── AssignmentsPage.tsx     # 家庭任务布置、学生作答入口与分孩子任务报告/错题明细
│   ├── PublicLibrary.tsx       # 公共教材按册一键添加、公共卡片库预览复制与管理员管理
│   ├── TemplateImport.tsx      # CSV/Excel 模板导入预览（含教材/册次/路径统计）与提交
│   ├── CardLibrary.tsx         # 个人/公共卡片的编辑、删除与恢复
│   ├── CardWordFields.tsx      # 英文录入、音标/中文补全及逐字段手填保护
│   ├── SpeedSwitch.tsx         # 全局正常/慢速开关与键盘控制
│   ├── AccountSettings.tsx     # 账号信息、密码与备份恢复
│   ├── CollectionManager.tsx   # 卡片库管理
│   ├── CollectionScopePicker.tsx # 卡片库卡片库选择（标签筛选保留于此）
│   ├── UnitScopePicker.tsx       # 学习/练习共用单元选择器（教材→册→单元弹框，本地优先目录）
│   ├── unitScopePickerModel.ts   # 选择器纯模型：分组、册+单元显示名（带测试）
│   ├── study.ts                # 题型、判分、复习队列
│   ├── StudyLookup.tsx         # 闪卡内查词内容、缓存与异步查询
│   ├── lookup.ts               # 选区识别、卡片内容与词典结果合并
│   ├── player.ts               # 全局唯一播放器
│   ├── media.ts                # 音频任务、下载、校验和缓存
│   ├── AudioControl.tsx        # 喇叭按钮与状态显示
│   ├── db.ts                   # IndexedDB、当前学习档案状态与 HTTP 封装
│   ├── repository.ts           # 本地保存、按学习档案隔离的作答读取与待同步队列
│   └── legacyPending.ts        # R02 遗留空归属 pending 的纯判定（分类/回填/丢弃/节流签名）
├── cmd/
│   ├── api/
│   │   ├── main.go            # 服务入口与语音进程管理
│   │   ├── auth.go            # 用户、密码、会话和数据作用域
│   │   ├── account_data.go    # 公共库复制、用户恢复与旧数据迁移
│   │   ├── store.go           # 业务数据、判分、备份与恢复
│   │   ├── collections.go     # 卡片库接口
│   │   ├── dictionary.go      # ECDICT 导入、索引与查询
│   │   ├── media.go           # 音频任务、文件、版本与上传
│   │   └── pronunciation.go   # 保留的 Wiktionary 音频接口
│   └── tts-go/main.go         # Go Kokoro worker、WAV 编码
├── scripts/
│   ├── setup-go-tts.sh        # 下载默认模型并构建 Go worker
│   ├── setup-dictionary.sh    # 下载离线词典及许可证
│   ├── setup-tts.py           # 安装 Python 回退环境与模型
│   ├── tts_worker.py          # 保留的 Python worker
│   ├── build-sw.mjs           # 为生产资源生成 Service Worker
│   ├── check-go-tts.mjs       # 真实 Go 语音生成验证
│   └── package.sh             # 为当前平台构建部署包
├── bin/wordy-tts              # 开发环境的 Go 语音可执行文件
├── dist/                     # 构建后的前端
├── data/
│   ├── wordy.db              # 用户业务数据
│   ├── audio/                # 生成的 MP3/WAV 和上传的 WAV
│   ├── dictionary/
│   │   ├── ecdict.csv         # 词典源文件
│   │   ├── dictionary.db      # API 自动生成的词典索引
│   │   ├── LICENSE            # 上游许可证
│   │   └── SOURCE.txt         # 源地址、固定版本与校验值
│   └── models/
│       ├── kokoro-go.tar.bz2  # 默认 Go 模型包的下载缓存
│       ├── kokoro-multi-lang-v1_0/
│       ├── kokoro-v1.0.onnx   # 可选 Python 回退模型
│       └── voices-v1.0.bin    # 可选 Python 回退音色
└── release/                  # 当前平台的部署目录和 tar.gz
```

`data/`、`bin/`、`dist/`、`.venv-tts/` 与 `release/` 均不提交版本控制。SQLite 运行时可能产生 `-wal` / `-shm` 辅助文件。

## 4. 本地词典如何工作

### 来源与安装

词典来自 [skywind3000/ECDICT](https://github.com/skywind3000/ECDICT)，不是从 Kokoro 模型里提取的。

执行：

```sh
make setup-dictionary
```

安装脚本使用固定版本 `39cfb9672c0906b63569e0453c2e6abfb9ab182a`，下载到 `data/dictionary/ecdict.csv`，并校验 SHA256。首次安装需要互联网，之后查询不访问外部词典服务。

- [词典 CSV 下载地址](https://raw.githubusercontent.com/skywind3000/ECDICT/39cfb9672c0906b63569e0453c2e6abfb9ab182a/ecdict.csv)
- [对应版本许可证](https://raw.githubusercontent.com/skywind3000/ECDICT/39cfb9672c0906b63569e0453c2e6abfb9ab182a/LICENSE)

CSV 约 66 MB；当前环境生成的索引约 80 MB。尺寸仅供估算，实际以下载和导入结果为准。

### CSV 字段与索引

| CSV 字段 | 接口字段 | 内容 |
| --- | --- | --- |
| `word` | `word` | 英文词条 |
| `phonetic` | `ipa` | 词典原始音标文本 |
| `translation` | `meaning` | 中文释义 |
| `definition` | `definition` | 英文释义 |

API 启动时检查 CSV 的大小和修改时间。如果与索引记录不一致，就在事务中重新导入；否则直接使用已有索引。索引按规范化词条建立主键，查询不需要每次扫描 CSV。导入失败时事务回滚。

安装脚本校验下载文件的 SHA256；API 的日常启动依据大小和修改时间判断是否重建索引，并不会每次重新计算整个 CSV 的 SHA256。排查来源或文件完整性时应运行安装脚本重新校验。

`GET /api/dictionary?text=beautiful` 返回词条、音标、中英文释义、`found` 和 `installed`。多词内容先尝试查完整短语，未命中时拆分英文词语查询，相同词条去重。它不是翻译模型，不推断整句语义，也不会对所有拼写、词形或专有名词自动纠错。

如果本地词典未安装，API 仍可以启动；查询结果会报告 `installed=false`，前端仍能显示卡片保存的内容。

## 5. 音标和词义究竟从哪里来

### 卡片原有数据

卡片的 `ipa`、`meaning`、`example`、`translation` 是保存的文本字段。内置示例卡在后端种子数据中预先填写；新增/编辑单词时音标和中文释义可从本地词典自动补全，用户可修改，例句及句子译文仍由用户填写。语音模型不会自动填写这些字段。

`CardWordFields.tsx` 由个人和管理员公共卡片表单共用：英文输入停止350ms后先读 `lookups` 缓存，未命中时调用现有 `/api/dictionary`。`dictionaryCardFields` 只接受标准化英文精确匹配的词条，音标统一外围斜杠，中文取 `meaning` 字段；没有中文时不把英文 definition 填入中文。中文多行保留，超过300字截取并提示核对。不会拼接拆词结果作为短语/句子的翻译或音标。

两项分别维护手填标记和修改计数：自动值随英文变化清空并重新查询，已有/手填内容保留；主动点击“从词典获取”可替换已收录的两项，查询发起后的新修改仍胜过该次响应。修改一项不取消另一项补全。取消请求、查询版本号和组件生命周期检查防止旧词响应写回新词。保存沿用原卡片接口；中文仍必填，音标选填。句子表单保留手填译文，不查询词条补全；模板批量导入规则不变。

### 选中查词的优先顺序

1. 选中内容匹配已有卡片时，优先显示卡片保存的释义和音标。
2. 卡片缺少音标时，使用词典返回的音标补充。
3. 没有对应卡片的单词，使用本地 ECDICT 词条。
4. 选中内容匹配卡片例句时，使用该例句保存的中文翻译。
5. 没有收录的词或未保存的句子译文，明确显示未收录提示。

前端不会把词典查询结果自动写回卡片。查询结果单独缓存在 IndexedDB，避免覆盖用户整理过的卡片内容。

查词展示由 `StudyDeck.tsx` 与释义共用滑动区域，不再常驻页面侧栏。只有在卡片的 `data-lookup` 英文区域内选择文字才会打开；鼠标拖选期间不移动卡片，松开后读取选区。桌面左侧保留卡片、右侧显示查询内容，窄屏在同一卡片内切换；保持卡片高度与页面滚动位置，长结果内部滚动。记录查词前的面板及释义滚动位置，关闭后返回原处；支持 Esc、焦点恢复、重复选中同一文字。切卡与切卡片库清理旧选区与查询；切换语速不再重置面板（释义/查词保持展开，仅播放器倍率变化）。展开释义不停止当前发音（仅选区查词触发时停播，与既有口径一致）。`StudyLookup` 使用 `active` 控制查询生命期，关闭时中止请求并忽略过期响应；词典缓存和原有播放器复用，查询区采用紧凑喇叭按钮，播放时自动生成/下载录音。

`AudioControl` 的 `inline` 变体用于闪卡英文右侧的带文字播放按钮，`icon` 变体用于查词行最右侧的喇叭。两个变体共用原有播放器、下载、去重及错误处理，保留加载图标、按钮状态说明、`aria-describedby`/`aria-busy` 和失败重试提示，正常状态不另占一行。查词行按英文、音标、喇叭排列，词义紧接下一行，逐词条目同样排列；移除页面底部的词典/音色来源说明，来源细节留在本架构文档中。

### 显示音标与语音模型音素的区别

| 内容 | 来源 | 用途 |
| --- | --- | --- |
| 界面音标 | 卡片 `ipa` 或 ECDICT `phonetic` | 给学习者阅读 |
| 模型内部音素 / token | sherpa 的词汇与 eSpeak 音素流程 | 给 Kokoro 推理使用 |
| 最终声音 | Kokoro 模型与 `af_heart` 音色 | 生成可播放录音 |

这三者是分开的。当前 TTS 输入是英文原文，不是侧栏显示的音标。修改某张卡片的音标文字不会直接改变它的生成读音。

ECDICT 音标多为英式，并保留上游标法，部分词条使用旧式符号；代码字段名 `ipa` 不代表已将所有词条统一转换为现代 IPA。播放默认是 Heart 美式女声，所以音标和声音可能存在口音差异，界面会说明这一点。

句子当前显示已有译文与逐词音标，不生成整句连读标注。未来如需严格匹配美式发音，应增加经校对的美式音标来源和口音字段，而不是简单修改显示标签。

## 6. 选中查询的交互流程

```mermaid
sequenceDiagram
    participant U as 学习者
    participant P as 学习页
    participant C as 浏览器查询缓存
    participant A as Go 词典接口
    U->>P: 选中标题或例句内的英文
    P->>P: 检查选区范围，延迟约120ms合并连续变化
    P->>C: 读取已有查询结果
    C-->>P: 有缓存则先显示
    P->>A: GET /api/dictionary?text=...
    A-->>P: 词条、音标、释义、收录状态
    P->>P: 合并卡片已有内容，更新右侧
    P->>C: 保存已安装词典的查询结果
```

只识别学习卡片英文标题和例句中的选区；点击侧栏按钮不会把按钮文字当成新查询。切换卡片会清空侧栏。快速改选时取消旧请求并阻止旧结果覆盖新结果；点击喇叭时保留当前查询。

电脑本地词典可以查询所有已安装词条；浏览器完全断开 API 时，只能显示已有卡片内容和已查询缓存，尚未查询过的任意词条仍需要本机 API。

## 7. Go 本地语音如何生成

默认程序是 [cmd/tts-go/main.go](../../cmd/tts-go/main.go)。API 启动 `bin/wordy-tts` 子进程；worker 一次加载模型，后续重复使用，避免每次点击都重新加载模型。

生成流程：

1. API 接受英文与语速，长度限制为 300 字符。
2. 媒体服务按资源 ID 去重，进入串行生成队列。
3. API 请求 worker 的 `POST /synthesize`。
4. sherpa 通过词汇及 eSpeak 流程处理文本，构造模型输入。
5. ONNX Runtime 在 CPU 上执行 Kokoro；当前配置 2 个计算线程。
6. 固定选择 `af_heart`；在当前 Go 模型包中对应 speaker ID `3`。
7. worker 将浮点采样编码为单声道 PCM16 WAV 返回。
8. API 验证 WAV 并保存，浏览器可以立即下载。启用 FFmpeg 时，待转码任务与 WAV 元数据在同一事务写入。
9. 独立转码工作者生成 MP3，写入经校验的新文件，再事务更新格式、大小和 SHA-256。转码失败保留已可播放的 WAV，任务稍后重试。

服务端只以速度 `1.0` 生成正常速音频并按正常速保存（方案 A）：旧客户端的 `slow` 请求在校验后统一归一为 `normal`，返回同一正常条目，不再以引擎 `0.8` 生成独立慢速音频；批量生成同样恒正常速。慢速偏好由前端播放器以 `playbackRate=0.7` 调速实现（保音调），不产生慢速文件。存量慢速记录与文件不删除（基线统计仍可按速度区分），仅音频库列表隐藏。整句话作为文本交给引擎处理，可能由引擎按句分段；应用不会将不同说话人的单词录音拼成一句话。

worker 使用互斥锁串行调用模型，API 也有任务队列。这控制了本地 CPU / 内存竞争；当前没有 GPU 配置界面或并行批量推理。生成队列按优先级消费（用户点击的交互任务恒先于后台预热，同级 FIFO）：后台任务使用独立预算且不占用用户交互限额，已排队后台任务被点击时提升为交互任务且不重复生成；进程重启中断的任务标记为可恢复的 `interrupted` 状态而非永久失败。只读 `GET /api/media/status` 仅在已有授权时报告 ready（不创建任务、不授予访问），前端下一张预取只下载已就绪录音。SQLite 写池保持单连接（迁移/回填/外键门控全部在写池完成后才开只读池，`WORDY_SQLITE_READERS` 默认 2、上限 4、0 回退单连接；读者 `mode=ro`+`query_only`，同事务可能写的一律留写池）；转码失败按 1/5/15/60 分钟退避最多 5 次后永久失败（坏 WAV 直接永久失败，管理员可手动重置重试），FFmpeg 走文件输入/输出。

### Go 模型放在哪里、如何下载

```sh
make setup-go-tts
```

脚本：[scripts/setup-go-tts.sh](../../scripts/setup-go-tts.sh)。

- [sherpa Kokoro 模型包下载地址](https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/kokoro-multi-lang-v1_0.tar.bz2)
- 下载缓存：`data/models/kokoro-go.tar.bz2`
- 解压目录：`data/models/kokoro-multi-lang-v1_0/`
- [模型使用说明](https://k2-fsa.github.io/sherpa/onnx/tts/pretrained_models/kokoro.html)
- [sherpa Go 绑定](https://github.com/k2-fsa/sherpa-onnx-go)

| 模型包内文件 | 作用 |
| --- | --- |
| `model.onnx` | Kokoro 神经网络权重 |
| `voices.bin` | 多个音色的表示，包含 Heart |
| `tokens.txt` | 模型 token 映射 |
| `lexicon-us-en.txt` | 当前 worker 使用的美式英语发音词汇数据 |
| `espeak-ng-data/` | 音素转换所需数据 |
| `LICENSE`、其他附带文件 | 模型包的说明、许可及其他语言支持文件 |

包内可能带有其他语言词汇或规则；当前 worker 配置仅使用英语相关部分。`lexicon-us-en.txt` 用于发音，不是向用户展示中文释义的 ECDICT 词典。

Go 安装脚本下载约 333 MiB 的压缩包，校验 SHA256 后解压，并执行 `go build -o bin/wordy-tts ./cmd/tts-go`。运行库由固定版本 Go 平台依赖提供，发布时另行复制进部署包。

### Python 回退模型

Python 回退使用不同封装的模型资源，不能直接把两个方案的音色文件互相改名替换。

```sh
make setup-tts
# 先停止当前 API，再切换：
WORDY_TTS_PROVIDER=python make api
```

| 文件 | 保存路径 | 下载地址 |
| --- | --- | --- |
| Python 模型 | `data/models/kokoro-v1.0.onnx` | [kokoro-v1.0.onnx](https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.1/kokoro-v1.0.onnx) |
| Python 音色 | `data/models/voices-v1.0.bin` | [voices-v1.0.bin](https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.1/voices-v1.0.bin) |

环境安装在 `.venv-tts/`。Python worker 同样固定 `af_heart` 和 `en-us`，通过相同的 `/health`、`/synthesize` 协议提供服务。当前 API 的自动启动路径使用 `.venv-tts/bin/python`；Windows 回退启动还需适配路径。

Go 和 Python 可以通过环境配置切换，但不是自动故障切换：默认 Go 不可用时会显示失败，不会偷偷回到系统机械朗读或 Python。

### 固定下载校验值

以下值与安装脚本对应，升级来源或文件后应同时更新脚本、验证记录和资源版本。

| 资源 | SHA256 |
| --- | --- |
| Go 模型压缩包 | `60703707bc05ccd48d60e1eb723f38b07d6e474795a0b6a588d7220400e0f7a4` |
| ECDICT CSV | `d1ecbdf9ee2b920afb6f430ca6b6bb9f559588cf0dff86e04bd255f9390843cc` |
| Python ONNX 模型 | `beb0d1848dee9a49da392cc3df26958d46cfa35d321edf434f52949153f0df3a` |
| Python 音色文件 | `bca610b8308e8d99f32e6fe4197e7ec01679264efed0cac9140fe9c29f1fbf7d` |

## 8. 语音播放与缓存如何实现

相关文件：[media.ts](../../src/media.ts)、[player.ts](../../src/player.ts)、[AudioControl.tsx](../../src/AudioControl.tsx)、[media.go](../../cmd/api/media.go)。

### 从点击喇叭到播放

```mermaid
flowchart TD
    CLICK[点击喇叭] --> CACHED{浏览器已有录音?}
    CACHED -->|是| BLOB[从 CacheStorage 读取 Blob]
    CACHED -->|否| RESOLVE[POST /api/media/resolve]
    RESOLVE --> STATE{本机已有文件?}
    STATE -->|否| GENERATE[queued → generating → ready / failed]
    STATE -->|是| DOWNLOAD[获取音频 URL 并下载]
    GENERATE -->|ready| DOWNLOAD
    DOWNLOAD --> VERIFY[检查 MIME、字节数与 SHA256]
    VERIFY --> SAVE[保存到浏览器 CacheStorage]
    SAVE --> BLOB
    BLOB --> PLAYER[唯一 Player：Audio + Object URL]
```

前端对同一文本/语速的并发准备请求共享一个 Promise。生成未完成时轮询媒体状态，界面区分排队、生成、下载和失败。下载流用于计算进度；只有校验通过才标记为“已下载”。

### 三层存储

| 存储 | 内容 | 是否是实际录音 |
| --- | --- | --- |
| `data/wordy.db` 的 `media` 表 | 状态、URL、字节数、内容哈希、来源 | 否 |
| `data/audio/` | 生成的 MP3/WAV 和上传的 WAV | 是，本机副本 |
| 浏览器 `wordy-recordings-v3-<用户ID>` CacheStorage | 当前账号已下载的音频响应 | 是，浏览器离线副本 |

录音文件名为 `<资源ID>-<文件SHA256>.<wav 或 mp3>`。默认 TTS 的资源 ID 包含共享命名空间、模型/音色/处理流程版本、provider、语速和规范化文本，Go 还包含 sherpa 版本，**不包含账号或卡片库 ID**。相同配置的文本全局复用同一条任务和录音；新生成恒正常速一条（`slow` 请求归一后与正常条目同一 ID，正常速哈希不变），Go/Python 的资源分开，存量慢速记录保留但不再新增。文本只合并空白，以保留缩写、专有名词等发音差异。调整模型、音色或发音处理流程时必须更新版本标识。

`media_access` 是用户与资源的多对多授权关系。用户请求某段文本，或预生成任务处理其个人卡片时，才建立相应录音授权。查询、下载和列表均沿用授权。每 10 秒，预生成器为个人卡片与已发布公共卡片库扫描缺少的常速录音，在生成队列空闲时最多加入一项，复用已准备的资源。

`media_transcodes` 记录待转码任务和 WAV 临时版本。FFmpeg 成功后，新请求使用带新 SHA-256 的 MP3，原 WAV 下载链接在 5 分钟内仍可用，随后清理服务器 WAV。浏览器保留已验证的离线 WAV，待新版 MP3 下载并校验成功后清理本地 WAV。

上传资源使用独立命名空间，ID 按账号、文本、语速计算，不依赖 TTS 引擎。`media_overrides` 保存个人覆盖关系，解析及列表均优先返回自己的上传录音。上传不修改共享资源，不受共享任务正在生成的影响，也不影响其他用户；服务端不能通过旧版数据认领接口把已有账号的私有录音授予其他账号。

`media_shared.go` 在启动时迁移能校验其历史版本ID的TTS记录：校验WAV大小、格式与SHA256，先建立有效共享文件，再用事务迁移元数据、授权及 `media_aliases` 旧ID映射；提交后通过 `media_file_gc` 清理退休文件。中断后可重试，事务失败保留旧元数据与文件，不合并无法确认配置的历史资源。相同文本的历史音频内容若不一致，选用校验通过的共享版本，旧URL的过期 `rev` 返回409，客户端更新元数据后使用新URL。个人上传原文件保留。

文件 URL 带 `rev=<SHA256>`，用于识别音频内容更新。前端从服务器刷新有效资源后清理同一文本/语速的旧元数据；新旧SHA256及大小相同时复用已下载响应，不额外下载相同录音。只有新资源已可离线播放时才清理被替换的旧缓存响应；完全断网时仍可使用原本下载的离线副本。

“电脑已保存”不等于“浏览器已下载”。访问 `localhost:5173` 和 `localhost:8080` 时，浏览器存储属于不同 origin，离线副本分别保存，但两者通过同一个 API 访问本机数据库和音频文件。

已有浏览器录音会优先复用，因此切换 Go/Python 后不会强制重做所有旧缓存。新生成资源使用各自版本标识；音色、模型或处理流程升级时，也应更新资源版本，避免错误复用。

### 防止串音

所有喇叭共用一个 `Player`。新播放开始时停止旧 Audio，清理 Object URL；异步下载结束后检查请求序号，过时结果不会开始播放。切页、切卡、切语速或改选查询内容时停止旧播放。播放速率经 `playRecording → Player.play(..., playbackRate)` 单点落率：慢速偏好为 `0.7`、正常为 `1`（音频本体始终正常速条目）。

停止播放请求不等于中断已经进入模型的生成任务。后台任务可能继续完成并保存，之后可以复用。批量下载的“暂停”也在当前条目结束后生效。

上传录音走同一文件与播放流程，支持最大 10 MB 的 MP3 或 PCM16 WAV。上传文件保留原格式和原说话人，可能与默认 Heart 音色不同。

旧 Wiktionary / Wikimedia 接口仍在 `pronunciation.go` 中保留，但默认播放器不再依赖在线词典录音，也不会在缺失时自动使用浏览器 Speech Synthesis。

## 9. 卡片库、答题和离线数据

业务数据保存在 `data/wordy.db`。账号版的数据结构为：

| 表 | 内容 |
| --- | --- |
| `users` | 用户 ID、唯一用户名、昵称、唯一邮箱、可选手机号、家庭学习时区（默认 `Asia/Shanghai`）、密码哈希、角色、创建时间 |
| `sessions` | 会话 token 的 SHA256、用户 ID、过期时间 |
| `daily_review_plans` | 按 `(owner_id, learner_id, plan_date)` 唯一锁定的每日复习计划快照（调度算法版本、最多 8 道候选及上次作答依据） |
| `user_records` | `owner + kind + id` 复合主键及 JSON body，保存卡片库、卡片和作答 |
| `copy_requests` | 当前用户的复制请求 ID 与结果，保证重试不重复生成副本 |
| `import_requests` | 目标作用域、导入请求 ID、文件及参数摘要与结果，保证导入重试幂等 |
| `media` / `media_access` | 媒体元数据及账号访问权限 |
| `media_overrides` | 当前用户、文本及语速对应的个人上传录音 |
| `media_aliases` / `media_file_gc` | 历史资源ID兼容映射 / 提交后清理旧默认文件的持久队列 |
| `app_settings` | 系统公共样例初始化标志（`public_seeded_v1`）、SMTP 设置（`smtp_settings_v1`）等键值配置 |
| `schema_migrations` / `attempts_v2` / `card_review_states` | 版本化迁移登记（校验和不一致拒绝启动）；作答规范化表 `(owner_id,id)` 与旧 `user_records(kind='attempts')` 双写（统一入口同事务写入）。R13 第二步起读取切换到 `attempts_v2` 为主（GET attempts、调度输入、覆盖率报表经同一合并读取：仅旧表兼容行按默认档案口径并入去重、同 ID 分叉时整请求回退旧表权威）；`card_review_states` 为按 `scheduler_version` 分行的复习状态投影，与双写同事务维护（有序增量 apply、乱序全历史重放），调度评估可直接读投影、缺行/时区不符回退重放并回填；`reconcileAttemptsTx` 提供两表计数与内容摘要对账。旧表保留双写与核对，不停写不删表 |

`owner` 为当前登录用户 ID；公共库使用内部作用域 `@public`。权限由服务端会话确定，不信任客户端传入的用户 ID 或角色。旧的无账号 `collections`、`cards`、`attempts` 表继续保留，仅作历史数据留存，不经已停用的 legacy 接口认领或迁移，也不直接暴露给普通用户。

### 账号认证与角色

- 密码使用 bcrypt、成本参数 12；用户名为 3–32 位字母/数字/下划线/短横线；新密码（注册、忘记密码重置、登录后修改密码）需为 8–16 位可见字符，且同时包含字母、数字和特殊字符。注册必填唯一邮箱（用于找回密码等安全通知），手机号选填（中国大陆 11 位）。
- 公开注册（含首位用户）恒为普通用户（`role="user"`），不通过公开注册产生管理员。
- 专用平台管理员存储于独立表 `platform_admins`，通过 CLI `init-admin` 安全初始化（重复执行不修改密码，也不升级同名家庭用户）。
- 平台管理后台通过独立 `/admin` 入口登录，使用独立会话表 `admin_sessions` 与独立 Cookie（`wordy_admin_session`，Path `/api/admin`），与普通用户会话完全隔离。
- 所有家庭学习接口由 `auth.require` 保护，仅接受普通用户会话，平台会话不可读取家庭学习数据；所有 `/api/admin/*` 接口由 `auth.requireAdmin` 保护，仅接受平台管理员会话，旧首位 `admin` 及旧会话不能获取平台权限。
- 旧特权路由 `GET /api/auth/legacy` 与 `POST /api/auth/import-legacy` 已停用（返回 403）。
- 登录生成 32 字节随机会话 token；数据库只保存其 SHA256，Cookie 使用 HttpOnly、SameSite=Strict。未勾选“记住我”时签发会话级 Cookie（关闭浏览器失效，服务端 24 小时过期）；勾选“记住我”时签发 30 天持久化 Cookie。
- 忘记密码流程先校验 `purpose=password_reset` 图形验证码，再通过系统 SMTP 向已注册邮箱发送 6 位数字验证码（10 分钟有效、最多试错 5 次，对未注册邮箱返回模糊成功提示防枚举）；重置成功后撤销该账号全部旧会话。
- 已登录用户可在家长模式「设置 → 账号与服务器数据」中修改密码，校验原密码并更新后自动撤销其他设备会话。
- HTTPS 请求或 `WORDY_COOKIE_SECURE=true` 时启用 Secure Cookie；本地 HTTP 调试默认不启用。退出登录删除当前会话，其他设备的会话保留。
- 注册/登录接口按来源 IP 与接口限制为每 10 分钟 20 次；该限制在当前进程内生效，重启后重置。
- 所有个人数据、媒体、词典和公共库业务接口都需要登录。管理员接口额外验证角色；`/api/health` 和登录相关基础接口例外。
- 前端请求携带当前账号标识，服务端发现 Cookie 已切到另一个账号时拒绝旧页面继续写入。账号切换通过重新加载页面隔离异步任务。

登录和注册先由 Go 校验当前用途的图形验证码。服务端随机生成五位数字并返回 PNG，验证码与请求来源和用途绑定，有效期三分钟，正确或错误校验后都作废。验证码哈希仅存进程内，刷新后重新获取。平台管理员不通过公开注册产生，应由运维人员在本机通过 CLI `init-admin` 初始化，再安排外部访问。

管理员的邮件设置支持 SMTP TLS 和 STARTTLS。授权码通过 AES-GCM 加密后存入 SQLite，密钥保存在数据目录下的 `mail.key`（0600）。读取配置时只返回授权码是否已保存。发送与验证接口仅限管理员，绑定管理员账号、收件邮箱及发送返回的挑战 ID。邮箱验证码是六位数字，十分钟有效，最多五次错误尝试，成功后作废。同账号同收件邮箱每分钟最多发送一次，每个管理员十分钟最多发送五次。服务端只通过 SMTP 邮件投递验证码。注册接口当前只使用图形验证码。

生成音频格式在管理员后台「系统设置」页配置（`GET/POST /api/admin/settings/audio`，存 `app_settings.audio_format`）：是否把新生成共享音频由 WAV 转码为 MP3 即时生效、只影响新生成音频。优先级为管理员设置 > 环境变量缺省 > 无 ffmpeg 编码器回退 WAV；启动恒探测编码器（`WORDY_FFMPEG_BINARY`），`/api/engine` 的 `mp3Enabled` 上报有效生效状态。

### 公共原版与个人副本

系统初始化“系统入门英语”公共卡片库；管理员可以创建、编辑、发布、下架、归档和删除公共卡片库及卡片。草稿、已归档和已删除的公共卡片库不会供普通用户预览或复制。

复制在事务中为卡片库及所有有效卡片分配新 ID，保留来源卡片库 ID，**不复制答题记录**。个人副本独立保存，原版后续修改、下架或删除不改变副本；个人编辑也不影响原版。客户端为复制请求提供 `requestId`，同一用户重试该请求会得到原复制结果。

卡片与卡片库删除使用 tombstone 标记，便于其他设备同步和恢复。陈旧编辑不会自动恢复已删除的数据，显式恢复需要 `restore` 操作标识。删除卡片库时服务端把其卡片移到未分组；删除卡片保留已有作答历史。

### 模板导入

`TemplateImport.tsx` 复用于个人卡片库和管理员公共库管理，以原生 `<dialog>` 提供遮罩、焦点约束、Esc/点击遮罩关闭以及内部滚动。普通公共卡片库页面移除重复导入入口。`cmd/api/import.go` 读取 UTF-8 CSV 和 Excel（.xlsx）、验证字段、解析卡片库归属、检测重复。Excel 优先读取“卡片”工作表，读取解压上限为 16 MB，不执行公式；最大上传 2 MB、5,000 行卡片。模板内的“填写说明”工作表不导入。

预览不写数据库；服务端返回逐行处理结果、错误行、汇总和计划哈希。确认时在 SQLite 事务中重算计划并检查哈希，避免导入过期预览。按目标作用域和请求 ID 记录文件/参数摘要及成功结果；相同请求重试返回原结果，不再创建卡片。整批写入失败时回滚卡片库、卡片及导入记录。

归属只从当前会话对应的个人作用域或管理员可用的 `@public` 作用域解析，客户端不能指定其他账号。默认按名称匹配有效卡片库，有歧义时拒绝；可选择具体已有卡片库覆盖模板分组列。新建公共卡片库默认草稿，已有卡片库发布状态保留。按卡片库、类型和标准化英文检测重复，不再把中文作为键。默认 `duplicatePolicy=keep` 保留旧卡片，预览返回旧内容和跳过原因；显式 `overwrite` 更新唯一匹配的卡片内容，保留 ID、表情及所有作答事实。文件内重复采用第一条有效记录；存在多个旧匹配时拒绝覆盖，要求先整理。策略参与预览哈希，切换策略必须重新预览。

导入前同步个人待提交数据；提交后重新拉取服务器副本，即使存在更早发起的后台同步，也会再开始一轮新同步。录音沿用现有媒体流程，由用户在语音库批量生成，不在导入事务内执行语音生成。

### 卡片库分享与展示

`cmd/api/collection_export.go` 为模板和导出共用同一表格写入器，`src/collectionFiles.ts` 在同步个人修改后下载 Blob。`GET /api/collections/{id}/export?format=xlsx|csv` 限当前账号；公共原版由管理员使用 `/api/admin/public/collections/{id}/export`。事务读取一致快照，只导出未删除卡片的八列模板字段，不导出身份、ID、作答或媒体权限。Excel 使用字符串单元格；CSV 使用 UTF-8 BOM、CRLF 和公式前缀转义，导入时还原。超过 5,000 张、2 MB 或空卡片库返回明确错误，保证正常导出文件可直接重新导入。

`StudyDeck.tsx` 与 `study-deck.css` 管理学习闪卡及释义动画，按组件宽度切换桌面分栏与窄屏覆盖，视口约束高度（顶部轮播收为紧凑顶栏后放宽下限）、内部滚动；切卡重置滚动并停止旧音频。顶栏由 App 传入的共用 `UnitScopePicker`（当前范围+计数）、自动播放开关（`features/study/autoplayPreference.ts` 按账号+档案持久化，默认关闭；打开后挂载/切卡经 `playRecording` 唯一落率点自动朗读当前卡，切速不重播，与学生会话 `StudyFocusDeck` 共用同一偏好与触发口径）、显示中文开关与计数胶囊组成；卡面左右对称的上一张/下一张按钮（绝对定位浮钮于卡片两侧），键盘 `←`/`→` 切卡、空格展开/收起释义（焦点在按钮上让位原生点击）、R/E 重听，快捷键提示弱化为页脚文案（粗指针隐藏）。卡面右上「直接随堂小测」沿用既有去练习动线；底部「不太熟（稍后再看）/认识了，下一张」仅维护组件内 `laterIds` 导航标记（组件按 selected 挂载、切换单元重置），不写 attempts、不影响调度。卡面将英文、可选音标和图标式音频控件放在同一行，翻译开关选择存入浏览器本地设置，打开后在下一行显示卡片中文释义。句子卡优先使用自身中文字段，缺少时可回退到同一句的译文。展开详细释义由用户手动控制播放。`LibraryCarousel.tsx` 按实际容器宽度显示四/二/一项，并保持选中项可见，只挂载可见项及相邻项内容，避免大量音频订阅。`CollectionManager` 管理卡片库选择与菜单，`CardLibrary` 复用同一闪卡展示，公共预览通过 `readOnly` 禁用编辑入口。`PublicLibrary` 切换选择时中止旧预览请求，同时校验请求是否仍有效，防止慢响应覆盖新选择。

- 卡片通过 `collectionId` 属于卡片库；旧卡片没有归属时进入“未分组”。
- 学习和练习通过共用 `UnitScopePicker`（`unitScopePickerModel.ts` 纯模型）选择范围：触发钮显示「册 + 单元」名（册代码优先、缺失用册名；未归类仅卡片库名），弹框按教材→册次→单元分组（目录本地优先组装、失败回退服务器、目录不可用降级为卡片库平铺），顶部保留全部卡片库/未分组快捷项，归档/已删不列，每个可选卡片库恰出现一次。选择仍只经既有 `onSelect(collectionId|"all"|"unassigned")` 上报，App 的 selected 状态与按账号 localStorage 记忆不变；家长自由闪卡与练习页共用之，学生学习启动面单独在 App 层渲染同一选择条（专注会话中隐藏）。学习页原「卡片学习 / 按教材目录选单元」视图切换已移除（`studyView` 状态与 compact 嵌入目录分支退役，选单元只经本选择器，教材维护在独立「教材目录」页）；闪卡上一张/下一张为绝对定位浮钮、卡片整列满宽与顶栏胶囊左对齐。切换范围会重新建立当前练习。正常同步完成时清空常驻状态文案，离线/待同步提示仍保留。练习页为「落地页（范围条+范围分段+快速练词/跟打热身/自由组卷三场景）→详情（原开始面板，不再显示选单元）→专注答题（退出/模式/进度条/题号/击键音效循环按钮，隐藏落地页头）」两段式，场景与答题状态只改变渲染层级，不改变各题型原有队列/判分/保存逻辑；落地页题型卡与范围胶囊计数只读复用 `studyQueueWithProgress`（不改变排序）。智能混练（`mixedModeForIndex`，听写→中译英→英译中轮换、每轮 5 题）以听写队列为基线、逐题模式如实写入作答记录，不适用模式回退听写。跟打热身徽标「热身模式·不计入错题记录」与既有「完成情况仅本轮显示」一致（跟打不写 attempts）。自由组卷新增三张预设模板卡，只填充既有 `PaperBuilder` 配置并走原预览→保存流程。教材管理页改为教材 Tab 条（页头标题面板移除，强制刷新收为页签行图标钮）、教材头主操作仅同步公共更新/添加册次（编辑/删除教材收口至「···」菜单）、册头「管理单元 + ···菜单（编辑册次信息/删除册次）」并在标题行内嵌紧凑进度（短条 + 已练%/已巩固%）、展开单元响应式网格（去学习/卡片/布置快捷入口，单元卡进度为条下已练/已巩固计数行）、管理单元右侧抽屉（并入原归入入口，保存沿用同一 replace 提交接口，跨册移动即改写 `courseSectionId`）；覆盖条数值口径不变（已练=coverage、已巩固=mastery）。
- 个人卡片库可保存最多 8 个标签。标签筛选保留于卡片库（`CollectionScopePicker`/`CollectionManager`），按账号记忆；筛选只缩小可选列表，当前选择和练习进度继续保留。标签随卡片库同步并进入 JSON 备份，批量添加在同一个 IndexedDB 事务内更新本地副本和待同步队列。 平台管理员在公共卡片库页管理公共原版标签，批量添加在同一 SQLite 事务内保存。公共预览、教材目录及复制到家庭账号的卡片库均省略原版标签。
- 语音库独立选择个人卡片库或已发布的公共卡片库。公共下拉列表复用公共卡片库接口，选中后再加载对应卡片，可直接播放和下载录音。个人卡片库保留上传音频入口。两类卡片库都沿用按文本和语速复用的默认录音。
- 归档卡片库的界面操作会将卡片移至未分组，保留答题记录；恢复卡片库不会自动移回原卡片。
- 作答记录保存题型、答案、提示/揭晓、播放次数、耗时、时间与判分结果；服务器重新判分，相同记录 ID 重试幂等。判分分 V1（历史语义）与 V2（复合词性清理、括号不删、缩写仅翻译题展开、问号保留）双版本：新作答默认 V2 并落盘规则版本，试卷在组卷时冻结版本（旧卷缺字段按 V1），历史结果不重判，未知版本拒绝；双端共用 `testdata/grading-v2.json` fixtures。统计口径 metricVersion=2：客观正确率分母排除打字跟打与「与参考不同」，无可判定题时准确率为空，`legacy*` 字段保留旧口径并存一版。判分与指标的纯逻辑已抽至 `internal/learning`（快照类型入参、仅依赖标准库），`cmd/api` 保留同名包装入口委托，行为不变。
- 题型包括中译英、听写、填空、句子排序、单词排序。单词排序按字母位置处理重复字母。
- 记忆曲线与今日复习统一由后端调度引擎计算，服务于今日复习、组卷 `due` 筛选、自由练习队列与家长巩固进度四个入口（客户端离线时自由练习与巩固列表平滑降级到本地 `src/study.ts`）。自主练习队列排序由纯函数 `studyQueue`/`studyQueueWithProgress`（`src/study.ts`，可选种子参数、缺省以本地日期为种子，同日稳定跨日变化）统一给出：`due` 已到期旧卡按 overdueDays 降序→lastAttemptAt 最久→稳定种子哈希（`stableQueueKey`）破平，未学新卡与 `all` 按教材序（显式正数 sortOrder 升序在前、未指定在后，同序种子破平），`mistakes` 按 lastAttemptAt 最久（缺失/不可解析视为最久）→种子破平；不再以英文词序兜底，卡片库等展示路径的 `sortCardsByEnglish` 语义不变。纯逻辑（V1/V2 状态转移、finalize、replay、排序与影子差异函数）已抽至 `internal/learning`（`CardState` 等快照类型、仅依赖标准库；原未导出 `qualified` 字段更名为导出 `QualifiedAt` 并以 `json:"-"` 排除），`cmd/api` 保留 `ReviewScheduler` 接口、`schedulerFor/schedulerFromEnv` 与同名包装，投影/路由/组卷调用点不变；影子的 env/slog/panic 包装仍在 `cmd/api`。当前默认实现为 `ladder_v1`；`ladder_v2`（自然日长期到期+10 分钟短时重试双时间轴、错误软回退、different 只待核对）已实现并由环境开关 `WORDY_REVIEW_SCHEDULER=ladder_v2` 显式开启，默认关闭，当日已生成计划按其持久化版本评估；`ladder_v2_shadow` 为双算影子模式（对外仍 V1，每次评估同步计算 V2 并输出聚合差异计数日志），供默认切换前评估；聚合日志在既有字段（口径不变）外新增方向/幅度分桶：`stage_up_pairs`/`stage_down_pairs`（V2 相对 V1 升/降阶的共有 pair 数）、`due_earlier_pairs`/`due_later_pairs`（V2 到期提前/延后）、`due_date_unparseable_pairs`（共有 pair 的 DueDate 字符串不同但任一边不合 `2006-01-02`，不计方向/幅度）、`due_max_abs_days_diff`（可解析 DueDate 差异的最大绝对天数差，无则 0）、`needs_retry_only_shadow_pairs`/`needs_retry_only_base_pairs`（待重试单边方向）、`pair_set_only_base_pairs`/`pair_set_only_shadow_pairs` 与其子集 `pair_set_only_base_typing_pairs`（仅 V1 存在且题型 typing——V2 不产生 typing 状态的结构性差异）；全部仅聚合计数，仍不记录卡片 ID/答案/姓名：
  - **阶梯规则与双时间语义**：独立答对按 1/3/7/14 天推进巩固阶段，保留 20 小时阶段推进门槛；失误或提示后 10 分钟开放短时再练。隔天复习按家庭学习时区（`users.timezone`）的“学习日”计算 `dueDate` 与 `isDueToday`，10 分钟短时纠错按实际时间戳开放，不污染当日已承诺进度。
  - **每日计划快照**：首次访问 `GET /api/review/today` 时仅以当天 00:00 前的历史作答为基准生成并幂等持久化 `daily_review_plans`（最多 8 题、剥离未学新卡、同词当天只选 1 种题型、预留 2 个名额消化较早逾期旧题防饿死、相近题型聚拢相邻），确保家长早看与孩子晚做拿到同一份安排；当天在家庭作业、今日复习或自由练习中命中的同 `(cardId, mode)` 自动计入完成且不倒退；按当天首次有效作答精准区分「稳固保持」「攻克进步」「仍需巩固（含稍后重试答对）」，10 分钟纠错单独提供可选轻入口。
  - **学生与家长闭环**：学生「任务」页顶部提供 `DailyReviewCard` 一键跨卡片库/跨题型连刷与统一结算；家长「学习记录」页展示「今日复习进展」并升级「卡片巩固进度」以过滤不适用题型、正交展示掌握度与到期时机（支持全部 / 全部已到期 / 今日安排筛选与点击一键陪练）。学习记录页四处一键下发（仍需陪练、建议陪练、今日安排、全部已到期）复用 assignments 的手动选题（`selection:"manual"` + `cardIds` + 题型 `counts`），集合与页面展示同源、经 `requestId` 跟踪器幂等下发，单批上限 50 题超出拆批，全部已到期经确认弹窗后才下发；每日学习数量（今日复习题数上限、新词个数）按学习档案存独立表 `learner_daily_settings`，今日计划生成在 `loadReviewDay` 事务内读取上限（未配置默认复习 8 题、新词 5 个），已有当日计划不回溯改写。卡片收藏按学习档案存独立表 `learner_card_favorites`（列表跳过已删卡、toggle 返回权威状态），学习页闪卡、练习/任务共用 `PracticeQuestion` 题卡与卡片库卡四处共用星形按钮组（App 级 `useCardFavorites` 持有、切换档案重拉防串值），服务端题目通过 `practicePrompt.cardId` 附加字段下发当前卡 ID（旧客户端忽略），学生会话可切换自己档案收藏（白名单 + handler 归属校验），学习页「只看收藏」与卡片库收藏筛选为客户端过滤。当前尚未接入 FSRS，后续替换算法仅需实现新的 `ReviewScheduler`。

浏览器账号数据库名为 `wordy-user-<用户ID>`，当前版本为 `6`（v4 新增 `studySessions`/`studySessionEvents`；v5 新增 `syncMeta` 存增量同步游标与本地记录版本；v6 新增 `courses`/`courseSections` 课程本地仓库，升级仅补建缺失仓库、不触碰既存数据）。对象仓库包括 `cards`、`collections`、`attempts`、对应的 `pending*` 队列、`media` 元数据及 `lookups` 查询缓存。学生学习使用有限会话（冻结卡片 ID 队列、浏览不写 attempts、按 scope 恢复）与文档流 `StudyFocusDeck`；家长学习页保留无限翻卡的 `StudyDeck`。学生「任务」页顶部由 `StudentToday` 按今日决策纯函数给出主行动摘要，加载失败不显示为零。前端外壳已拆为 `StudentShell`（今日/教材/练习/我的四入口，专注会话隐藏导航，考试锁定时编程守卫仅今日可达）与 `ParentShell`（侧栏/顶栏骨架，家长路径不变）；三端外壳（家长侧栏+顶栏、学生页眉+底部导航、管理员侧栏+页眉）现统一为浮起的圆角矩形卡片（四周留白、边框+轻阴影，颜色用主题令牌；窄屏/移动端对应形态同步：家长 ≤960px 顶栏两行化时档案切换钮按内容收缩、≤700px 汉堡钮与展开面板为浮卡，学生宽屏窄轨与管理员 ≤800px 顶置侧栏同理）；家长侧栏底部「今日完成」鼓励卡已移除（`todayCount` 仍供学生今日页计数）；家长菜单「教材目录」显示名改为「教材」并移至卡片库上方（页面键与路由 `/catalog` 不变，`ParentShell` 导航支持第三元显示名）；学生教材为只读视图（不调用管理接口），`LibraryCarousel` 已改原生横向滚动（全部项渲染、容器内 scrollTo 定位、屏外项可键盘聚焦）。保存先写当前账号的本地副本，再依次同步卡片库、卡片、作答；同步响应确认时会检查待同步记录，避免擦除较新的本地修改。服务端保存作答事实，前端据此重算复习进度；清空浏览器副本后仍可从服务器恢复已同步记录。教材目录（家长 `CourseCatalogPage` 与学生只读 `StudentCatalog`）自小尾巴三起本地优先：纯函数 `courseCatalogLocal.buildCourseCatalogFromLocal` 按服务端 `GET /api/course-catalog` 口径（只滤 `deleted` 不滤 `archived`、教材/册次按 `sortOrder→name→id`、卡片库按 `sortOrder→unitCode→name→id`、孤儿册次丢弃、无效挂接进未归类桶）由 IDB `courses`/`courseSections`/`collections` 三仓组装，本地无完整教材结构（有效教材行与册次行须俱在，仅有教材行而无册次行视为部分数据——实测曾出现本地只有教材行、整本教材不可见）或读取失败时回退服务器读，服务器失败且本地有部分行时展示本地未归类部分；覆盖率仍走服务器并在失败时降级缺席。家长写路径请求与 payload 不变，写后经统一 `refreshAfterWrite` 先强制回源读一次目录（防读到尚未经增量同步合成的陈旧本地树）再由 App `synchronize(true)` 落盘，显式「刷新目录」按钮同样回源；学生端无写路径。

`App.synchronize` 在初次挂载、提交练习后、个人卡片/卡片库变更后、浏览器 `online` 事件、30秒定时器和全局“同步记录”按钮中调用。`repository.sync` 合并并发同步任务，按 pendingCollections → pendingCards → pendingAttempts 上传。单条校验错误会保留在本地并列出原因，其余条目继续。SQLite 触发器记录账号数据版本，自动同步在版本不变时跳过三个列表，手动同步会重新拉取。浏览器用 IndexedDB 事务同步写入队列与本地副本，并在合并远端时检查当前待同步项。自动同步未赶上本轮上传阶段的新记录保留在待同步队列，后续同步继续。手动入口调用 `synchronize(true)` → `sync(true)`：如有旧任务，等待其成功或失败后执行新一轮，保证包含点击前已保存的待同步数据；覆盖当前账号的全部卡片库、卡片和作答，不按页面选择范围过滤。失败不清理待同步数据，重新打开页面也会补传；页面关闭后不再执行定时器。浏览器后台标签页可能推迟定时器。翻闪卡、选词和播放本身不产生作答事实。同步全程携带代际 scope（账号+档案+家长/学生模式+epoch）：切换档案或模式时旧 epoch 失效，迟到的响应不得写入新档案的 IndexedDB 或队列，旧账号 401 不触发新账号的会话过期；多标签页经 `tabSync.ts` 的 BroadcastChannel 同步身份三元组（账号+档案+模式，不含各页不同步的 epoch）：`db.ts` 的 `configureSession`/`configureAccount` 在三元组实际变化时广播（首次冷启动确立只记基线不广播，无 BroadcastChannel 时静默降级），接收页三元组不一致时以既有 notice 提示并以当前 URL 整页重载，不改变单标签行为与代际守卫语义；学生模式只上传本档案作答且单条 403 不阻断后续条目，丢弃同步失败仅家长模式可执行（v1 回退路径的丢弃走 v1 `acknowledge` 不推进本地版本表、无版本表可依，不做冲突处置，其失败项不带服务端版本信息）。R02 遗留空归属 pending：`repository.sync` 入口在家长模式（且当前作用域有档案）下检测 pendingAttempts 中的空 `learnerId` 条目，存在时整轮暂停并抛 `LegacyPendingConfirmationRequired`（不推送、不拉取、不 ack、条目留队），由 App 层弹窗让家长指定档案回填（pending 与本地副本同事务改写后走正常推送/CAS/ack）或丢弃（仅出同步队列、本机副本保留）；同一会话同一批条目只提示一次（手动同步可重开），学生模式维持现行过滤排除并提示「有 N 条历史记录待家长确认」，入站 `mergeRemote`/v2 增量对空归属服务端历史记录的合入语义不变。增量同步 v2 已启用：每轮先取 `GET /api/sync/v2/meta` 水位游标（不可用时整程回退 v1 全量），pending 以确定性 mutationId 经 `POST /api/sync/v2/mutations` 推送（卡片/卡片库 CAS、作答追加幂等，冲突保留本地草稿并列入失败清单；失败项仅 conflict 状态携带回执的 `serverVersion`/`serverRecord`，家长可在失败列表选择「用我的版本覆盖」——单事务把本地版本表重定基到服务端版本、pending 与本地目标不动，随后以新 baseVersion 经同确定性 mutationId 重推（服务端冲突回执不落盘，故重新求值）——或「恢复服务器版本」——同事务删 pending、本地目标置为服务端记录并把版本表推进到服务端版本（无记录体时回退按既有路径拉取服务端列表，版本表同样推进；停留期间的二次编辑受 acknowledgeV2 保护不删不覆盖，仅推进版本）），再循环 `GET /api/sync/v2/changes` 拉取变更并在同一 IDB 事务内更新数据、版本表与游标；服务端迁移 0006 的 `record_versions`/`sync_changes`/`sync_receipts` 与业务写入同事务产生，旧写路径同样发变更；小尾巴二起 kind 集合扩大到 `courses`/`course_sections`（与 `user_records` 字面量一致，家长与学生会话在 changes 中均可见，mutations 写路径仍限家长模式、归属只认会话），旧写路径（目录编辑/重排/软删级联、公共目录复制、恢复、导入）同事务发变更，`body.deleted=true` 为 delete，无 body 的 op=delete 为硬删行并产生 tombstone。服务端启动按 `WORDY_SYNC_RETENTION_DAYS`（默认 90、0 禁用，非法回退默认）在迁移/回填/FK 门控后、读池打开前小批清理过期 `sync_changes`/`sync_receipts`（迁移 0007 补 `created_at` 索引），`record_versions` 不删；changes 游标落在保留下界之外返回 410 `RESET_REQUIRED`（与 scope 不匹配同一形态），`since=0` 仍可拉保留区间。首次切换先以 v1 全量快照对齐到 meta 水位再续拉增量。练习会话（自主练习、组卷、作业作答与今日复习连刷）经回调提升至 App 驱动学生专注隐藏导航（不卸载子树）；任务创建、组卷创建、模板导入确认、公共卡片库复制与错题重练在同一次意图内失败重试（包括响应丢失后重新预览/返回再试）复用同一 requestId（载荷字段变更后重新生成，成功后重置；策略见 `src/submitRequestId.ts` 与 `src/assignmentCreateRequest.ts`）；到期队列排除 `retryAt` 尚未到时点的短时重试并按服务端家庭时区计算今日计数。

App 顶部只保留一处面包屑页面名称，移除内容区重复标题和英文标语。全局同步按钮位于语速开关左侧，跨页面保留手动同步忙碌状态并禁用重复点击，完成反馈3秒后恢复；窄屏用44px图标按钮和可访问名称。离线及待同步总数用内容区状态提示显示，正常同步无常驻用户名文案。公共库管理、复制/模板导入、备份恢复和音频上传仍由对应操作直接提交服务器，不存在独立于个人队列的另一种手动同步；未提交表单不触发保存。

`SpeedSwitch` 是分段胶囊开关：白色圆角胶囊容器内两段按钮（正常语速 / 慢速 0.8x，含 Gauge 图标），以 `aria-pressed` 表达选中、支持点击与左右方向键（←正常 / →慢速），所有页面共用，配色走主题变量。切换只改变播放偏好（播放器 0.8 调速），录音资源恒命中正常条目，不再选取独立慢速录音；切换仍停止旧播放并关闭查词。当前语速选择是页面会话状态，不写入学习进度记录。

旧的 `wordy-v2` 数据库和旧音频缓存保留。旧版服务器数据的在线认领/导入接口已停用：`GET /api/auth/legacy` 与 `POST /api/auth/import-legacy` 恒返回 403（任何会话，包括平台管理员），注册时也不会自动把旧数据分配给新用户，原始资料不删除。用户自行导出的账号备份可通过现行备份恢复接口（`GET /api/backup`、`POST /api/restore`）导入，与已停用的 legacy 特权接口无关。

身份确认与首次登录需要 API 可用；已登录页面断网时可以使用本账号离线副本并继续排队保存。会话过期会返回登录页，尚未同步的数据留在原账号的浏览器数据库，下次登录该账号再同步。

生产 Service Worker 缓存页面资源；音频由媒体模块显式缓存；查词数据由 IndexedDB 保存。Service Worker 不缓存 `/api` JSON，也不会用 HTML 伪装成 API 错误响应。开发模式不注册页面 Service Worker。

## 10. 安装、配置与发布

### 开发安装

```sh
npm install
make setup-go-tts
make setup-dictionary

# 两个终端分别运行：
make api
make web
```

### 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `WORDY_DATA_DIR` | `data` | 业务库、音频、词典和模型的根目录 |
| `WORDY_TTS_PROVIDER` | `go` | `go` 或 `python`，控制启动方式和生成资源版本 |
| `WORDY_TTS_BINARY` | `bin/wordy-tts` | 默认 Go worker 路径 |
| `WORDY_TTS_URL` | 按 provider 选择 8861 / 8860 | 非空时连接外部兼容 worker，不再自动启动子进程 |
| `WORDY_AUDIO_FORMAT` | `mp3` | 管理员未在后台显式配置时的生成音频缺省格式（`wav` 缺省不转）；管理员设置（`app_settings.audio_format`）优先且即时生效，只影响新生成的共享音频；无 ffmpeg 编码器时恒回退 WAV |
| `WORDY_FFMPEG_BINARY` | `ffmpeg` | 指定带 `libmp3lame` 的 [FFmpeg](https://ffmpeg.org/ffmpeg-codecs.html#libmp3lame)，不可用时继续提供 WAV |
| `WORDY_AUDIO_PREPARE_INTERVAL` | `10s` | 空闲时预生成常速录音的扫描间隔；`0` 关闭 |
| `WORDY_TTS_TEST_URL` | `http://127.0.0.1:8861` | Go 语音集成检查脚本的目标地址 |
| `WORDY_LISTEN_ADDR` | `127.0.0.1:8080` | API 监听地址；测试可使用独立端口 |
| `WORDY_SESSION_COOKIE` | `wordy_session` | 会话 Cookie 名称；同一主机运行多个实例时可分别设置 |
| `WORDY_COOKIE_SECURE` | 未启用 | 设为 `true` 时要求会话 Cookie 通过 HTTPS 发送 |
| `WORDY_ALLOWED_ORIGINS` | 仅允许内置本地来源及同端口回环来源 | 逗号分隔的额外精确 Origin，同时允许对应 Host；供同域反向代理等部署配置 |

前端与 API 建议同域部署；外部访问使用 HTTPS，并设置 Secure Cookie。仅改变监听地址不会自动配置 TLS、域名或反向代理。

改变 `WORDY_DATA_DIR` 不会自动复制模型或词典，需将资源放到新目录对应位置。安装脚本仍默认写入项目 `data/`。使用外部 worker 时，`WORDY_TTS_PROVIDER` 应与服务实现保持一致。

worker 可独立启动以方便排查：

```sh
bin/wordy-tts --models data/models/kokoro-multi-lang-v1_0 --addr 127.0.0.1:8861
```

### 客户发布包

```sh
make package
```

发布脚本为当前构建机器生成 `release/wordy-<系统>-<架构>/` 及同名 `.tar.gz`，包含：

- `wordy` API 可执行文件、`dist/` 前端与 `start.sh`。
- `bin/wordy-tts` 及 `bin/lib/` 原生运行库。
- Kokoro 模型、音色和音素资源。
- ECDICT CSV、许可证和来源说明；词典 SQLite 索引首次启动自动生成。

默认不打包 Python 环境/脚本、用户的 `wordy.db` 或个人录音。客户解压后运行 `./start.sh`，打开 `http://localhost:8080`，不需要 Python、Go、Node 或首次联网下载模型。

脚本支持 macOS/Linux 本机构建，当前实际验证平台是 macOS Intel。不能把 Intel 部署包直接视作 Apple Silicon、Windows 或 Linux 通用包；目标平台还需分别构建并验证动态库和模型加载。

保留 Python 源码不代表客户包自带 Python 回退环境。客户要使用 Python 回退，仍需另外准备原环境与对应模型。

## 11. 常用接口与排查

组卷使用独立的题卷、作答会话和逐题提交记录。题卷保存出题人及固定题目快照，作答会话保存作答人、进度和错题重练来源。当前由登录用户给自己创建练习，会话查询和提交只按作答人授权。以后可以在两者之间加入家长布置和孩子接收的权限校验。普通练习和组卷使用同一个题目组件，组卷正式题使用服务端现有判分函数，在同一个事务内保存逐题作答和学习记录。跟打只保存该任务的完成情况。服务器 SQLite 备份覆盖这些表。前端练习组件使用行内反馈（非弹窗）并在输入法组合期间拒绝 Enter 提交；题目提示携带 `answerKind`（word/sentence，前端据此选择单行或多行输入，旧服务端缺字段时按单行），短英文单词答案可显示非颜色拼写差异。自主练习队列默认上限 10 题，小结按 R10 口径统计（different/typing 不入独立正确率分母）。

| 接口 | 用途 |
| --- | --- |
| `GET /api/health` | API 存活检查 |
| `GET /api/auth/status` | 注册状态（只返回 `registrationOpen`，不再暴露 `needsAdmin` 字段） |
| `GET /api/auth/captcha?purpose=login\|register\|password_reset` | 获取 `id` 和 PNG data URL |
| `POST /api/auth/register`、`POST /api/auth/login` | 提交账号字段（注册含必填 `email`、选填 `phone`；登录含 `rememberMe`）及图形验证码 |
| `POST /api/auth/password/reset/send`、`POST /api/auth/password/reset` | 忘记密码发送邮件验证码 / 校验验证码并重置密码 |
| `POST /api/account/password` | 已登录用户（家长模式）校验原密码并修改登录密码 |
| `POST /api/account/profile` | 已登录用户（家长模式）绑定或修改邮箱（必填）与手机号（选填） |
| `GET/POST /api/admin/mail/settings` | 读取或保存 SMTP 配置，需管理员 |
| `POST /api/admin/mail/code/send` | 提交 `email`，返回 `challengeId` 和有效秒数（并通过 `X-Wordy-Mail-Record-Id` 关联本次发送记录），需管理员 |
| `POST /api/admin/mail/code/verify` | 提交 `email`、`challengeId`、`code`，需管理员 |
| `GET /api/admin/mail/records`、`GET /api/admin/mail/records/{id}` | 管理员只读查询邮件发送记录列表（默认最近 7 天、支持类型/状态/精确邮箱或账号筛选与分页）及单条详情；收件邮箱脱敏且不记录验证码、正文、凭证与原始服务商响应 |
| `GET /api/auth/me`、`POST /api/auth/logout` | 当前账号 / 退出当前会话 |
| `GET /api/public/collections`、`GET /api/public/collections/{id}` | 已发布公共卡片库列表 / 预览 |
| `POST /api/public/collections/{id}/copy` | 复制为当前用户的独立卡片库 |
| `GET/POST /api/admin/public/collections`、`GET/POST /api/admin/public/cards` | 管理员维护公共原版 |
| `GET /api/import/template?format=csv` | 下载 CSV 模板；不传 format 时下载 Excel 模板 |
| `POST /api/import/preview`、`POST /api/import/commit` | 校验并预览 / 确认批量导入；公共目标需管理员角色 |
| `GET /api/collections/{id}/export?format=xlsx` | 导出当前账号卡片库；format 也支持 csv |
| `GET /api/admin/public/collections/{id}/export?format=csv` | 管理员导出公共原版卡片库 |
| `GET /api/auth/legacy`、`POST /api/auth/import-legacy` | 已停用，恒返回 403 |
| `GET /api/engine` | 当前语音 provider、模型及就绪状态 |
| `GET /api/dictionary?text=apple` | 本地词典查询 |
| `GET/POST /api/cards` | 卡片读取、创建与保存 |
| `GET/POST /api/collections` | 卡片库读取与保存 |
| `GET/POST /api/attempts` | 作答记录读取与提交 |
| `GET /api/review/today?learnerId=...` | 获取或幂等生成当前学习日最多 8 题复习快照、完成进度、精准结算摘要与独立 10 分钟短时纠错列表（学生仅限本人） |
| `GET /api/review/progress?learnerId=...&collectionId=...` | 获取后端统一计算的卡片×适用题型巩固进度（含正交掌握度、到期日、`isDueToday`、`inTodayPlan` 标记与统计，学生仅限本人） |
| `GET /api/media` | 已登记的媒体资源 |
| `POST /api/media/resolve` | 查找或创建音频任务 |
| `GET /api/media/{id}` | 查询生成状态 |
| `GET /api/media/{id}/file?rev=...` | 下载指定版本 WAV 或 MP3 |
| `POST /api/media/upload?text=...&speed=normal` | 上传 MP3 或 PCM16 WAV 文件字节 |
| `GET /api/backup`、`POST /api/restore` | JSON 导出与合并恢复 |

检查示例：

```sh
curl http://127.0.0.1:8080/api/health
curl http://127.0.0.1:8080/api/auth/status

# 先获取下方图形验证码，将 id 与图片上的数字填入登录请求。
curl "http://127.0.0.1:8080/api/auth/captcha?purpose=login"
# curl 与浏览器不共用 Cookie。
curl -c /tmp/wordy.cookies http://127.0.0.1:8080/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"your_name","password":"your_password","captchaId":"challenge_id","captchaCode":"digits_from_image"}'
curl -b /tmp/wordy.cookies http://127.0.0.1:8080/api/engine
curl -b /tmp/wordy.cookies 'http://127.0.0.1:8080/api/dictionary?text=beautiful'

curl -b /tmp/wordy.cookies -X POST http://127.0.0.1:8080/api/media/resolve \
  -H 'Content-Type: application/json' \
  -d '{"text":"I eat an apple every day.","speed":"normal","retry":true}'
```

| 现象 | 检查位置与处理 |
| --- | --- |
| 首次启动 API 较慢 | 可能在导入词典；模型也需几秒加载，查看终端日志与 `/api/engine` |
| 语音引擎未就绪 | 检查 `bin/wordy-tts`、模型目录、动态库；运行 `make setup-go-tts` 后重启 |
| 默认 Go 生成失败 | 可在保留开发环境中停止 API，再用 `WORDY_TTS_PROVIDER=python make api` 对照 |
| 词典未安装 | 运行 `make setup-dictionary` 后重启 API |
| 某词有读音但没有音标 | TTS 可通过音素处理发音；这不保证词典收录了该词的音标 |
| 音标与听感有口音差异 | 检查卡片音标与 ECDICT 来源；默认音频为美式，词典音标多为英式 |
| 本机有录音但页面仍要下载 | 浏览器可能未缓存，或换了端口/origin；下载后才有该 origin 的离线副本 |
| 清理站点数据后记录/音频不见 | 重新连接 API 同步、下载；尚未同步的浏览器数据无法由服务器恢复 |

JSON 备份（v1）包含卡片库、卡片和答题记录，支持 64 MiB 内的文件。家庭完整备份 v2（`POST /api/backup/v2`、`POST /api/restore/v2/preview|apply`）导出 ZIP（manifest+各实体 JSONL+仅自定义录音）：一致性读快照流式写出、每条目 SHA256/计数校验；恢复先预览签发绑定摘要的短时令牌，应用时全量重映射 ID 并在单事务内写入（attempts 走统一双写入口，冲突整批拒绝），回执复用 `import_requests` 实现同文件重复应用幂等；不含账号密码、会话、审计与邮件配置。恢复带规则版本的答题记录时保留历史判分，不按后来编辑的卡片重算。音频、模型和词典随本机数据目录备份。完整本机备份建议停止 API 后复制整个 `data/`，避免只复制 SQLite 主文件而遗漏尚未合并的 WAL 内容。浏览器尚未同步的数据应先同步或导出。

## 12. 检查与扩展入口

```sh
make test                 # Go 测试、Vitest、TypeScript 与生产构建
go test -race ./...       # 竞态检查
go vet ./...             # Go 静态检查
make test-go-tts          # Go worker 运行时，实际生成并检查 WAV
make test-tts             # Python worker 运行时，验证回退链路
```

Go 语音样本写入 `test-results/tts/`，可以用于人工试听。音频格式和时长检查能验证链路，不能代替自然度评价。

扩展时可以沿用以下边界：替换兼容 worker 保留媒体接口；新增词典来源保留查询结果结构；调整音色或文本前处理时更新媒体版本；新增题型同步修改前后端模式校验和复习逻辑。当前未实现任意句子自动翻译、整句连读音标、第三方云同步或自动语义判分。


## 13. 系统操作审计日志

请求级结构化日志（与业务审计分离）：HTTP 中间件以 slog JSON 输出 `http_request`（`request_id`/方法/route 模板/状态码/耗时/是否环回），不记录请求体、Cookie、密码、答案、姓名、查询串或完整 IP；`X-Request-Id` 由服务端生成并回写响应头（不信任客户端传入值）。日志位于停机排空门之内，排空期间被拒绝的 503 不记录。前端入口包有可恢复 `ErrorBoundary`（渲染异常只提示重新打开，不清本地数据/待同步队列）。学生/家长页面经 History API 路由（`src/app/appRoutes.ts` 纯模型双向映射：`/today`、`/tasks`、`/study`、`/practice`、`/catalog`、`/progress`、`/cards`、`/library`、`/audio`、`/records`、`/settings`）：用户切换 pushState、模式切换与守卫纠正 replaceState、popstate 只恢复不压栈，未登录深链登录后落到对应页；考试锁确认时仅 `/today` 可达（锁状态未知窗口不销毁深链，按钮导航仍从严拦截）；服务端 `frontend.go` 白名单回退 `index.html`（no-store），`/admin` 管理端路径不变。

系统操作审计是另一套机制：

- **数据表与原子性**：审计记录保存在 SQLite `audit_logs` 表中（实现见 `cmd/api/audit.go`），在所有被审计写操作的同一 SQLite 事务内原子写入，确保业务回滚时不会留下脏日志，审计写入失败时业务也会一并回滚。
- **操作人与隔离策略**：操作人信息完全来自服务端会话上下文（`platform` 平台管理员或 `family` 家庭账号，附带受信任的 `sessionMode` 及有意义场景下的 `learnerId`）。对个人私有内容（个人卡片/卡片库/教材/册次/学习档案/家庭任务/练习卷）和敏感凭证（密码、PIN、SMTP 授权码与登录账号、验证码、令牌）严格执行白名单脱敏：私有文本与敏感字段仅在 `changedFields` 记录字段名，绝不记录内容值。
- **覆盖范围与防重**：覆盖个人端卡片库/卡片/教材册次/学习档案/家庭任务/练习卷、公共卡片库复制/公共册次添加、模板导入、备份恢复，以及平台管理端公共库编辑与发布/取消发布、家庭用户启停、SMTP 设置保存；仅在服务端发生实际数据变更时记录，不记录读操作、预览、校验失败、幂等重试/no-op、学习作答、普通登录与音频播放。
- **只读管理接口与页面**：平台管理员可通过只读接口 `GET /api/admin/audit-logs`（支持 `dateFrom`/`dateTo`/`actorType`/`actor`/`module`/`action`/`target`/`page`/`pageSize` 筛选，按时间倒序分页）及平台管理后台独立的「系统日志」导航页（`src/AdminAuditLogs.tsx`）查看审计明细。

## 14. 界面主题系统

前端提供五套可切换的界面主题：经典（默认基线）、深夜、晨光、星空探险、草莓花园。主题只影响配色与装饰，不改变布局、文案、导航与学习行为。

### 14.1 分层结构

| 文件 | 职责 |
| --- | --- |
| `src/theme.ts` | 主题清单（标识、名称、说明、预览色板）、标识归一化、本地存储读写、根元素标记与 React 订阅入口 |
| `src/theme.css` | 五套主题的语义令牌取值、主题选择器样式、主题装饰样式 |
| `src/theme-overrides.css` | **自动生成**：把 `src/*.css` 中写死的颜色改写为令牌引用 |
| `src/ThemePicker.tsx` | 顶栏主题菜单、登录页与设置页的原生单选选择器 |
| `src/ThemeDecor.tsx` | 原创装饰图形：星空探险的火箭 / 星球 / 星轨，草莓花园的草莓 / 花朵 |
| `scripts/build-theme-css.mjs` | 生成 `src/theme-overrides.css` 的脚本 |

### 14.2 令牌与覆盖层机制

- 经典主题沿用基础样式。顶栏菜单、后台账号区与卡片排版属于各主题共用的界面。
- 切换到非经典主题时，根元素同时带上 `data-theme="<标识>"` 与 `data-themed`，覆盖层以 `:where(:root[data-themed])` 限定作用域并保留原选择器特异性。生成器按入口模块的样式导入顺序输出，保留媒体查询，并将学习记录的 `--records-*` 自定义属性映射到主题令牌。
- 令牌分为三类：表面（`--wc-bg`、`--wc-surface` ~ `--wc-surface-4`、`--wc-inverse`）、文字（`--wc-text` ~ `--wc-text-4`、各语义色文字）、描边与状态（`--wc-border`、`--wc-accent`、`--wc-success/-warning/-danger/-info` 及其 `-soft`、`--wc-text-*`、`--wc-border-*`），另有 `--wc-ring` 焦点环与 `--wc-shadow-*` 阴影。
- 生成脚本按「声明属性 + 颜色彩度」判断角色：文字属性用文字令牌，背景属性用表面令牌，描边属性用描边令牌；成功 / 错误等语义色按色相归入 success / warning / danger / info 族，因此五套主题都保留「答对是绿、答错是暖色」的含义。

### 14.3 选择、记忆与首屏

- 学习端在家长和学生模式共用的顶栏右侧显示主题下拉菜单，管理后台在页头右侧、家庭登录页在卡片头行右上角使用同一组件。菜单支持方向键、回车与 Esc。设置页提供原生单选列表。
- 主题保存在 `localStorage` 的 `wordy_ui_theme` 键；首次访问没有记录或值无效时回退「经典」。`storage` 事件同步同源标签页中的主题变化，页面主题底色也用于更新 `theme-color`。
- `index.html` 在 `<head>` 内联一段脚本，首屏渲染前就把 `data-theme` / `data-themed` 写到根元素，刷新时不会出现先闪一下经典配色的画面。

### 14.4 装饰的边界

装饰只出现在导航品牌区（`BrandDecor`）与学习及库中卡片的边角（`CardCornerDecor`），全部为项目自绘的 SVG，`aria-hidden` 且 `pointer-events: none`，不进入正文与操作区；经典、深夜、晨光三套主题不渲染任何装饰。

### 14.5 改动样式后的注意事项

修改 `src/*.css` 中的颜色后需要重新生成覆盖层：

```sh
node scripts/build-theme-css.mjs   # 重新生成 src/theme-overrides.css
```

生成结果会连同令牌使用次数一起打印，便于检查是否有颜色没有被令牌覆盖。
