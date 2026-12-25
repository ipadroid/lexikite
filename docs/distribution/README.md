# LexiKite 版本发布

- 根目录 `VERSION` 为版本来源，`package.json` 同步更新；`vX.Y.Z` 标签必须完全匹配该版本。
- 主干的常规 CI 和 Release packages 试打包通过后，对已验证的提交创建附注标签。Linux x86_64、Windows x86_64、macOS Intel 三个包都验证解压启动后，流水线汇总 SHA-256 并创建 GitHub Release 草稿。
- 写清当前版本的 `RELEASE_NOTES.md`。下载草稿中的资产核对名称、数量和 SHA-256，再人工发布。已正式发布的 Release 不覆盖，修复用新版本号。官网版本页只显示已正式发布的版本。
- 公开产物从空目录按允许清单组装。源码安装和原生语音 CI 可以从上游取得依赖，但不得自动把模型、动态库或离线词典打进核心发布包。
