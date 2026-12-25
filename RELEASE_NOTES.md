## v0.3.37

- **全面升级 Windows 视频解码全链路 & 根治 2K→4K 60fps 卡顿掉帧**：
  - **WDDM GPU 解码调度提权 + DXGI 低延迟队列**：自动设置 `IDXGIDevice::SetGPUThreadPriority(+2)` 与 `IDXGIDevice1::SetMaximumFrameLatency(2)`，高帧率 2K/4K 硬解与超分帧间隔更稳；
  - **Media Foundation 秒开预解 + 坏帧容错自愈**：启用 `MF_MEDIA_ENGINE_PRELOAD_AUTOMATIC` 预解首段 GOP 缩短切集起播延迟，启用 `MF_MEDIA_ENGINE_CONTINUE_ON_CODEC_ERROR = 1` 自动跳过流内坏帧不中断播放，并修复 `readBack` 误释放 VSR 管线的 Bug；
  - **本地回环解复用 IStream 64× 吞吐升级**：为 `rangeStream` 接入 256 KiB 内存预读缓冲并将本地回环 HTTP 读写缓冲扩大至 `256 KiB / 64 KiB`，前向跳块阈值扩至 `512 KiB`，大幅降低高码率 2K/4K 60fps 系统调用开销；
  - **4K 60fps 极速 5-tap FidelityFX CAS 通道 + 4 帧环防阻塞**：2K→4K / 4K 超分自动切换 `<0.4ms` 极速 5-tap CAS 着色器（同时优化 1080p 着色器去除 8× `exp()` 开销），`keyedAcquireSync` 超时降至 `8ms` 并支持繁忙槽位自动顺延，彻底根治掉帧卡顿。
- **播放器底部音乐胶囊布局优化**：
  - 将抖音播放页音乐胶囊（`🎵 歌曲名 · 作者 ★`）从右下角移至左下角视频简介正下方左对齐展示，不再遮挡右下角画面。
