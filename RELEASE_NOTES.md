## v0.2.123

- 电脑端新增「显卡自动识别与 AI 超分引擎」（设置 → 播放）：
  - 自动探测本机显卡型号与能力（优先识别独立显卡：NVIDIA RTX 20/30/40/50 系列自动推荐 RTX VSR 硬件 2× 超分、Intel Arc/Xe 推荐 Intel VSR 硬件超分、AMD Radeon / Apple Silicon 推荐内置 CAS 锐化超分 + EWA-LanczosSharp），支持一键智能匹配当前显卡参数；
  - 内置开箱即用的自适应锐化超分 GLSL 着色器（CAS），零手动配置自动部署到配置目录；
  - 新增「一键安装 Anime4K」按钮，自动下载官方 Anime4K v4.0.1 CNN 着色器并写入绝对路径启动参数，告别手工折腾 shaders 文件夹；
  - 新增 Intel VSR 超分预设，并补充显卡自动识别与着色器部署单元测试。
