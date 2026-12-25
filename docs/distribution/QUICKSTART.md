# LexiKite 启动说明

1. 下载对应系统的包和 `SHA256SUMS`，核对归档的 SHA-256 后解压到可写目录，不要直接在压缩包内运行。
2. Windows 运行 `start.cmd`；Linux 或 Intel Mac 在终端进入解压目录，运行 `./start.sh`。打开 <http://localhost:8080/>，按网页提示注册家庭账户。终端关闭后服务会停止。
3. 本机学习数据保存在解压目录的 `data/`。升级或迁移前备份它，不要用新包覆盖旧数据。没有内置管理员密码或示例用户数据。

这是核心包：无需 Go、Node 或 Python 就能运行 Web 和 API。**不附带语音模型、原生语音库、离线词典或教材。** 语音没有配置时，不能生成新的发音或完成依赖新音频的听写。需要时按[源码语音配置说明](https://github.com/ipadroid/lexikite/blob/v0.1.0/README.md)自行安装运行环境。在另一进程运行语音服务时，可从终端设置 `WORDY_TTS_URL=http://127.0.0.1:8861` 后启动 LexiKite。

服务默认只监听本机，不要直接开放到公网。可用 `./lexikite --version` 或 `.\\lexikite.exe --version` 查看版本。第三方许可在 `licenses/` 和 `THIRD_PARTY_NOTICES.md` 中。
