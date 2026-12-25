# 第三方许可与源码分发范围

- LexiKite 自有源代码采用根目录的 Apache-2.0 许可证。该许可证不会改变第三方材料的许可。LexiKite 名称仅用于识别项目；品牌标识和产品截图不在源代码许可范围内。
- `src/sounds/cherry-mx-blue.wav` 与 `src/sounds/cherry-mx-brown.wav` 是来自 Freesound 的 CC0 1.0 击键片段，保留[原作者、上下游来源、处理方式与 CC0 声明](src/sounds/README.md)。
- [ECDICT](https://github.com/skywind3000/ECDICT) 的词典数据不随仓库分发。可选脚本从固定提交下载数据，对数据执行 SHA-256 校验并保存[上游 MIT 许可](https://raw.githubusercontent.com/skywind3000/ECDICT/39cfb9672c0906b63569e0453c2e6abfb9ab182a/LICENSE)及来源说明。
- [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) 和 [Kokoro](https://huggingface.co/hexgrad/Kokoro-82M) 有各自的许可。语音模型、音色、词典、eSpeak 数据及原生库不是此源码包内容；可选安装脚本从上游下载或构建。不要仅凭模型主页的 Apache-2.0 标签重新分发完整的语音资产包。发布安装包前须核对实际版本和每类资产的许可、声明及再分发条件。
- 其他依赖通过 Go 和 npm 清单获取，适用各自上游许可。不包含供应商教材及其课文/录音、用户导入词库、学生档案、作答记录、数据库、用户录音。
