## v0.3.34

- **Windows 视频解码与播放管线全面升级**：
  - **Media Foundation 高精度多媒体解码调优**：注入 `MF_MEDIA_ENGINE_AUDIO_CATEGORY = AudioCategory_Media`、`eMultimedia` 角色（启用 Windows MMCSS 多媒体时钟调度优先级）与 `STREAM_CONTAINS_ALPHA_CHANNEL = 0`（跳过无效 Alpha 合成节省显存带宽），4K/60fps 音画更稳；
  - **DXVA 硬解异常自动自愈降级**：遇到 10-bit H.264 Hi10P 等硬解不支持编码报错（`ERR_DECODE` / `SRC_NOT_SUPPORTED`）时自动无缝降级至 Windows 软件 MFT + WIC 解码重试，告别黑屏报错；
  - **GPU 设备丢失（休眠唤醒 / TDR / 切显卡）自动重建恢复**：检测 `GetDeviceRemovedReason` 自动重建 D3D11 视频设备与纹理环；
  - **高帧率 4 帧无锁纹理环 + 8ms 极速首帧上屏 + 6 MiB 4K 流媒体预读窗口**：消除 60/120fps + RTX 超分下的渲染撞锁跳帧，首帧出图更快、4K 高码率拖动更丝滑。
- **恢复 96 张 / 56 MiB 封面缓存**：
  - 完整保留原有 `96 张 / 56 MiB` 大容量封面缓存，滑动回看与网格列表秒出图不重载。
