## v0.2.127

- 电脑端内置播放器正式原生实现 Direct3D 11 通用显卡硬件超分（无需任何外置播放器）：
  - 在内置 Media Foundation 渲染管线（third_party/mygo/ui/video/mf_windows.go + vsr_windows.go）中直接接入 ID3D11VideoDevice / ID3D11VideoContext / ID3D11VideoProcessor 硬件 2× 升频通道（最高输出 4K 3840×2160）；
  - 面向所有开源用户自动识别本机显卡，不绑定特定型号：NVIDIA RTX 20/30/40/50 自动启用 RTX Video Super Resolution（NVIDIA VSR 扩展）、Intel Arc/Xe/Core Ultra 自动启用 Intel VSR 扩展、AMD Radeon 及所有 D3D11 显卡自动启用 Optimal-Quality 2× 硬件超分 + 硬件边缘锐化，驱动不支持时无缝零黑屏回退；
  - 设置 → 播放新增「内置显卡超分（免外置播放器）」独立面板，Windows 默认开启「自动识别显卡（推荐）」，支持实时热切换模式并显示当前硬件超分分辨率与激活状态；同时完整保留外置 mpv 的 RTX / Anime4K / SVP 插帧与一键安装预设。
